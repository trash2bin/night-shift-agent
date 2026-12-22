// planner.go: сборка черновика, проверка схемы и лимитов, финализация плана с предпросмотром.
package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const (
	reasonMaxRunes  = 500
	titleMaxRunes   = 200
	summaryMaxRunes = 2000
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
	AnalyzeCommand(argv []string, stdin, cwd string) gate.CommandAnalysis
	ExecDirs() []string
	SensitiveReadPath(raw string) gate.Result
}

// Зависимости планировщика; Reader нужен для предпросмотра и предусловий,
// журнал — для записей чтений планировщика и бэкапов.
type Options struct {
	Limits         Limits
	Classifier     Classifier
	Reader         target.Reader
	Journal        *journal.Writer
	Outputs        *journal.Outputs
	BackupsRoot    string
	BackupMaxBytes int
	DBReader       db.Reader
	DBConfig       db.Config
}

// Планировщик планов задачи.
type Planner struct {
	limits         Limits
	classifier     Classifier
	reader         target.Reader
	recorder       *journal.Recorder
	journal        *journal.Writer
	outputs        *journal.Outputs
	backupsRoot    string
	backupMaxBytes int
	dbReader       db.Reader
	dbConfig       db.Config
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
	if opts.BackupMaxBytes <= 0 {
		return nil, errors.New("planner: file backup max bytes must be positive")
	}
	recorder, err := journal.NewRecorder(opts.Journal, opts.Outputs)
	if err != nil {
		return nil, err
	}
	dbCfg := opts.DBConfig
	if dbCfg.BackupsRoot == "" {
		dbCfg.BackupsRoot = opts.BackupsRoot
	}
	return &Planner{
		limits:         opts.Limits,
		classifier:     opts.Classifier,
		reader:         opts.Reader,
		recorder:       recorder,
		journal:        opts.Journal,
		outputs:        opts.Outputs,
		backupsRoot:    opts.BackupsRoot,
		backupMaxBytes: opts.BackupMaxBytes,
		dbReader:       opts.DBReader,
		dbConfig:       dbCfg,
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
	SQL     *SQLInput     `json:"sql,omitempty"`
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
	Sudo    bool   `json:"sudo,omitempty"`
}

// Явный скрипт на target: интерпретатор и полное содержимое.
type ScriptInput struct {
	Interpreter string `json:"interpreter"`
	Content     string `json:"content"`
}

// SQLInput — аргументы действия sql_exec до резолва эффективных параметров.
type SQLInput struct {
	Database string `json:"database"`
	SQL      string `json:"sql"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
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

	candidates := make([]domain.Action, len(args.Actions))
	nextIndex := len(draft.Actions) + 1
	for i, input := range args.Actions {
		action, err := p.parseActionInput(input, nextIndex+i)
		if err != nil {
			return AddResult{}, err
		}
		candidates[i] = action
	}

	for i := range candidates {
		if candidates[i].Kind == domain.ActionKindSQLExec {
			if err := p.validateSQLAction(ctx, taskID, candidates[i]); err != nil {
				return AddResult{}, err
			}
		}
	}
	run := p.newRun(taskID)
	knownRaw := writtenCollected(writtenPaths)
	chainGroups := make([]chainGroup, 0, len(draft.Actions)+len(candidates))
	for _, existing := range draft.Actions {
		paths, err := run.actionPaths(ctx, existing)
		if err != nil {
			return AddResult{}, err
		}
		knownRaw = append(knownRaw, paths...)
		group, err := run.actionTouches(ctx, existing, nil)
		if err != nil {
			return AddResult{}, err
		}
		chainGroups = append(chainGroups, group)
	}
	analyses := make([]gate.CommandAnalysis, len(candidates))
	for i := range candidates {
		action := candidates[i]
		switch action.Kind {
		case domain.ActionKindCommand:
			analysis, err := run.staticCommand(ctx, action.Command.Argv, action.Command.Stdin)
			if err != nil {
				return AddResult{}, err
			}
			if err := checkCommandStdinShebang(action, analysis); err != nil {
				return AddResult{}, err
			}
			analyses[i] = analysis
		case domain.ActionKindFileWrite:
			if err := p.checkFileWriteAction(action); err != nil {
				return AddResult{}, err
			}
		}
		var analysis *gate.CommandAnalysis
		if action.Kind == domain.ActionKindCommand {
			analysis = &analyses[i]
		}
		group, err := run.actionTouches(ctx, action, analysis)
		if err != nil {
			return AddResult{}, err
		}
		chainGroups = append(chainGroups, group)
	}
	if err := checkWriteChains(chainTouchLists(chainGroups)); err != nil {
		return AddResult{}, err
	}
	canonicalGroups, err := run.canonicalChainGroups(ctx, chainGroups)
	if err != nil {
		return AddResult{}, err
	}
	if err := checkWriteChains(canonicalGroups); err != nil {
		return AddResult{}, err
	}
	for i := range candidates {
		action := candidates[i]
		switch action.Kind {
		case domain.ActionKindCommand:
			paths, err := run.expandCommandPaths(
				ctx, analysisCollectedPaths(analyses[i]), effectivePreconditionUser(analyses[i].Context))
			if err != nil {
				return AddResult{}, err
			}
			knownRaw = append(knownRaw, paths...)
		case domain.ActionKindFileWrite:
			knownRaw = append(knownRaw, collectedPath{path: action.File.Path, content: true})
		}
	}
	known := makeKnownPaths(knownRaw)
	for i := range candidates {
		action := candidates[i]
		switch action.Kind {
		case domain.ActionKindCommand:
			if err := p.validateCommandAction(ctx, run, action, analyses[i], known); err != nil {
				return AddResult{}, err
			}
		case domain.ActionKindFileWrite:
			user := fileWriteUser(action.File)
			if err := p.checkFileWriteWritable(ctx, run, action.File.Path, user); err != nil {
				return AddResult{}, err
			}
			if _, err := p.fileWriteIntegrity(ctx, run, action.File.Path, user); err != nil {
				return AddResult{}, err
			}
		}
	}
	added := candidates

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

func (p *Planner) parseActionInput(input ActionInput, index int) (domain.Action, error) {
	reason := truncateRunes(strings.TrimSpace(input.Reason), reasonMaxRunes)
	switch input.Kind {
	case domain.ActionKindCommand:
		if input.Command == nil || input.File != nil || input.Script != nil || input.SQL != nil {
			return domain.Action{}, errors.New("schema_error: command action requires only command field")
		}
		if err := validateCommandInput(input.Command); err != nil {
			return domain.Action{}, err
		}
		repeat, err := p.parseRepeat(input.Repeat)
		if err != nil {
			return domain.Action{}, err
		}
		return domain.Action{
			Index:   index,
			Kind:    domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: append([]string(nil), input.Command.Argv...), Stdin: input.Command.Stdin},
			Reason:  reason,
			Repeat:  repeat,
		}, nil
	case domain.ActionKindFileWrite:
		if input.File == nil || input.Command != nil || input.Script != nil || input.SQL != nil {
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
		return domain.Action{
			Index:  index,
			Kind:   domain.ActionKindFileWrite,
			File:   &domain.FileAction{Path: input.File.Path, Content: input.File.Content, Sudo: input.File.Sudo},
			Reason: reason,
			Repeat: 1,
		}, nil
	case domain.ActionKindScript:
		return domain.Action{}, errors.New("schema_error: script actions are disabled; use command, file_write or sql_exec")
	case domain.ActionKindSQLExec:
		return p.parseSQLActionInput(input, index, reason)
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
	if strings.ContainsRune(cmd.Stdin, 0) {
		return errors.New("schema_error: command stdin must not contain NUL")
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

func (p *Planner) checkFileWriteAction(action domain.Action) error {
	res := p.classifier.ClassifyFileWritePath(action.File.Path)
	if res.Class != gate.Mutate {
		return &RuleError{Rule: res.Rule, Class: res.Class, Subject: "file_write " + action.File.Path, Cause: res.Cause}
	}
	if err := p.checkFileWriteSensitiveForbidden(action.File.Path); err != nil {
		return err
	}
	if hasShebangPrefix(action.File.Content) {
		return fmt.Errorf("script_action_required: scripts are disabled; cannot write executable script to %s", action.File.Path)
	}
	return nil
}

func (p *Planner) checkFileWriteSensitiveForbidden(path string) error {
	res := p.classifier.SensitiveReadPath(path)
	if res.Class != gate.Forbidden {
		return nil
	}
	return &RuleError{Rule: res.Rule, Class: res.Class, Subject: "file_write " + path, Cause: res.Cause}
}

func hasShebangPrefix(content string) bool {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.TrimLeft(content, " \t\r\n")
	return strings.HasPrefix(content, "#!")
}

// actionPaths возвращает уже вычисленные пути записи сохранённого действия черновика.
func writtenCollected(paths []string) []collectedPath {
	out := make([]collectedPath, 0, len(paths))
	for _, path := range paths {
		if path != "" {
			out = append(out, collectedPath{path: path, content: true})
		}
	}
	return out
}

func (r *planRun) actionPaths(ctx context.Context, action domain.Action) ([]collectedPath, error) {
	switch action.Kind {
	case domain.ActionKindFileWrite:
		if action.File == nil || action.File.Path == "" {
			return nil, nil
		}
		return []collectedPath{{path: action.File.Path, content: true}}, nil
	case domain.ActionKindCommand:
		if action.Command == nil {
			return nil, nil
		}
		analysis, err := r.actionCommandAnalysis(ctx, action)
		if err != nil {
			return nil, err
		}
		return r.expandCommandPaths(
			ctx, analysisCollectedPaths(analysis), effectivePreconditionUser(analysis.Context))
	default:
		return nil, nil
	}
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
	writtenPaths []string,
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
	for i := range actions {
		if err := p.validateStoredActionSchema(&actions[i]); err != nil {
			return domain.Plan{}, err
		}
	}
	run := p.newRun(taskID)
	knownRaw := writtenCollected(writtenPaths)
	analyses := make([]gate.CommandAnalysis, len(actions))
	chainGroups := make([]chainGroup, 0, len(actions))
	for i := range actions {
		action := &actions[i]
		switch action.Kind {
		case domain.ActionKindCommand:
			analysis, err := run.staticCommand(ctx, action.Command.Argv, action.Command.Stdin)
			if err != nil {
				return domain.Plan{}, err
			}
			if err := checkCommandStdinShebang(*action, analysis); err != nil {
				return domain.Plan{}, err
			}
			analyses[i] = analysis
		case domain.ActionKindFileWrite:
			if err := p.checkFileWriteAction(*action); err != nil {
				return domain.Plan{}, err
			}
		}
		var analysis *gate.CommandAnalysis
		if action.Kind == domain.ActionKindCommand {
			analysis = &analyses[i]
		}
		group, err := run.actionTouches(ctx, *action, analysis)
		if err != nil {
			return domain.Plan{}, err
		}
		chainGroups = append(chainGroups, group)
	}
	if err := checkWriteChains(chainTouchLists(chainGroups)); err != nil {
		return domain.Plan{}, err
	}
	canonicalGroups, err := run.canonicalChainGroups(ctx, chainGroups)
	if err != nil {
		return domain.Plan{}, err
	}
	if err := checkWriteChains(canonicalGroups); err != nil {
		return domain.Plan{}, err
	}
	for i := range actions {
		action := &actions[i]
		switch action.Kind {
		case domain.ActionKindCommand:
			paths, err := run.expandCommandPaths(
				ctx, analysisCollectedPaths(analyses[i]), effectivePreconditionUser(analyses[i].Context))
			if err != nil {
				return domain.Plan{}, err
			}
			knownRaw = append(knownRaw, paths...)
		case domain.ActionKindFileWrite:
			knownRaw = append(knownRaw, collectedPath{path: action.File.Path, content: true})
		}
	}
	known := makeKnownPaths(knownRaw)
	for i := range actions {
		action := &actions[i]
		var preview domain.Preview
		var err error
		switch action.Kind {
		case domain.ActionKindCommand:
			preview, err = p.previewCommand(ctx, run, *action, analyses[i], known, planSeq)
		case domain.ActionKindFileWrite:
			preview, err = p.previewFileWrite(ctx, run, taskID, planSeq, *action)
		case domain.ActionKindScript:
			err = errors.New("schema_error: script actions are disabled; use command, file_write or sql_exec")
		case domain.ActionKindSQLExec:
			preview, err = p.previewSQLAction(ctx, taskID, domain.PlanID(taskID, planSeq), *action)
		default:
			err = fmt.Errorf("schema_error: unknown action kind %q", action.Kind)
		}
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

func (p *Planner) validateStoredActionSchema(action *domain.Action) error {
	if action.Index < 1 {
		return fmt.Errorf("schema_error: action index %d must be 1-based", action.Index)
	}
	action.Reason = truncateRunes(strings.TrimSpace(action.Reason), reasonMaxRunes)
	switch action.Kind {
	case domain.ActionKindCommand:
		if action.Command == nil || action.File != nil || action.Script != nil || action.SQL != nil {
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
		return nil
	case domain.ActionKindFileWrite:
		if action.File == nil || action.Command != nil || action.Script != nil || action.SQL != nil {
			return errors.New("schema_error: file_write action requires file field only")
		}
		if action.Repeat != 0 && action.Repeat != 1 {
			return fmt.Errorf("schema_error: file_write repeat %d is not accepted", action.Repeat)
		}
		if strings.TrimSpace(action.File.Path) == "" {
			return errors.New("schema_error: file path must not be empty")
		}
		if strings.ContainsRune(action.File.Content, 0) {
			return errors.New("schema_error: file content must not contain NUL")
		}
		action.Repeat = 1
		return nil
	case domain.ActionKindScript:
		return errors.New("schema_error: script actions are disabled; use command, file_write or sql_exec")
	case domain.ActionKindSQLExec:
		if action.SQL == nil || action.Command != nil || action.File != nil || action.Script != nil {
			return errors.New("schema_error: sql_exec action requires sql field only")
		}
		if action.Repeat != 1 {
			return fmt.Errorf("schema_error: sql_exec repeat must be 1")
		}
		action.SQL.Database = strings.TrimSpace(action.SQL.Database)
		action.SQL.SQL = strings.TrimSpace(action.SQL.SQL)
		if action.SQL.Database == "" || action.SQL.SQL == "" {
			return errors.New("schema_error: sql_exec database and sql are required")
		}
		return nil
	default:
		return fmt.Errorf("schema_error: unknown action kind %q", action.Kind)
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
