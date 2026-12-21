// watcher.go: периодическая LLM-проверка сервера, диалог/сжатие, cooldown и снимок состояния.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Пределы интервала, который можно задать из админки.
const (
	MinInterval = time.Second
	MaxInterval = 24 * time.Hour
)

// узкая часть TaskService, нужная watcher для постановки задачи.
type TaskCreator interface {
	Create(ctx context.Context, text string) (domain.TaskID, error)
}

// ConversationStore читает историю диалога ядра для сжатия контекста.
type ConversationStore interface {
	LoadHistory(ctx context.Context, conversationID string) ([]core.Message, error)
}

// Stats счётчики работы watcher с момента старта процесса.
type Stats struct {
	Ticks        int    `json:"ticks"`
	Checks       int    `json:"checks"`
	TasksCreated int    `json:"tasks_created"`
	OKChecks     int    `json:"ok_checks"`
	Errors       int    `json:"errors"`
	Notes        int    `json:"notes"`
	Compactions  int    `json:"compactions"`
	LastError    string `json:"last_error,omitempty"`
}

// Snapshot снимок watcher для админки без блокировки на LLM-сессии.
type Snapshot struct {
	Paused             bool           `json:"paused"`
	Interval           time.Duration  `json:"interval"`
	DefaultInterval    time.Duration  `json:"default_interval"`
	Cooldown           time.Duration  `json:"cooldown"`
	CooldownUntil      time.Time      `json:"cooldown_until"`
	KeepConversation   bool           `json:"keep_conversation"`
	ConversationID     string         `json:"conversation_id"`
	ContextMaxMessages int            `json:"context_max_messages"`
	LastCheckAt        time.Time      `json:"last_check_at"`
	LastVerdict        *StoredVerdict `json:"last_verdict,omitempty"`
	Stats              Stats          `json:"stats"`
}

// зависимости и расписание наблюдателя.
type Options struct {
	Creator            TaskCreator
	Agent              agent.Agent
	Providers          *shared.Providers
	Classifier         Classifier
	Reader             target.Reader
	Recorder           *journal.Recorder
	Memory             NoteStore
	Host               string
	MemoryNotes        int
	Language           string
	Limits             Limits
	Budget             core.Budget
	StatePath          string
	Cooldown           time.Duration
	Interval           time.Duration
	KeepConversation   bool
	ContextMaxMessages int
	Conversations      ConversationStore
	Runs               RunStore
	Now                func() time.Time
	Logger             *slog.Logger
}

// периодическая LLM-проверка сервера, заметки и сжатие диалога.
type Watcher struct {
	creator          TaskCreator
	agent            agent.Agent
	providers        *shared.Providers
	classifier       Classifier
	reader           target.Reader
	recorder         *journal.Recorder
	memory           NoteStore
	host             string
	memoryNotes      int
	language         string
	limits           Limits
	budget           core.Budget
	statePath        string
	cooldown         time.Duration
	defaultInterval  time.Duration
	interval         time.Duration
	keepConversation bool
	contextMax       int
	conversations    ConversationStore
	runs             RunStore
	nowFn            func() time.Time
	logger           *slog.Logger

	runMu           sync.Mutex
	mu              sync.Mutex
	state           watcherState
	paused          bool
	stats           Stats
	intervalChanged chan struct{}
}

// ValidateInterval проверяет допустимый интервал админского override.
func ValidateInterval(interval time.Duration) error {
	if interval < MinInterval || interval > MaxInterval {
		return fmt.Errorf("watcher interval %s: must be between %s and %s", interval, MinInterval, MaxInterval)
	}
	return nil
}

// New проверяет аргументы и загружает состояние наблюдения с диска.
func New(opts Options) (*Watcher, error) {
	switch {
	case opts.Creator == nil:
		return nil, errors.New("watcher: task creator is required")
	case opts.Agent == nil:
		return nil, errors.New("watcher: agent service is required")
	case opts.Providers == nil:
		return nil, errors.New("watcher: tool providers registry is required")
	case opts.StatePath == "":
		return nil, errors.New("watcher: state path is required")
	case strings.TrimSpace(opts.Budget.Model) == "" || strings.TrimSpace(opts.Budget.Pool) == "":
		return nil, errors.New("watcher: budget model and pool are required")
	case opts.Cooldown <= 0:
		return nil, errors.New("watcher: cooldown must be positive")
	case opts.Interval <= 0:
		return nil, errors.New("watcher: interval must be positive")
	case opts.ContextMaxMessages <= 0:
		return nil, errors.New("watcher: context max messages must be positive")
	case opts.KeepConversation && opts.Conversations == nil:
		return nil, errors.New("watcher: conversation store is required when keep conversation is enabled")
	}
	if _, err := NewToolbox(ToolboxOptions{
		Classifier: opts.Classifier, Reader: opts.Reader, Recorder: opts.Recorder,
		Creator: opts.Creator, Limits: opts.Limits, Memory: opts.Memory,
		Host: opts.Host, MemoryNotes: opts.MemoryNotes, Logger: opts.Logger,
	}); err != nil {
		return nil, err
	}
	state, err := loadState(opts.StatePath)
	if err != nil {
		return nil, err
	}
	if !opts.KeepConversation {
		state.ConversationID = ""
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Watcher{
		creator: opts.Creator, agent: opts.Agent, providers: opts.Providers,
		classifier: opts.Classifier, reader: opts.Reader, recorder: opts.Recorder,
		memory: opts.Memory, host: opts.Host, memoryNotes: opts.MemoryNotes,
		language: opts.Language, limits: opts.Limits, budget: opts.Budget,
		statePath: opts.StatePath, cooldown: opts.Cooldown,
		defaultInterval: opts.Interval, interval: opts.Interval,
		keepConversation: opts.KeepConversation, contextMax: opts.ContextMaxMessages,
		conversations: opts.Conversations, runs: opts.Runs, nowFn: nowFn, logger: logger,
		state: state, intervalChanged: make(chan struct{}, 1),
	}, nil
}

// SetPaused включает или выключает фоновые тики watcher.
func (w *Watcher) SetPaused(paused bool) {
	w.mu.Lock()
	w.paused = paused
	w.mu.Unlock()
}

// Paused сообщает, стоит ли watcher на паузе.
func (w *Watcher) Paused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.paused
}

// SetInterval меняет эффективный интервал тиков без рестарта.
func (w *Watcher) SetInterval(interval time.Duration) error {
	if err := ValidateInterval(interval); err != nil {
		return err
	}
	w.mu.Lock()
	w.interval = interval
	w.mu.Unlock()
	select {
	case w.intervalChanged <- struct{}{}:
	default:
	}
	return nil
}

// Snapshot возвращает копию состояния и счётчиков watcher.
func (w *Watcher) Snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	var verdict *StoredVerdict
	if w.state.LastVerdict != nil {
		copied := *w.state.LastVerdict
		verdict = &copied
	}
	return Snapshot{
		Paused: w.paused, Interval: w.interval, DefaultInterval: w.defaultInterval,
		Cooldown: w.cooldown, CooldownUntil: w.state.CooldownUntil,
		KeepConversation: w.keepConversation, ConversationID: w.state.ConversationID,
		ContextMaxMessages: w.contextMax, LastCheckAt: w.state.LastCheckAt,
		LastVerdict: verdict, Stats: w.stats,
	}
}

// ResetCooldown очищает cooldown watcher.
func (w *Watcher) ResetCooldown() error {
	w.mu.Lock()
	w.state.CooldownUntil = time.Time{}
	err := saveState(w.statePath, w.state)
	w.mu.Unlock()
	if err != nil {
		w.noteError(err)
	}
	return err
}

// RunOnce выполняет фоновый тик с учётом паузы и cooldown.
func (w *Watcher) RunOnce(ctx context.Context) (domain.TaskID, bool, error) {
	return w.run(ctx, false)
}

// RunNow выполняет ручную проверку вне cooldown и интервала с тем же бюджетом.
func (w *Watcher) RunNow(ctx context.Context) (domain.TaskID, bool, error) {
	return w.run(ctx, true)
}

func (w *Watcher) run(ctx context.Context, manual bool) (domain.TaskID, bool, error) {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	if !manual && w.Paused() {
		return "", false, nil
	}
	now := w.nowFn().UTC()
	w.mu.Lock()
	if !manual && !w.state.CooldownUntil.IsZero() && now.Before(w.state.CooldownUntil) {
		w.stats.Ticks++
		w.mu.Unlock()
		return "", false, nil
	}
	w.stats.Ticks++
	conversationID := w.state.ConversationID
	w.mu.Unlock()

	if w.keepConversation && conversationID != "" {
		history, err := w.conversations.LoadHistory(ctx, conversationID)
		if err != nil {
			w.noteError(err)
			return "", false, fmt.Errorf("watcher: load conversation history: %w", err)
		}
		if len(history) >= w.contextMax {
			if err := w.compact(ctx, conversationID); err != nil {
				return "", false, err
			}
			conversationID = ""
		}
	}

	toolbox, err := w.newToolbox(false)
	if err != nil {
		w.noteError(err)
		return "", false, err
	}
	w.mu.Lock()
	w.stats.Checks++
	w.mu.Unlock()
	cfg := SessionConfig{
		Text:           prompts.WatcherTask(),
		SystemPrompt:   prompts.WatcherSystem(w.indexLines(), w.language),
		ConversationID: conversationID,
		Ephemeral:      !w.keepConversation,
		Budget:         w.budget,
	}
	runID := newRunID(w.nowFn().UTC(), "check")
	startedAt := w.nowFn().UTC()
	trigger := "tick"
	if manual {
		trigger = "manual"
	}
	outcome, sessionErr := RunSession(ctx, w.agent, w.providers, toolbox, cfg)
	completedAt := w.nowFn().UTC()
	w.addNotes(toolbox.NotesWritten())
	createdID, created := toolbox.CreatedTask()
	record := func(verdict *VerdictInput, taskID domain.TaskID, created bool, runErr error) {
		w.recordRun(w.buildRunRecord(runID, "check", trigger, startedAt, completedAt,
			cfg, outcome, toolbox, sessionErr, runErr, verdict, taskID, created))
	}
	if sessionErr != nil {
		if created {
			verdict, _ := toolbox.Verdict()
			record(&verdict, createdID, true, nil)
			w.logger.Warn("watcher session failed after task creation",
				"task", string(createdID), "error", sessionErr)
			return w.finishCreated(createdID, verdict, outcome, completedAt)
		}
		record(nil, "", false, nil)
		w.noteError(sessionErr)
		w.persistConversation(outcome.ConversationID)
		return "", false, fmt.Errorf("watcher: session: %w", sessionErr)
	}
	if createErr := toolbox.CreateError(); createErr != nil {
		record(nil, "", false, createErr)
		w.noteError(createErr)
		w.persistConversation(outcome.ConversationID)
		return "", false, fmt.Errorf("watcher: create task: %w", createErr)
	}
	verdict, ok := toolbox.Verdict()
	if !ok {
		err := errors.New("watcher: session ended without verdict")
		record(nil, "", false, err)
		w.noteError(err)
		w.persistConversation(outcome.ConversationID)
		return "", false, err
	}
	if verdict.OK {
		if outcome.Result.Status != core.StatusSucceeded {
			err := fmt.Errorf("watcher: session status %s: %s", outcome.Result.Status, outcome.Result.Error)
			record(&verdict, "", false, err)
			w.noteError(err)
			w.persistConversation(outcome.ConversationID)
			return "", false, err
		}
		w.logger.Info("watcher check ok", "summary", verdict.Summary,
			"turns", outcome.Result.Turns, "tool_calls", outcome.Result.ToolCalls,
			"cost_usd", outcome.Result.CostUSD, "input_tokens", outcome.Result.InputTokens,
			"output_tokens", outcome.Result.OutputTokens)
		record(&verdict, "", false, nil)
		if err := w.finishOK(verdict, outcome, completedAt); err != nil {
			return "", false, err
		}
		return "", false, nil
	}
	if !created {
		err := errors.New("watcher: problem verdict without created task")
		record(&verdict, "", false, err)
		w.noteError(err)
		w.persistConversation(outcome.ConversationID)
		return "", false, err
	}
	if outcome.Result.Status != core.StatusSucceeded {
		w.logger.Warn("watcher session ended after task creation",
			"task", string(createdID), "status", outcome.Result.Status, "error", outcome.Result.Error)
	}
	record(&verdict, createdID, true, nil)
	return w.finishCreated(createdID, verdict, outcome, completedAt)
}

func (w *Watcher) compact(ctx context.Context, conversationID string) error {
	toolbox, err := w.newToolbox(true)
	if err != nil {
		w.noteError(err)
		return err
	}
	cfg := SessionConfig{
		Text:           prompts.WatcherCompactionTask(),
		SystemPrompt:   prompts.WatcherCompactionSystem(w.indexLines(), w.language),
		ConversationID: conversationID,
		Ephemeral:      false,
		Budget:         w.budget,
	}
	runID := newRunID(w.nowFn().UTC(), "compaction")
	startedAt := w.nowFn().UTC()
	outcome, err := RunSession(ctx, w.agent, w.providers, toolbox, cfg)
	finishedAt := w.nowFn().UTC()
	w.addNotes(toolbox.NotesWritten())
	record := func(runErr error) {
		w.recordRun(w.buildRunRecord(runID, "compaction", "auto", startedAt, finishedAt,
			cfg, outcome, toolbox, err, runErr, nil, "", false))
	}
	if err != nil {
		wrapped := fmt.Errorf("watcher: compact: %w", err)
		record(wrapped)
		w.noteError(wrapped)
		return wrapped
	}
	if outcome.Result.Status != core.StatusSucceeded {
		wrapped := fmt.Errorf("watcher: compact status %s: %s", outcome.Result.Status, outcome.Result.Error)
		record(wrapped)
		w.noteError(wrapped)
		return wrapped
	}
	record(nil)
	w.mu.Lock()
	w.state.ConversationID = ""
	w.stats.Compactions++
	err = saveState(w.statePath, w.state)
	w.mu.Unlock()
	if err != nil {
		w.noteError(err)
		return err
	}
	w.logger.Info("watcher conversation compacted", "conversation_id", conversationID,
		"turns", outcome.Result.Turns, "note_writes", toolbox.NotesWritten())
	return nil
}

func (w *Watcher) buildRunRecord(
	id, kind, trigger string,
	startedAt, finishedAt time.Time,
	cfg SessionConfig,
	outcome RunOutcome,
	toolbox *Toolbox,
	sessionErr, runErr error,
	verdict *VerdictInput,
	taskID domain.TaskID,
	created bool,
) RunRecord {
	errText := ""
	appendErr := func(err error) {
		if err == nil {
			return
		}
		text := err.Error()
		if text == "" || strings.Contains(errText, text) {
			return
		}
		if errText != "" {
			errText += "; "
		}
		errText += text
	}
	appendErr(sessionErr)
	appendErr(runErr)
	if strings.TrimSpace(errText) == "" {
		errText = outcome.Result.Error
	}
	status := string(outcome.Result.Status)
	if status == "" {
		if errText != "" {
			status = string(core.StatusFailed)
		} else {
			status = "unknown"
		}
	}
	summary := RunSummary{
		ID: id, Kind: kind, Trigger: trigger,
		StartedAt: startedAt.UTC(), FinishedAt: finishedAt.UTC(),
		Status: status, StopReason: string(outcome.Result.Reason), Error: errText,
		ConversationID: outcome.ConversationID, SessionID: outcome.SessionID,
		Turns: outcome.Result.Turns, ToolCalls: outcome.Result.ToolCalls,
		CostUSD: outcome.Result.CostUSD, Currency: outcome.Result.Currency,
		InputTokens: outcome.Result.InputTokens, OutputTokens: outcome.Result.OutputTokens,
		TaskID: string(taskID),
	}
	if created {
		summary.TaskID = string(taskID)
	}
	if verdict != nil {
		ok := verdict.OK
		summary.VerdictOK = &ok
		summary.VerdictSummary = verdict.Summary
		summary.VerdictTask = verdict.Task
	}
	if toolbox != nil {
		summary.NotesWritten = toolbox.NotesWritten()
	}
	messages := outcome.Messages
	if messages == nil {
		messages = []RunMessage{}
	}
	return RunRecord{
		RunSummary: summary, SystemPrompt: cfg.SystemPrompt, Prompt: cfg.Text, Messages: messages,
	}
}

func (w *Watcher) recordRun(record RunRecord) {
	if w.runs == nil {
		return
	}
	if err := w.runs.Record(record); err != nil {
		w.logger.Warn("watcher run archive failed", "run", record.ID, "error", err)
	}
}

func (w *Watcher) finishOK(verdict VerdictInput, outcome RunOutcome, now time.Time) error {
	w.mu.Lock()
	w.stats.OKChecks++
	w.state.LastVerdict = &StoredVerdict{OK: true, Summary: verdict.Summary, At: now}
	w.state.LastCheckAt = now
	if w.keepConversation && outcome.ConversationID != "" {
		w.state.ConversationID = outcome.ConversationID
	}
	err := saveState(w.statePath, w.state)
	w.mu.Unlock()
	if err != nil {
		w.noteError(err)
	}
	return err
}

func (w *Watcher) finishCreated(
	id domain.TaskID,
	verdict VerdictInput,
	outcome RunOutcome,
	now time.Time,
) (domain.TaskID, bool, error) {
	if verdict.Summary == "" {
		verdict.Summary = "task created"
	}
	w.mu.Lock()
	w.stats.TasksCreated++
	w.state.CooldownUntil = now.Add(w.cooldown)
	w.state.LastVerdict = &StoredVerdict{
		OK: false, Summary: verdict.Summary, Task: verdict.Task, At: now,
	}
	w.state.LastCheckAt = now
	if w.keepConversation && outcome.ConversationID != "" {
		w.state.ConversationID = outcome.ConversationID
	}
	err := saveState(w.statePath, w.state)
	w.mu.Unlock()
	if err != nil {
		w.noteError(err)
		return id, true, err
	}
	w.logger.Info("watcher task created", "task", string(id),
		"turns", outcome.Result.Turns, "tool_calls", outcome.Result.ToolCalls,
		"cost_usd", outcome.Result.CostUSD, "input_tokens", outcome.Result.InputTokens,
		"output_tokens", outcome.Result.OutputTokens)
	return id, true, nil
}

func (w *Watcher) persistConversation(conversationID string) {
	if !w.keepConversation || conversationID == "" {
		return
	}
	w.mu.Lock()
	if w.state.ConversationID == conversationID {
		w.mu.Unlock()
		return
	}
	w.state.ConversationID = conversationID
	err := saveState(w.statePath, w.state)
	w.mu.Unlock()
	if err != nil {
		w.noteError(err)
	}
}

func (w *Watcher) newToolbox(notesOnly bool) (*Toolbox, error) {
	return NewToolbox(ToolboxOptions{
		Classifier: w.classifier, Reader: w.reader, Recorder: w.recorder,
		Creator: w.creator, Limits: w.limits, Memory: w.memory,
		Host: w.host, MemoryNotes: w.memoryNotes, NotesOnly: notesOnly,
		Logger: w.logger,
	})
}

func (w *Watcher) indexLines() []string {
	notes, err := w.memory.NoteIndex(w.host, "", w.memoryNotes)
	if err != nil {
		w.logger.Warn("load memory note index failed, starting without notes", "error", err)
		return nil
	}
	lines := make([]string, 0, len(notes))
	for _, note := range notes {
		if note.Name != "" {
			lines = append(lines, note.IndexLine())
		}
	}
	return lines
}

func (w *Watcher) addNotes(count int) {
	if count == 0 {
		return
	}
	w.mu.Lock()
	w.stats.Notes += count
	w.mu.Unlock()
}

func (w *Watcher) noteError(err error) {
	w.mu.Lock()
	w.stats.Errors++
	w.stats.LastError = err.Error()
	w.mu.Unlock()
}

// Run запускает немедленную проверку и периодические тики до отмены контекста.
func (w *Watcher) Run(ctx context.Context) error {
	if _, _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
		w.logger.Error("watcher check failed", "error", err)
	}
	for {
		w.mu.Lock()
		interval := w.interval
		w.mu.Unlock()
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-w.intervalChanged:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			if _, _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
				w.logger.Error("watcher check failed", "error", err)
			}
		}
	}
}
