// toolbox.go: тулы watcher-сессии: read-only bash, заметки-скиллы и вердикт.
package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// аргументы read-only bash watcher-сессии.
type BashInput struct {
	Command   string `json:"command" jsonschema:"minLength=1"`
	TimeoutMS *int   `json:"timeout_ms,omitempty"`
}

// результат read-only bash watcher-сессии.
type BashOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
	Source    string `json:"source"`
}

// вердикт watcher по результатам проверки.
type VerdictInput struct {
	OK      bool   `json:"ok"`
	Summary string `json:"summary" jsonschema:"minLength=1,maxLength=500"`
	Task    string `json:"task,omitempty" jsonschema:"maxLength=2000"`
}

// результат submit_verdict: вердикт принят, при проблеме задача создана.
type VerdictOutput struct {
	Accepted bool   `json:"accepted"`
	Created  bool   `json:"created"`
	TaskID   string `json:"task_id,omitempty"`
}

// аргументы note_list: необязательный фильтр пула.
type NoteListInput struct {
	Scope string `json:"scope,omitempty" jsonschema:"enum=server,enum=global"`
}

// запись индекса заметок.
type NoteIndexEntry struct {
	Name        string    `json:"name"`
	Scope       string    `json:"scope"`
	Host        string    `json:"host,omitempty"`
	Description string    `json:"description"`
	Updated     time.Time `json:"updated"`
}

// результат note_list.
type NoteListOutput struct {
	Notes []NoteIndexEntry `json:"notes"`
}

// аргументы note_read.
type NoteReadInput struct {
	Name  string `json:"name" jsonschema:"minLength=1,maxLength=64"`
	Scope string `json:"scope,omitempty" jsonschema:"enum=server,enum=global"`
}

// результат note_read.
type NoteReadOutput struct {
	Name        string    `json:"name"`
	Scope       string    `json:"scope"`
	Host        string    `json:"host,omitempty"`
	Description string    `json:"description"`
	Text        string    `json:"text"`
	Updated     time.Time `json:"updated"`
}

// аргументы note_write: создание или полная перезапись именованной заметки.
type NoteWriteInput struct {
	Name        string `json:"name" jsonschema:"minLength=1,maxLength=64"`
	Description string `json:"description" jsonschema:"minLength=1,maxLength=200"`
	Text        string `json:"text" jsonschema:"minLength=1"`
	Scope       string `json:"scope,omitempty" jsonschema:"enum=server,enum=global"`
}

// результат note_write.
type NoteWriteOutput struct {
	Stored  bool      `json:"stored"`
	Name    string    `json:"name"`
	Scope   string    `json:"scope"`
	Host    string    `json:"host,omitempty"`
	Updated time.Time `json:"updated"`
}

// Limits пределы read-only bash watcher-сессии из конфига.
type Limits struct {
	ReadOutputCap     int
	CommandTimeout    time.Duration
	CommandTimeoutMax time.Duration
}

// ToolCallRecord вызов тула watcher-сессии с аргументами и результатом для архива прогонов.
type ToolCallRecord struct {
	Order     int
	CallID    string
	Name      string
	Arguments string
	Output    string
	Error     string
}

// NoteStore узкая часть памяти, доступная watcher-сессии.
type NoteStore interface {
	Add(note memory.Note) error
	NoteIndex(host, scope string, limit int) ([]memory.Note, error)
	ReadNote(host, name, scope string) (memory.Note, bool, error)
}

// ToolboxOptions зависимости набора тулов одной watcher-сессии.
type ToolboxOptions struct {
	Classifier  Classifier
	Reader      target.Reader
	Recorder    *journal.Recorder
	Creator     TaskCreator
	Limits      Limits
	Memory      NoteStore
	Host        string
	MemoryNotes int
	NotesOnly   bool // только тулы заметок для сжатия диалога
	Logger      *slog.Logger
}

// Toolbox набор тулов watcher: read-only bash, заметки и submit_verdict.
type Toolbox struct {
	classifier  Classifier
	reader      target.Reader
	recorder    *journal.Recorder
	creator     TaskCreator
	limits      Limits
	memory      NoteStore
	host        string
	memoryNotes int
	notesOnly   bool
	logger      *slog.Logger

	mu           sync.Mutex
	verdict      *VerdictInput
	createdID    domain.TaskID
	createErr    error
	notesWritten int
	callSeq      int
	calls        map[string]ToolCallRecord
}

// NewToolbox проверяет зависимости и собирает набор тулов watcher-сессии.
func NewToolbox(opts ToolboxOptions) (*Toolbox, error) {
	switch {
	case opts.Memory == nil:
		return nil, errors.New("watcher toolbox: memory is required")
	case strings.TrimSpace(opts.Host) == "":
		return nil, errors.New("watcher toolbox: target host is required")
	case opts.MemoryNotes <= 0:
		return nil, errors.New("watcher toolbox: memory notes limit must be positive")
	}
	if !opts.NotesOnly {
		switch {
		case opts.Classifier == nil:
			return nil, errors.New("watcher toolbox: classifier is required")
		case opts.Reader == nil:
			return nil, errors.New("watcher toolbox: target reader is required")
		case opts.Recorder == nil:
			return nil, errors.New("watcher toolbox: journal recorder is required")
		case opts.Creator == nil:
			return nil, errors.New("watcher toolbox: task creator is required")
		case opts.Limits.ReadOutputCap <= 0:
			return nil, errors.New("watcher toolbox: read output cap must be positive")
		case opts.Limits.CommandTimeout <= 0 || opts.Limits.CommandTimeoutMax <= 0:
			return nil, errors.New("watcher toolbox: command timeouts must be positive")
		case opts.Limits.CommandTimeout > opts.Limits.CommandTimeoutMax:
			return nil, errors.New("watcher toolbox: command timeout exceeds maximum")
		}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Toolbox{
		classifier: opts.Classifier, reader: opts.Reader, recorder: opts.Recorder,
		creator: opts.Creator, limits: opts.Limits, memory: opts.Memory,
		host: opts.Host, memoryNotes: opts.MemoryNotes, notesOnly: opts.NotesOnly,
		logger: logger, calls: map[string]ToolCallRecord{},
	}, nil
}

// Register добавляет тулы watcher-сессии в реестр ядра.
func (t *Toolbox) Register(r *tools.Registry) error {
	if !t.notesOnly {
		if err := tools.Register(r, tools.Typed[BashInput, BashOutput]{
			Name:          "bash",
			Description:   prompts.WatcherBashDescription(),
			TimeoutMillis: shared.ProviderToolTimeoutMillis,
			Handler:       recordToolCall(t, "bash", t.bash),
		}); err != nil {
			return err
		}
	}
	if err := tools.Register(r, tools.Typed[NoteListInput, NoteListOutput]{
		Name:          "note_list",
		Description:   prompts.NoteListDescription(),
		TimeoutMillis: shared.ProviderToolTimeoutMillis,
		Handler:       recordToolCall(t, "note_list", t.noteList),
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[NoteReadInput, NoteReadOutput]{
		Name:          "note_read",
		Description:   prompts.NoteReadDescription(),
		TimeoutMillis: shared.ProviderToolTimeoutMillis,
		Handler:       recordToolCall(t, "note_read", t.noteRead),
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[NoteWriteInput, NoteWriteOutput]{
		Name:          "note_write",
		Description:   prompts.NoteWriteDescription(),
		TimeoutMillis: shared.ProviderToolTimeoutMillis,
		Handler:       recordToolCall(t, "note_write", t.noteWrite),
	}); err != nil {
		return err
	}
	if !t.notesOnly {
		if err := tools.Register(r, tools.Typed[VerdictInput, VerdictOutput]{
			Name:          "submit_verdict",
			Description:   prompts.WatcherVerdictDescription(),
			TimeoutMillis: shared.ProviderToolTimeoutMillis,
			Handler:       recordToolCall(t, "submit_verdict", t.submitVerdict),
		}); err != nil {
			return err
		}
	}
	return nil
}

// Provider собирает провайдер тулов watcher-сессии.
func (t *Toolbox) Provider() (tools.ToolProvider, error) {
	registry := tools.NewRegistry()
	if err := t.Register(registry); err != nil {
		return nil, err
	}
	return tools.NewProvider(registry), nil
}

func recordToolCall[In, Out any](
	t *Toolbox,
	name string,
	handler func(context.Context, string, In) (Out, error),
) func(context.Context, string, In) (Out, error) {
	return func(ctx context.Context, callID string, in In) (Out, error) {
		args, _ := json.Marshal(in)
		t.mu.Lock()
		t.callSeq++
		order := t.callSeq
		t.mu.Unlock()
		out, err := handler(ctx, callID, in)
		record := ToolCallRecord{Order: order, CallID: callID, Name: name, Arguments: string(args)}
		if err != nil {
			record.Error = err.Error()
		} else if encoded, marshalErr := json.Marshal(out); marshalErr == nil {
			record.Output = string(encoded)
		}
		t.mu.Lock()
		if t.calls == nil {
			t.calls = map[string]ToolCallRecord{}
		}
		key := callID
		if key == "" {
			key = fmt.Sprintf("call:%d", record.Order)
		}
		t.calls[key] = record
		t.mu.Unlock()
		return out, err
	}
}

// Calls возвращает копию записей вызовов тулов за сессию по call id.
func (t *Toolbox) Calls() map[string]ToolCallRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]ToolCallRecord, len(t.calls))
	maps.Copy(out, t.calls)
	return out
}

func (t *Toolbox) bash(ctx context.Context, _ string, in BashInput) (BashOutput, error) {
	timeout, err := shared.ResolveTimeout(
		in.TimeoutMS, t.limits.CommandTimeout, t.limits.CommandTimeoutMax)
	if err != nil {
		return BashOutput{}, err
	}
	result := t.classifier.Classify(in.Command)
	if result.Class != gate.Read {
		t.logger.Warn("watcher command refused by gate",
			"command", shared.TruncateRunes(in.Command, shared.ArgsSummaryMaxRunes),
			"class", result.Class, "rule", result.Rule, "cause", result.Cause)
		return BashOutput{}, shared.GateRefusal(result)
	}
	guard := shared.ReadGuard{
		TaskID: BackgroundTaskID, Actor: journal.ActorWatcher,
		Classifier: shared.AsReadClassifier(t.classifier),
		Reader:     t.reader, Recorder: t.recorder,
		Timeout: timeout, OutputCap: t.limits.ReadOutputCap,
	}
	refusal, refused, err := guard.Check(ctx, in.Command)
	if err != nil {
		return BashOutput{}, err
	}
	if refused {
		t.logger.Warn("watcher read path refused",
			"command", shared.TruncateRunes(in.Command, shared.ArgsSummaryMaxRunes),
			"rule", refusal.Rule, "cause", refusal.Cause)
		return BashOutput{}, shared.GateRefusal(refusal)
	}
	res, err := shared.ReadCommand(ctx, shared.ReadOptions{
		TaskID: BackgroundTaskID, Actor: journal.ActorWatcher,
		Command: in.Command, Timeout: timeout, OutputCap: t.limits.ReadOutputCap,
		Reader: t.reader, Recorder: t.recorder, Logger: t.logger,
	})
	if err != nil {
		return BashOutput{}, err
	}
	return BashOutput{
		ExitCode: res.ExitCode, Stdout: string(res.Stdout), Stderr: string(res.Stderr),
		Truncated: res.Truncated, TimedOut: res.TimedOut, Source: in.Command,
	}, nil
}

func (t *Toolbox) noteList(ctx context.Context, _ string, in NoteListInput) (NoteListOutput, error) {
	if err := ctx.Err(); err != nil {
		return NoteListOutput{}, err
	}
	if in.Scope != "" && in.Scope != memory.ScopeServer && in.Scope != memory.ScopeGlobal {
		return NoteListOutput{}, fmt.Errorf("scope %q: must be server or global", in.Scope)
	}
	notes, err := t.memory.NoteIndex(t.host, in.Scope, t.memoryNotes)
	if err != nil {
		return NoteListOutput{}, err
	}
	out := NoteListOutput{Notes: make([]NoteIndexEntry, 0, len(notes))}
	for _, note := range notes {
		if note.Name == "" {
			continue
		}
		out.Notes = append(out.Notes, NoteIndexEntry{
			Name: note.Name, Scope: note.Scope, Host: note.Host,
			Description: note.Description, Updated: note.Ts,
		})
	}
	t.logger.Info("watcher note_list", "scope", in.Scope, "count", len(out.Notes))
	return out, nil
}

func (t *Toolbox) noteRead(ctx context.Context, _ string, in NoteReadInput) (NoteReadOutput, error) {
	if err := ctx.Err(); err != nil {
		return NoteReadOutput{}, err
	}
	name := strings.TrimSpace(in.Name)
	if !memory.ValidNoteName(name) {
		return NoteReadOutput{}, fmt.Errorf("name %q: invalid slug", in.Name)
	}
	if in.Scope != "" && in.Scope != memory.ScopeServer && in.Scope != memory.ScopeGlobal {
		return NoteReadOutput{}, fmt.Errorf("scope %q: must be server or global", in.Scope)
	}
	note, ok, err := t.memory.ReadNote(t.host, name, in.Scope)
	if err != nil {
		return NoteReadOutput{}, err
	}
	if !ok {
		available := t.availableNoteNames(in.Scope)
		t.logger.Info("watcher note_read missing", "name", name, "scope", in.Scope)
		return NoteReadOutput{}, fmt.Errorf("note %q not found; available: %s", name, available)
	}
	t.logger.Info("watcher note_read", "name", note.Name, "scope", note.Scope, "text_chars", utf8.RuneCountInString(note.Text))
	return NoteReadOutput{
		Name: note.Name, Scope: note.Scope, Host: note.Host,
		Description: note.Description, Text: note.Text, Updated: note.Ts,
	}, nil
}

func (t *Toolbox) availableNoteNames(scope string) string {
	notes, err := t.memory.NoteIndex(t.host, scope, t.memoryNotes)
	if err != nil || len(notes) == 0 {
		return "none"
	}
	names := make([]string, 0, len(notes))
	for _, note := range notes {
		if note.Name != "" {
			names = append(names, note.Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func (t *Toolbox) noteWrite(ctx context.Context, _ string, in NoteWriteInput) (NoteWriteOutput, error) {
	if err := ctx.Err(); err != nil {
		return NoteWriteOutput{}, err
	}
	name := strings.TrimSpace(in.Name)
	if !memory.ValidNoteName(name) {
		return NoteWriteOutput{}, fmt.Errorf("name %q: invalid slug", in.Name)
	}
	description := strings.TrimSpace(in.Description)
	if description == "" {
		return NoteWriteOutput{}, errors.New("description must not be empty")
	}
	if utf8.RuneCountInString(description) > memory.MaxNoteDescriptionRunes {
		return NoteWriteOutput{}, fmt.Errorf("description exceeds %d characters", memory.MaxNoteDescriptionRunes)
	}
	if strings.TrimSpace(in.Text) == "" {
		return NoteWriteOutput{}, errors.New("text must not be empty")
	}
	scope := in.Scope
	if scope == "" {
		scope = memory.ScopeServer
	}
	if scope != memory.ScopeServer && scope != memory.ScopeGlobal {
		return NoteWriteOutput{}, fmt.Errorf("scope %q: must be server or global", in.Scope)
	}
	note := memory.Note{
		Ts:          time.Now().UTC().Truncate(time.Second),
		Source:      memory.SourceTool,
		Scope:       scope,
		Task:        BackgroundTaskID,
		Name:        name,
		Description: description,
		Text:        in.Text,
	}
	if scope == memory.ScopeServer {
		note.Host = t.host
	}
	if err := t.memory.Add(note); err != nil {
		return NoteWriteOutput{}, err
	}
	t.mu.Lock()
	t.notesWritten++
	t.mu.Unlock()
	t.logger.Info("watcher note_write", "name", name, "scope", scope,
		"description_chars", utf8.RuneCountInString(description),
		"text_chars", utf8.RuneCountInString(in.Text))
	return NoteWriteOutput{
		Stored: true, Name: name, Scope: scope, Host: note.Host, Updated: note.Ts,
	}, nil
}

func (t *Toolbox) submitVerdict(
	ctx context.Context,
	_ string,
	in VerdictInput,
) (VerdictOutput, error) {
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return VerdictOutput{}, errors.New("summary must not be empty")
	}
	taskText := strings.TrimSpace(in.Task)
	if !in.OK && taskText == "" {
		return VerdictOutput{}, errors.New("task text is required when ok is false")
	}
	if in.OK && taskText != "" {
		return VerdictOutput{}, errors.New("task text must be empty when ok is true")
	}
	t.mu.Lock()
	if t.verdict != nil {
		t.mu.Unlock()
		return VerdictOutput{}, errors.New("verdict already submitted")
	}
	verdict := VerdictInput{OK: in.OK, Summary: summary, Task: taskText}
	t.verdict = &verdict
	t.mu.Unlock()

	if in.OK {
		return VerdictOutput{Accepted: true}, nil
	}
	id, err := t.creator.Create(ctx, taskText)
	if err != nil {
		t.mu.Lock()
		if t.verdict == &verdict {
			t.verdict = nil
		}
		t.createErr = err
		t.mu.Unlock()
		return VerdictOutput{}, fmt.Errorf("watcher: create task: %w", err)
	}
	t.mu.Lock()
	t.createdID = id
	t.createErr = nil
	t.mu.Unlock()
	return VerdictOutput{Accepted: true, Created: true, TaskID: string(id)}, nil
}

// Verdict возвращает принятый вердикт, если модель его отправила.
func (t *Toolbox) Verdict() (VerdictInput, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.verdict == nil {
		return VerdictInput{}, false
	}
	return *t.verdict, true
}

// CreatedTask возвращает id созданной задачи и признак её создания.
func (t *Toolbox) CreatedTask() (domain.TaskID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.createdID, t.createdID != ""
}

// CreateError возвращает последнюю ошибку создания задачи из submit_verdict.
func (t *Toolbox) CreateError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.createErr
}

// NotesWritten возвращает число успешных записей заметок за сессию.
func (t *Toolbox) NotesWritten() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.notesWritten
}
