// planner.go: сборка черновика, проверка схемы и лимитов, финализация плана с предпросмотром.
package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const (
	reasonMaxRunes  = 500
	titleMaxRunes   = 200
	summaryMaxRunes = 500
)

// Лимиты черновика из конфигурации; -1 значит без лимита.
type Limits struct {
	MaxActions   int
	AddBatchMax  int
	AddCallsMax  int
	ActionRepeat int
}

// Классификатор команд и путей записи файлов (gate.Reloader или *gate.Engine).
type Classifier interface {
	Classify(command string) gate.Result
	ClassifyFileWritePath(raw string) gate.Result
	EffectiveArgv(argv []string) ([]string, bool)
	IsScriptCommand(argv []string) bool
}

// Зависимости планировщика; Reader нужен для предпросмотра и предусловий,
// журнал — для записей чтений планировщика и бэкапов.
type Options struct {
	Limits      Limits
	Classifier  Classifier
	Reader      target.Reader
	Journal     *journal.Writer
	Outputs     *journal.Outputs
	BackupsRoot string
}

// Планировщик планов задачи.
type Planner struct {
	limits      Limits
	classifier  Classifier
	reader      target.Reader
	recorder    *journal.Recorder
	journal     *journal.Writer
	backupsRoot string
}

// Ошибка запрета действия гейтом: пачка или план отклоняются с именем правила.
type RuleError struct {
	Rule    string
	Class   gate.Class
	Subject string
	Cause   string
}

func (e *RuleError) Error() string {
	var b strings.Builder
	b.WriteString("forbidden_action: ")
	if e.Subject != "" {
		b.WriteString(e.Subject)
		b.WriteByte(' ')
	}
	b.WriteString("denied by rule ")
	b.WriteString(e.Rule)
	if e.Cause != "" {
		b.WriteString(": ")
		b.WriteString(e.Cause)
	}
	return b.String()
}

// Ошибка невыполненного предусловия: план не принимается.
type PreconditionError struct {
	Preconditions []domain.Precondition
}

func (e *PreconditionError) Error() string {
	parts := make([]string, 0, len(e.Preconditions))
	for _, p := range e.Preconditions {
		parts = append(parts, fmt.Sprintf("%s %s (expected %q)", p.Kind, p.Target, p.Expected))
	}
	return "precondition_failed: " + strings.Join(parts, "; ")
}

// Создаёт планировщик и проверяет обязательные зависимости.
func New(opts Options) (*Planner, error) {
	if opts.Classifier == nil {
		return nil, errors.New("planner: classifier is required")
	}
	if opts.Reader == nil {
		return nil, errors.New("planner: target reader is required")
	}
	if opts.Journal == nil || opts.Outputs == nil {
		return nil, errors.New("planner: journal writer and outputs are required")
	}
	if strings.TrimSpace(opts.BackupsRoot) == "" {
		return nil, errors.New("planner: backups root is required")
	}
	recorder, err := journal.NewRecorder(opts.Journal, opts.Outputs)
	if err != nil {
		return nil, err
	}
	return &Planner{
		limits:      opts.Limits,
		classifier:  opts.Classifier,
		reader:      opts.Reader,
		recorder:    recorder,
		journal:     opts.Journal,
		backupsRoot: opts.BackupsRoot,
	}, nil
}

// Открывает новый черновик с необязательным title (обрезается до 200 символов).
func (p *Planner) StartDraft(title string) domain.Draft {
	return domain.Draft{Title: truncateRunes(strings.TrimSpace(title), titleMaxRunes)}
}

// Схема аргументов add_actions; лишние поля отклоняются строгим разбором.
type AddActionsArgs struct {
	Actions []ActionInput `json:"actions"`
}

// Действие из аргументов add_actions: risk и прочие лишние поля не принимаются.
type ActionInput struct {
	Kind    string        `json:"kind"`
	Command *CommandInput `json:"command,omitempty"`
	File    *FileInput    `json:"file,omitempty"`
	Script  *ScriptInput  `json:"script,omitempty"`
	Reason  string        `json:"reason,omitempty"`
	Repeat  *int          `json:"repeat,omitempty"`
}

// Команда действия: argv без оболочки и необязательный stdin.
type CommandInput struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
}

// Содержимое действия file_write: полное новое содержимое файла.
type FileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Явный скрипт на target: интерпретатор и полное содержимое.
type ScriptInput struct {
	Interpreter string `json:"interpreter"`
	Content     string `json:"content"`
}

// Итог успешного add_actions: числа для модели.
type AddResult struct {
	Added        int `json:"added"`
	Actions      int `json:"actions"`
	Limit        int `json:"limit"`
	AddCallsLeft int `json:"add_calls_left"`
}

// Строго разбирает аргументы add_actions, проверяет схему, гейт, пути команд и лимиты и
// атомарно дописывает действия в черновик; при ошибке черновик не меняется.
func (p *Planner) AddActions(
	ctx context.Context,
	taskID domain.TaskID,
	draft *domain.Draft,
	writtenPaths []string,
	rawArgs []byte,
) (AddResult, error) {
	if draft == nil {
		return AddResult{}, errors.New("no_open_draft: plan draft is not open")
	}
	var args AddActionsArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return AddResult{}, fmt.Errorf("schema_error: %w", err)
	}
	if len(args.Actions) == 0 {
		return AddResult{}, errors.New("schema_error: actions must not be empty")
	}
	if exceeds(len(args.Actions), p.limits.AddBatchMax) {
		return AddResult{}, fmt.Errorf("add_limit: batch has %d actions, limit %d", len(args.Actions), p.limits.AddBatchMax)
	}
	newCalls := draft.AddCalls + 1
	if exceeds(newCalls, p.limits.AddCallsMax) {
		return AddResult{}, fmt.Errorf("add_limit: add_actions call %d exceeds limit %d", newCalls, p.limits.AddCallsMax)
	}
	total := len(draft.Actions) + len(args.Actions)
	if exceeds(total, p.limits.MaxActions) {
		return AddResult{}, fmt.Errorf("plan_limit: draft would have %d actions, limit %d", total, p.limits.MaxActions)
	}

	added := make([]domain.Action, 0, len(args.Actions))
	nextIndex := len(draft.Actions) + 1
	knownPaths := collectWrittenPaths(draft.Actions, writtenPaths)
	for _, input := range args.Actions {
		if input.Kind == domain.ActionKindFileWrite && input.File != nil &&
			strings.TrimSpace(input.File.Path) != "" {
			knownPaths = append(knownPaths, input.File.Path)
		}
	}
	for _, input := range args.Actions {
		action, err := p.parseAction(ctx, taskID, knownPaths, input, nextIndex)
		if err != nil {
			return AddResult{}, err
		}
		added = append(added, action)
		nextIndex++
	}

	next := *draft
	next.Actions = append(append([]domain.Action(nil), draft.Actions...), added...)
	next.AddCalls = newCalls
	*draft = next

	left := -1
	if p.limits.AddCallsMax != -1 {
		left = p.limits.AddCallsMax - next.AddCalls
	}
	return AddResult{
		Added:        len(added),
		Actions:      len(next.Actions),
		Limit:        p.limits.MaxActions,
		AddCallsLeft: left,
	}, nil
}

func (p *Planner) parseAction(
	ctx context.Context,
	taskID domain.TaskID,
	writtenPaths []string,
	input ActionInput,
	index int,
) (domain.Action, error) {
	reason := truncateRunes(strings.TrimSpace(input.Reason), reasonMaxRunes)
	switch input.Kind {
	case domain.ActionKindCommand:
		if input.Command == nil || input.File != nil || input.Script != nil {
			return domain.Action{}, errors.New("schema_error: command action requires only command field")
		}
		if err := validateCommandInput(input.Command); err != nil {
			return domain.Action{}, err
		}
		repeat, err := p.parseRepeat(input.Repeat)
		if err != nil {
			return domain.Action{}, err
		}
		action := domain.Action{
			Index:   index,
			Kind:    domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: append([]string(nil), input.Command.Argv...), Stdin: input.Command.Stdin},
			Reason:  reason,
			Repeat:  repeat,
		}
		if err := p.checkCommandAction(action); err != nil {
			return domain.Action{}, err
		}
		if err := p.checkCommandExecutable(ctx, taskID, action.Command.Argv, writtenPaths); err != nil {
			return domain.Action{}, err
		}
		return action, nil
	case domain.ActionKindFileWrite:
		if input.File == nil || input.Command != nil || input.Script != nil {
			return domain.Action{}, errors.New("schema_error: file_write action requires only file field")
		}
		if input.Repeat != nil {
			return domain.Action{}, errors.New("schema_error: repeat is not accepted for file_write")
		}
		if strings.TrimSpace(input.File.Path) == "" {
			return domain.Action{}, errors.New("schema_error: file path must not be empty")
		}
		if strings.ContainsRune(input.File.Content, 0) {
			return domain.Action{}, errors.New("schema_error: file content must not contain NUL")
		}
		action := domain.Action{
			Index:  index,
			Kind:   domain.ActionKindFileWrite,
			File:   &domain.FileAction{Path: input.File.Path, Content: input.File.Content},
			Reason: reason,
			Repeat: 1,
		}
		if err := p.checkFileWriteAction(action); err != nil {
			return domain.Action{}, err
		}
		return action, nil
	case domain.ActionKindScript:
		if input.Script == nil || input.Command != nil || input.File != nil {
			return domain.Action{}, errors.New("schema_error: script action requires only script field")
		}
		repeat, err := p.parseRepeat(input.Repeat)
		if err != nil {
			return domain.Action{}, err
		}
		action := domain.Action{
			Index:  index,
			Kind:   domain.ActionKindScript,
			Script: &domain.ScriptAction{Interpreter: input.Script.Interpreter, Content: input.Script.Content},
			Reason: reason,
			Repeat: repeat,
		}
		if err := p.validateScriptAction(action); err != nil {
			return domain.Action{}, err
		}
		return action, nil
	default:
		return domain.Action{}, fmt.Errorf("schema_error: unknown action kind %q", input.Kind)
	}
}

func validateCommandInput(cmd *CommandInput) error {
	if len(cmd.Argv) == 0 || strings.TrimSpace(cmd.Argv[0]) == "" {
		return errors.New("schema_error: command argv must not be empty")
	}
	for _, arg := range cmd.Argv {
		if strings.ContainsRune(arg, 0) {
			return errors.New("schema_error: command argv must not contain NUL")
		}
	}
	return nil
}

func (p *Planner) parseRepeat(value *int) (int, error) {
	repeat := 1
	if value != nil {
		repeat = *value
	}
	if repeat < 1 {
		return 0, fmt.Errorf("plan_limit: repeat %d must be at least 1", repeat)
	}
	if exceeds(repeat, p.limits.ActionRepeat) {
		return 0, fmt.Errorf("plan_limit: repeat %d exceeds limit %d", repeat, p.limits.ActionRepeat)
	}
	return repeat, nil
}

func (p *Planner) checkCommandAction(action domain.Action) error {
	line := target.CommandLine(action.Command.Argv)
	res := p.classifier.Classify(line)
	if res.Class == gate.Forbidden {
		return &RuleError{Rule: res.Rule, Class: res.Class, Subject: "command " + line, Cause: res.Cause}
	}
	return nil
}

func (p *Planner) checkFileWriteAction(action domain.Action) error {
	res := p.classifier.ClassifyFileWritePath(action.File.Path)
	if res.Class != gate.Mutate {
		return &RuleError{Rule: res.Rule, Class: res.Class, Subject: "file_write " + action.File.Path, Cause: res.Cause}
	}
	if hasShebangPrefix(action.File.Content) {
		return fmt.Errorf("script_action_required: use a script action for %s", action.File.Path)
	}
	return nil
}

func hasShebangPrefix(content string) bool {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.TrimLeft(content, " \t\r\n")
	return strings.HasPrefix(content, "#!")
}

func (p *Planner) validateScriptAction(action domain.Action) error {
	if action.Script == nil {
		return errors.New("schema_error: script action is missing script field")
	}
	switch action.Script.Interpreter {
	case "bash", "python3":
	default:
		return fmt.Errorf("schema_error: unsupported script interpreter %q", action.Script.Interpreter)
	}
	if strings.TrimSpace(action.Script.Content) == "" {
		return errors.New("schema_error: script content must not be empty")
	}
	if strings.ContainsRune(action.Script.Content, 0) {
		return errors.New("schema_error: script content must not contain NUL")
	}
	return nil
}

func (p *Planner) checkCommandExecutable(
	ctx context.Context,
	taskID domain.TaskID,
	argv []string,
	writtenPaths []string,
) error {
	effective, ok := p.classifier.EffectiveArgv(argv)
	if !ok {
		return errors.New("script_action_required: command wrapper cannot be resolved; use a script action")
	}
	if len(effective) == 0 {
		return errors.New("script_action_required: empty command; use a script action")
	}
	if p.classifier.IsScriptCommand(effective) {
		return fmt.Errorf("script_action_required: command runs %s; use a script action", effective[0])
	}
	if matchesWrittenPath(effective[0], writtenPaths) {
		return fmt.Errorf("script_action_required: use a script action for %s", effective[0])
	}
	if !filepath.IsAbs(effective[0]) {
		return nil
	}
	path := filepath.Clean(effective[0])
	readlinkRes, err := p.read(ctx, taskID, []string{"readlink", "-f", "--", path}, nil)
	if err != nil {
		return fmt.Errorf("planner: resolve command path %s: %w", path, err)
	}
	if readlinkRes.TimedOut {
		return fmt.Errorf("planner: resolve command path %s: timed out", path)
	}
	if readlinkRes.ExitCode != 0 {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	resolved := strings.TrimSpace(string(readlinkRes.Stdout))
	if resolved == "" {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	if matchesWrittenPath(resolved, writtenPaths) {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	statRes, err := p.read(ctx, taskID, []string{"stat", "-c", "%F", "--", resolved}, nil)
	if err != nil {
		return fmt.Errorf("planner: inspect command path %s: %w", path, err)
	}
	if statRes.TimedOut {
		return fmt.Errorf("planner: inspect command path %s: timed out", path)
	}
	if statRes.ExitCode != 0 || target.NormalizeStatType(string(statRes.Stdout)) != "regular file" {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	headRes, err := p.read(ctx, taskID, []string{"head", "-c", "4", "--", resolved}, nil)
	if err != nil {
		return fmt.Errorf("planner: inspect command path %s: %w", path, err)
	}
	if headRes.TimedOut {
		return fmt.Errorf("planner: inspect command path %s: timed out", path)
	}
	if headRes.ExitCode != 0 {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	if !bytes.Equal(headRes.Stdout, []byte{0x7f, 'E', 'L', 'F'}) {
		return fmt.Errorf("script_action_required: use a script action for %s", path)
	}
	return nil
}

func matchesWrittenPath(candidate string, writtenPaths []string) bool {
	clean := filepath.Clean(candidate)
	base := filepath.Base(clean)
	for _, written := range writtenPaths {
		cleanWritten := filepath.Clean(written)
		if clean == cleanWritten {
			return true
		}
		if !filepath.IsAbs(candidate) && base == filepath.Base(cleanWritten) {
			return true
		}
	}
	return false
}

func collectWrittenPaths(actions []domain.Action, writtenPaths []string) []string {
	out := append([]string(nil), writtenPaths...)
	for _, action := range actions {
		if action.Kind == domain.ActionKindFileWrite && action.File != nil {
			out = append(out, action.File.Path)
		}
	}
	return out
}

// Схема аргументов finish_plan; риск модель не передаёт, лишнее поле отклоняется.
type FinishArgs struct {
	Summary string `json:"summary,omitempty"`
}

// Финализирует черновик: проверяет действия, считает предпросмотр, риск, plan_id и plan_hash.
// Черновик не меняется; при отказе планировщика счётчик планов и черновик остаются прежними.
func (p *Planner) Finish(
	ctx context.Context,
	draft *domain.Draft,
	taskID domain.TaskID,
	planSeq int,
	rawArgs []byte,
) (domain.Plan, error) {
	if draft == nil {
		return domain.Plan{}, errors.New("no_open_draft: plan draft is not open")
	}
	if len(draft.Actions) == 0 {
		return domain.Plan{}, errors.New("draft_empty: plan has no actions")
	}
	if exceeds(len(draft.Actions), p.limits.MaxActions) {
		return domain.Plan{}, fmt.Errorf("plan_limit: draft has %d actions, limit %d", len(draft.Actions), p.limits.MaxActions)
	}
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		rawArgs = []byte(`{}`)
	}
	var args FinishArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return domain.Plan{}, fmt.Errorf("schema_error: %w", err)
	}

	actions := make([]domain.Action, len(draft.Actions))
	copy(actions, draft.Actions)
	knownPaths := collectWrittenPaths(actions, nil)
	for i := range actions {
		action := &actions[i]
		if err := p.validateStoredAction(action); err != nil {
			return domain.Plan{}, err
		}
		if action.Kind == domain.ActionKindCommand {
			if err := p.checkCommandExecutable(ctx, taskID, action.Command.Argv, knownPaths); err != nil {
				return domain.Plan{}, err
			}
		}
		preview, err := p.previewAction(ctx, taskID, planSeq, *action)
		if err != nil {
			return domain.Plan{}, err
		}
		action.Preview = preview
	}

	summary := strings.TrimSpace(args.Summary)
	if summary == "" {
		summary = strings.TrimSpace(draft.Title)
	}
	summary = truncateSummary(summary, summaryMaxRunes)
	applyModelClaims(actions, summary)

	plan := domain.Plan{
		ID:       domain.PlanID(taskID, planSeq),
		Task:     taskID,
		Summary:  summary,
		Risk:     planRisk(actions),
		Actions:  actions,
		PlanHash: domain.HashActions(actions),
	}
	return plan, nil
}

func (p *Planner) validateStoredAction(action *domain.Action) error {
	if action.Index < 1 {
		return fmt.Errorf("schema_error: action index %d must be 1-based", action.Index)
	}
	action.Reason = truncateRunes(strings.TrimSpace(action.Reason), reasonMaxRunes)
	switch action.Kind {
	case domain.ActionKindCommand:
		if action.Command == nil || action.File != nil || action.Script != nil {
			return errors.New("schema_error: command action requires command field only")
		}
		if err := validateCommandInput(&CommandInput{Argv: action.Command.Argv, Stdin: action.Command.Stdin}); err != nil {
			return err
		}
		if action.Repeat == 0 {
			action.Repeat = 1
		}
		if action.Repeat < 1 || exceeds(action.Repeat, p.limits.ActionRepeat) {
			return fmt.Errorf("plan_limit: repeat %d out of range 1..%d", action.Repeat, p.limits.ActionRepeat)
		}
		return p.checkCommandAction(*action)
	case domain.ActionKindFileWrite:
		if action.File == nil || action.Command != nil || action.Script != nil {
			return errors.New("schema_error: file_write action requires file field only")
		}
		if action.Repeat != 0 && action.Repeat != 1 {
			return fmt.Errorf("schema_error: file_write repeat %d is not accepted", action.Repeat)
		}
		action.Repeat = 1
		return p.checkFileWriteAction(*action)
	case domain.ActionKindScript:
		if action.Script == nil || action.Command != nil || action.File != nil {
			return errors.New("schema_error: script action requires script field only")
		}
		if action.Repeat == 0 {
			action.Repeat = 1
		}
		if action.Repeat < 1 || exceeds(action.Repeat, p.limits.ActionRepeat) {
			return fmt.Errorf("plan_limit: repeat %d out of range 1..%d", action.Repeat, p.limits.ActionRepeat)
		}
		return p.validateScriptAction(*action)
	default:
		return fmt.Errorf("schema_error: unknown action kind %q", action.Kind)
	}
}

func (p *Planner) previewAction(
	ctx context.Context,
	taskID domain.TaskID,
	planSeq int,
	action domain.Action,
) (domain.Preview, error) {
	switch action.Kind {
	case domain.ActionKindCommand:
		return p.previewCommand(ctx, taskID, action)
	case domain.ActionKindFileWrite:
		return p.previewFileWrite(ctx, taskID, planSeq, action)
	case domain.ActionKindScript:
		return p.previewScript(ctx, taskID, action)
	default:
		return domain.Preview{}, fmt.Errorf("schema_error: unknown action kind %q", action.Kind)
	}
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}

func exceeds(value, limit int) bool {
	return limit != -1 && value > limit
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

// truncateSummary обрезает сводку по границе слова и помечает обрезку многоточием.
func truncateSummary(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	runes := []rune(s)
	cut := string(runes[:max-1])
	cut = strings.TrimRight(cut, " \t\r\n")
	if idx := strings.LastIndexAny(cut, " \t\r\n"); idx > 0 && utf8.RuneCountInString(cut[:idx]) >= max/2 {
		cut = strings.TrimRight(cut[:idx], " \t\r\n")
	}
	if cut == "" {
		cut = string(runes[:max-1])
	}
	return cut + "…"
}
