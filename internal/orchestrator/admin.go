// admin.go: DTO и сервис технической админки поверх задач, журнала, памяти, гейта и watcher.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/agents/watcher"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
)

const (
	// AdminMetricsHistoryLimit предел истории наблюдений в JSON-хранилище админки.
	AdminMetricsHistoryLimit = 120
	adminJournalLimit        = 200
	adminMemoryLimit         = 200
	adminTasksLimit          = 100
)

// AdminDiskMetric заполнение файловой системы.
type AdminDiskMetric struct {
	Filesystem  string `json:"filesystem"`
	Mount       string `json:"mount"`
	UsedPercent int    `json:"used_percent"`
	UsedKB      uint64 `json:"used_kb"`
	TotalKB     uint64 `json:"total_kb"`
}

// AdminHTTPSMetric состояние HTTPS и сертификата.
type AdminHTTPSMetric struct {
	Port          int        `json:"port"`
	Listening     bool       `json:"listening"`
	Reachable     bool       `json:"reachable"`
	CertExpiresAt *time.Time `json:"cert_expires_at,omitempty"`
	CertDaysLeft  *float64   `json:"cert_days_left,omitempty"`
}

// AdminBackupMetric свежесть бэкапа.
type AdminBackupMetric struct {
	Dir        string     `json:"dir"`
	Checked    bool       `json:"checked"`
	LatestAt   *time.Time `json:"latest_at,omitempty"`
	AgeSeconds *float64   `json:"age_seconds,omitempty"`
}

// AdminObservation простые метрики сервера, собранные read-командами.
type AdminObservation struct {
	CollectedAt          time.Time           `json:"collected_at"`
	Load1                float64             `json:"load1"`
	Load5                float64             `json:"load5"`
	Load15               float64             `json:"load15"`
	UptimeSeconds        float64             `json:"uptime_seconds"`
	MemoryTotalBytes     uint64              `json:"memory_total_bytes"`
	MemoryAvailableBytes uint64              `json:"memory_available_bytes"`
	MemoryUsedPercent    float64             `json:"memory_used_percent"`
	Disks                []AdminDiskMetric   `json:"disks"`
	FailedUnits          []string            `json:"failed_units"`
	ListeningPorts       []int               `json:"listening_ports"`
	HTTPS                *AdminHTTPSMetric   `json:"https,omitempty"`
	Backups              []AdminBackupMetric `json:"backups"`
	OOMEvents            int                 `json:"oom_events"`
}

// AdminTaskCounts задачи по состояниям.
type AdminTaskCounts struct {
	Total            int `json:"total"`
	Investigating    int `json:"investigating"`
	AwaitingApproval int `json:"awaiting_approval"`
	AwaitingReply    int `json:"awaiting_reply"`
	Executing        int `json:"executing"`
	Verifying        int `json:"verifying"`
	Done             int `json:"done"`
	Failed           int `json:"failed"`
}

// AdminUsageSummary суммарный расход по задачам.
type AdminUsageSummary struct {
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	Cost             float64 `json:"cost"`
	Currency         string  `json:"currency"`
	Turns            int     `json:"turns"`
	ToolCalls        int     `json:"tool_calls"`
	TasksWithUsage   int     `json:"tasks_with_usage"`
}

// AdminTaskItem строка задачи для дашборда.
type AdminTaskItem struct {
	ID        string        `json:"id"`
	State     string        `json:"state"`
	Text      string        `json:"text,omitempty"`
	Message   string        `json:"message"`
	Failed    string        `json:"failed,omitempty"`
	Risk      string        `json:"risk,omitempty"`
	UpdatedAt time.Time     `json:"updated_at"`
	Usage     *domain.Usage `json:"usage,omitempty"`
}

// AdminTasks сводка задач и расхода.
type AdminTasks struct {
	Counts AdminTaskCounts   `json:"counts"`
	Usage  AdminUsageSummary `json:"usage"`
	Items  []AdminTaskItem   `json:"items"`
}

// AdminWatcherStats счётчики watcher.
type AdminWatcherStats struct {
	Ticks        int    `json:"ticks"`
	Checks       int    `json:"checks"`
	TasksCreated int    `json:"tasks_created"`
	OKChecks     int    `json:"ok_checks"`
	Errors       int    `json:"errors"`
	Notes        int    `json:"notes"`
	Compactions  int    `json:"compactions"`
	LastError    string `json:"last_error,omitempty"`
}

// AdminWatcherNote запись индекса именованных заметок.
type AdminWatcherNote struct {
	Name        string    `json:"name"`
	Scope       string    `json:"scope"`
	Host        string    `json:"host,omitempty"`
	Description string    `json:"description"`
	Updated     time.Time `json:"updated"`
}

// AdminWatcherRun строка архива прогонов watcher.
type AdminWatcherRun struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	Trigger        string    `json:"trigger"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	Status         string    `json:"status"`
	StopReason     string    `json:"stop_reason,omitempty"`
	Error          string    `json:"error,omitempty"`
	VerdictOK      *bool     `json:"verdict_ok,omitempty"`
	VerdictSummary string    `json:"verdict_summary,omitempty"`
	VerdictTask    string    `json:"verdict_task,omitempty"`
	TaskID         string    `json:"task_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	Turns          int       `json:"turns"`
	ToolCalls      int       `json:"tool_calls"`
	CostUSD        float64   `json:"cost_usd"`
	Currency       string    `json:"currency,omitempty"`
	InputTokens    int64     `json:"input_tokens"`
	OutputTokens   int64     `json:"output_tokens"`
	NotesWritten   int       `json:"notes_written"`
}

// AdminWatcherRunDetail полный прогон watcher с промптами и транскриптом.
type AdminWatcherRunDetail struct {
	AdminWatcherRun
	SystemPrompt string             `json:"system_prompt,omitempty"`
	Prompt       string             `json:"prompt,omitempty"`
	Messages     []AdminChatMessage `json:"messages"`
}

// AdminWatcher сводка watcher для админки.
type AdminWatcher struct {
	Enabled              bool                   `json:"enabled"`
	Paused               bool                   `json:"paused"`
	Interval             string                 `json:"interval"`
	DefaultInterval      string                 `json:"default_interval"`
	IntervalOverride     string                 `json:"interval_override,omitempty"`
	Cooldown             string                 `json:"cooldown"`
	CooldownUntil        *time.Time             `json:"cooldown_until,omitempty"`
	KeepConversation     bool                   `json:"keep_conversation"`
	ConversationID       string                 `json:"conversation_id,omitempty"`
	ConversationMessages int                    `json:"conversation_messages"`
	LastCheckAt          *time.Time             `json:"last_check_at,omitempty"`
	LastVerdict          *watcher.StoredVerdict `json:"last_verdict,omitempty"`
	Notes                []AdminWatcherNote     `json:"notes"`
	Runs                 []AdminWatcherRun      `json:"runs"`
	RunsError            string                 `json:"runs_error,omitempty"`
	Stats                AdminWatcherStats      `json:"stats"`
}

// AdminMetrics последнее наблюдение и история.
type AdminMetrics struct {
	Last         *AdminObservation  `json:"last,omitempty"`
	History      []AdminObservation `json:"history"`
	HistoryLimit int                `json:"history_limit"`
}

// AdminJournalEvent событие журнала для админки.
type AdminJournalEvent struct {
	Ts         time.Time `json:"ts"`
	Task       string    `json:"task"`
	Actor      string    `json:"actor"`
	Type       string    `json:"type"`
	Content    string    `json:"content"`
	Text       string    `json:"text,omitempty"`
	Preflight  bool      `json:"preflight,omitempty"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Output     string    `json:"output,omitempty"`
	OutputFile string    `json:"output_file,omitempty"`
}

// AdminJournal последние события журнала.
type AdminJournal struct {
	Total  int                 `json:"total"`
	Events []AdminJournalEvent `json:"events"`
	Error  string              `json:"error,omitempty"`
}

// AdminMemoryNote заметка памяти.
type AdminMemoryNote struct {
	Ts          time.Time     `json:"ts"`
	Updated     time.Time     `json:"updated"`
	Source      string        `json:"source"`
	Scope       string        `json:"scope"`
	Host        string        `json:"host,omitempty"`
	Task        domain.TaskID `json:"task,omitempty"`
	Name        string        `json:"name,omitempty"`
	Description string        `json:"description,omitempty"`
	Text        string        `json:"text"`
	Key         string        `json:"key"`
}

// AdminChatSummary строка списка диалогов агента в админке.
type AdminChatSummary struct {
	Task           string    `json:"task"`
	TaskText       string    `json:"task_text,omitempty"`
	State          string    `json:"state,omitempty"`
	Kind           string    `json:"kind"`
	ConversationID string    `json:"conversation_id"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// AdminChats список диалогов агента; полная история загружается по требованию.
type AdminChats struct {
	Total int                `json:"total"`
	Items []AdminChatSummary `json:"items"`
	Error string             `json:"error,omitempty"`
}

// AdminChatPart часть сообщения чата агента.
type AdminChatPart struct {
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Data       string `json:"data,omitempty"`
}

// AdminChatMessage сообщение чата агента.
type AdminChatMessage struct {
	Role  string          `json:"role"`
	Parts []AdminChatPart `json:"parts"`
}

// AdminChat полная история одного диалога агента.
type AdminChat struct {
	ConversationID string             `json:"conversation_id"`
	Task           string             `json:"task"`
	TaskText       string             `json:"task_text,omitempty"`
	Kind           string             `json:"kind"`
	Messages       []AdminChatMessage `json:"messages"`
}

// AdminGateState сводка гейта.
type AdminGateState struct {
	Warnings  []string `json:"warnings"`
	LastError string   `json:"last_error,omitempty"`
}

// AdminGateCheck результат проверки команды гейтом.
type AdminGateCheck struct {
	Class string `json:"class"`
	Rule  string `json:"rule"`
	Cause string `json:"cause,omitempty"`
}

// AdminState полный снимок админки.
type AdminState struct {
	Now         time.Time         `json:"now"`
	TargetHost  string            `json:"target_host"`
	Tasks       AdminTasks        `json:"tasks"`
	Watcher     AdminWatcher      `json:"watcher"`
	Metrics     AdminMetrics      `json:"metrics"`
	Journal     AdminJournal      `json:"journal"`
	Chats       AdminChats        `json:"chats"`
	Memory      []AdminMemoryNote `json:"memory"`
	MemoryError string            `json:"memory_error,omitempty"`
	Config      json.RawMessage   `json:"config"`
	Gate        AdminGateState    `json:"gate"`
	Settings    AdminSettings     `json:"settings"`
}

// AdminTaskLister узкая часть TaskService для админки.
type AdminTaskLister interface {
	List(ctx context.Context) ([]domain.TaskView, error)
}

// AdminGate узкая часть гейта для админки.
type AdminGate interface {
	Classify(command string) gate.Result
	LastWarnings() []string
	LastError() error
	Reload() ([]string, error)
}

// AdminConversationStore история диалогов ядра (filestore).
type AdminConversationStore interface {
	ListConversations(ctx context.Context, userID string) ([]core.Conversation, error)
	LoadHistory(ctx context.Context, conversationID string) ([]core.Message, error)
}

// AdminMetricsCollector пассивный сбор простых метрик сервера read-командами.
type AdminMetricsCollector interface {
	Collect(ctx context.Context) (watcher.TargetMetrics, error)
}

// AdminWatcherControl управление watcher для админки.
type AdminWatcherControl interface {
	Snapshot() watcher.Snapshot
	SetPaused(paused bool)
	ResetCooldown() error
	SetInterval(interval time.Duration) error
	RunNow(ctx context.Context) (domain.TaskID, bool, error)
}

// AdminWatcherRunResult результат ручного запуска проверки watcher.
type AdminWatcherRunResult struct {
	OK      bool   `json:"ok"`
	Created bool   `json:"created"`
	TaskID  string `json:"task_id,omitempty"`
}

// AdminNoteRef выбор заметки для удаления из админки.
type AdminNoteRef struct {
	Key   string `json:"key,omitempty"`
	Scope string `json:"scope,omitempty"`
	Host  string `json:"host,omitempty"`
	Name  string `json:"name,omitempty"`
}

var (
	// ErrInvalidWatcherInterval невалидный формат или границы интервала.
	ErrInvalidWatcherInterval = errors.New("invalid watcher interval")
	// ErrWatcherDisabled действие недоступно без включённого watcher.
	ErrWatcherDisabled = errors.New("watcher is disabled")
	// ErrNoteNotFound заметка для удаления не найдена.
	ErrNoteNotFound = memory.ErrNoteNotFound
	// ErrWatcherRunNotFound прогон watcher не найден.
	ErrWatcherRunNotFound = watcher.ErrRunNotFound
)

// AdminOptions зависимости AdminService.
type AdminOptions struct {
	Tasks       AdminTaskLister
	TaskRepo    TaskRepository
	Sessions    AdminConversationStore
	Gate        AdminGate
	Metrics     AdminMetricsCollector
	Watcher     AdminWatcherControl
	WatcherRuns watcher.RunStore
	Memory      memory.Memory
	Store       *AdminStore
	Config      *config.Config
	JournalPath string
	TargetHost  string
	Logger      *slog.Logger
	Now         func() time.Time
}

// AdminService собирает данные админки и выполняет безопасные действия.
type AdminService struct {
	tasks       AdminTaskLister
	taskRepo    TaskRepository
	sessions    AdminConversationStore
	gate        AdminGate
	metrics     AdminMetricsCollector
	watcher     AdminWatcherControl
	watcherRuns watcher.RunStore
	memory      memory.Memory
	store       *AdminStore
	config      *config.Config
	configJSON  json.RawMessage
	journalPath string
	targetHost  string
	logger      *slog.Logger
	nowFn       func() time.Time
}

// NewAdminService проверяет зависимости и применяет сохранённую паузу watcher.
func NewAdminService(opts AdminOptions) (*AdminService, error) {
	switch {
	case opts.Tasks == nil:
		return nil, errors.New("admin: task lister is required")
	case opts.Gate == nil:
		return nil, errors.New("admin: gate is required")
	case opts.Store == nil:
		return nil, errors.New("admin: store is required")
	case opts.Config == nil:
		return nil, errors.New("admin: config is required")
	case strings.TrimSpace(opts.JournalPath) == "":
		return nil, errors.New("admin: journal path is required")
	}
	configJSON, err := json.Marshal(opts.Config)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	settings := opts.Store.Settings()
	if opts.Watcher != nil {
		if settings.WatcherPaused {
			opts.Watcher.SetPaused(true)
		}
		if settings.WatcherInterval != "" {
			interval, parseErr := time.ParseDuration(settings.WatcherInterval)
			if parseErr != nil {
				return nil, fmt.Errorf("admin interval %q: %w", settings.WatcherInterval, parseErr)
			}
			if err := opts.Watcher.SetInterval(interval); err != nil {
				return nil, fmt.Errorf("admin interval %q: %w", settings.WatcherInterval, err)
			}
		}
	}
	return &AdminService{
		tasks: opts.Tasks, taskRepo: opts.TaskRepo, sessions: opts.Sessions,
		gate: opts.Gate, metrics: opts.Metrics, watcher: opts.Watcher, watcherRuns: opts.WatcherRuns,
		memory: opts.Memory, store: opts.Store, config: opts.Config,
		configJSON: configJSON, journalPath: opts.JournalPath, targetHost: opts.TargetHost,
		logger: logger, nowFn: nowFn,
	}, nil
}

// State собирает полный снимок админки.
func (s *AdminService) State(ctx context.Context) (AdminState, error) {
	now := s.nowFn().UTC()
	views, err := s.tasks.List(ctx)
	if err != nil {
		return AdminState{}, err
	}
	state := AdminState{
		Now:        now,
		TargetHost: s.targetHost,
		Tasks:      buildAdminTasks(views),
		Config:     s.configJSON,
		Gate:       s.gateState(),
		Settings:   s.store.Settings(),
		Watcher:    s.watcherState(ctx),
		Metrics:    s.metricsState(),
		Journal:    s.journalState(),
		Chats:      s.chatsState(ctx),
		Memory:     []AdminMemoryNote{},
	}
	if state.Journal.Error != "" {
		s.logger.Warn("read admin journal failed", "error", state.Journal.Error)
	}
	if s.memory != nil {
		var notes []memory.Note
		var noteErr error
		if all, ok := s.memory.(interface {
			AllNotes(limit int) ([]memory.Note, error)
		}); ok {
			notes, noteErr = all.AllNotes(0)
		} else {
			notes, noteErr = s.memory.Notes(s.targetHost, adminMemoryLimit)
		}
		if noteErr != nil {
			state.MemoryError = noteErr.Error()
			s.logger.Warn("read admin memory failed", "error", noteErr)
		} else {
			state.Memory = buildAdminMemory(notes)
		}
	}
	return state, nil
}

// CollectMetricsNow собирает простые метрики сервера и сохраняет их в JSON-хранилище.
func (s *AdminService) CollectMetricsNow(ctx context.Context) (AdminObservation, error) {
	if s.metrics == nil {
		return AdminObservation{}, errors.New("admin: metrics collector is unavailable")
	}
	metrics, err := s.metrics.Collect(ctx)
	if err != nil {
		return AdminObservation{}, err
	}
	if err := s.store.RecordObservation(metrics); err != nil {
		return AdminObservation{}, err
	}
	return adminObservation(metrics), nil
}

// SetWatcherPaused сохраняет паузу в JSON-хранилище и применяет её к watcher.
func (s *AdminService) SetWatcherPaused(ctx context.Context, paused bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.watcher == nil {
		return ErrWatcherDisabled
	}
	if err := s.store.SetWatcherPaused(paused); err != nil {
		return err
	}
	s.watcher.SetPaused(paused)
	return nil
}

// ResetCooldown сбрасывает cooldown watcher.
func (s *AdminService) ResetCooldown(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.watcher == nil {
		return ErrWatcherDisabled
	}
	return s.watcher.ResetCooldown()
}

// WatcherRun возвращает полный сохранённый прогон watcher по id.
func (s *AdminService) WatcherRun(ctx context.Context, id string) (AdminWatcherRunDetail, error) {
	if err := ctx.Err(); err != nil {
		return AdminWatcherRunDetail{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return AdminWatcherRunDetail{}, errors.New("watcher run: id is required")
	}
	if s.watcherRuns == nil {
		return AdminWatcherRunDetail{}, ErrWatcherRunNotFound
	}
	record, err := s.watcherRuns.Load(id)
	if err != nil {
		return AdminWatcherRunDetail{}, err
	}
	detail := AdminWatcherRunDetail{
		AdminWatcherRun: adminWatcherRun(record.RunSummary),
		SystemPrompt:    record.SystemPrompt,
		Prompt:          record.Prompt,
		Messages:        make([]AdminChatMessage, 0, len(record.Messages)),
	}
	for _, message := range record.Messages {
		item := AdminChatMessage{Role: message.Role, Parts: make([]AdminChatPart, 0, len(message.Parts))}
		for _, part := range message.Parts {
			item.Parts = append(item.Parts, AdminChatPart{
				Kind: part.Kind, Text: part.Text, ToolName: part.ToolName,
				ToolCallID: part.ToolCallID, Arguments: part.Arguments,
				Output: part.Output, Error: part.Error,
			})
		}
		detail.Messages = append(detail.Messages, item)
	}
	return detail, nil
}

// SetWatcherInterval сохраняет override интервала watcher и применяет его без рестарта.
func (s *AdminService) SetWatcherInterval(ctx context.Context, raw string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		defaultInterval := s.config.WatcherInterval.Duration()
		if err := s.store.ResetWatcherInterval(); err != nil {
			return err
		}
		if s.watcher != nil {
			if err := s.watcher.SetInterval(defaultInterval); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidWatcherInterval, err)
			}
		}
		return nil
	}
	interval, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidWatcherInterval, err)
	}
	if err := watcher.ValidateInterval(interval); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidWatcherInterval, err)
	}
	if err := s.store.SetWatcherInterval(interval); err != nil {
		return err
	}
	if s.watcher != nil {
		if err := s.watcher.SetInterval(interval); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidWatcherInterval, err)
		}
	}
	return nil
}

// RunWatcherNow запускает одну ручную проверку watcher вне cooldown и интервала.
func (s *AdminService) RunWatcherNow(ctx context.Context) (AdminWatcherRunResult, error) {
	if err := ctx.Err(); err != nil {
		return AdminWatcherRunResult{}, err
	}
	if s.watcher == nil {
		return AdminWatcherRunResult{}, ErrWatcherDisabled
	}
	id, created, err := s.watcher.RunNow(context.WithoutCancel(ctx))
	if err != nil {
		return AdminWatcherRunResult{}, err
	}
	return AdminWatcherRunResult{OK: true, Created: created, TaskID: string(id)}, nil
}

// DeleteNote удаляет заметку памяти (именованную или анонимную по key).
func (s *AdminService) DeleteNote(ctx context.Context, ref AdminNoteRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.memory == nil {
		return errors.New("admin: memory is unavailable")
	}
	deleter, ok := s.memory.(interface {
		DeleteNotes(memory.DeleteRequest) error
	})
	if !ok {
		return errors.New("admin: memory deletion is unavailable")
	}
	err := deleter.DeleteNotes(memory.DeleteRequest{
		Key: ref.Key, Scope: ref.Scope, Host: ref.Host, Name: ref.Name,
	})
	if errors.Is(err, memory.ErrNoteNotFound) {
		return ErrNoteNotFound
	}
	return err
}

// CheckGate классифицирует команду без исполнения.
func (s *AdminService) CheckGate(ctx context.Context, command string) (AdminGateCheck, error) {
	if err := ctx.Err(); err != nil {
		return AdminGateCheck{}, err
	}
	result := s.gate.Classify(command)
	return AdminGateCheck{
		Class: string(result.Class), Rule: result.Rule, Cause: result.Cause,
	}, nil
}

// ReloadGate перечитывает файлы гейта; при ошибке возвращает прошлое состояние и ошибку.
func (s *AdminService) ReloadGate(ctx context.Context) (AdminGateState, error) {
	if err := ctx.Err(); err != nil {
		return AdminGateState{}, err
	}
	_, err := s.gate.Reload()
	state := s.gateState()
	return state, err
}

// Chat возвращает полную историю диалога агента по conversation id из задач.
func (s *AdminService) Chat(ctx context.Context, id string) (AdminChat, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return AdminChat{}, errors.New("chat: conversation id is required")
	}
	if s.sessions == nil || s.taskRepo == nil {
		return AdminChat{}, errors.New("chat: conversation store is unavailable")
	}
	summary, ok, err := s.findChat(id)
	if err != nil {
		return AdminChat{}, err
	}
	if !ok {
		return AdminChat{}, fmt.Errorf("chat %q: not found", id)
	}
	history, err := s.sessions.LoadHistory(ctx, id)
	if err != nil {
		return AdminChat{}, fmt.Errorf("chat %q: %w", id, err)
	}
	chat := AdminChat{
		ConversationID: id, Task: summary.Task, TaskText: summary.TaskText,
		Kind: summary.Kind, Messages: make([]AdminChatMessage, 0, len(history)),
	}
	for _, message := range history {
		parts := make([]AdminChatPart, 0, len(message.Parts))
		for _, part := range message.Parts {
			item := AdminChatPart{Kind: part.Kind, Text: part.Text}
			if part.ToolCall != nil {
				item.ToolName = part.ToolCall.Name
				item.ToolCallID = part.ToolCall.ID
				item.Arguments = string(part.ToolCall.Arguments)
			}
			if part.ToolResult != nil {
				item.ToolName = part.ToolResult.Name
				item.ToolCallID = part.ToolResult.CallID
				item.Output = string(part.ToolResult.Output)
				item.Error = part.ToolResult.Error
			}
			if len(part.Data) > 0 {
				item.Data = string(part.Data)
			}
			parts = append(parts, item)
		}
		chat.Messages = append(chat.Messages, AdminChatMessage{Role: string(message.Role), Parts: parts})
	}
	return chat, nil
}

func (s *AdminService) chatsState(ctx context.Context) AdminChats {
	out := AdminChats{Items: []AdminChatSummary{}}
	if s.taskRepo == nil || s.sessions == nil {
		return out
	}
	tasks, err := s.taskRepo.List()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	updated := map[string]time.Time{}
	if conversations, listErr := s.sessions.ListConversations(ctx, shared.UserID); listErr == nil {
		for _, conversation := range conversations {
			if conversation.UpdatedAtUnixMillis > 0 {
				updated[conversation.ID] = time.UnixMilli(conversation.UpdatedAtUnixMillis).UTC()
			}
		}
	}
	for _, task := range tasks {
		add := func(kind, id string) {
			if strings.TrimSpace(id) == "" {
				return
			}
			at := task.UpdatedAt
			if value, ok := updated[id]; ok && value.After(at) {
				at = value
			}
			out.Items = append(out.Items, AdminChatSummary{
				Task: string(task.ID), TaskText: task.Text, State: string(task.State),
				Kind: kind, ConversationID: id, UpdatedAt: at,
			})
		}
		add("ops", task.OpsConversationID)
		add("verify", task.VerifyConversationID)
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		if !out.Items[i].UpdatedAt.Equal(out.Items[j].UpdatedAt) {
			return out.Items[i].UpdatedAt.After(out.Items[j].UpdatedAt)
		}
		if out.Items[i].Task != out.Items[j].Task {
			return out.Items[i].Task > out.Items[j].Task
		}
		return out.Items[i].Kind < out.Items[j].Kind
	})
	out.Total = len(out.Items)
	return out
}

func (s *AdminService) findChat(id string) (AdminChatSummary, bool, error) {
	if s.taskRepo == nil {
		return AdminChatSummary{}, false, nil
	}
	tasks, err := s.taskRepo.List()
	if err != nil {
		return AdminChatSummary{}, false, err
	}
	for _, task := range tasks {
		if task.OpsConversationID == id {
			return AdminChatSummary{
				Task: string(task.ID), TaskText: task.Text, State: string(task.State), Kind: "ops",
				ConversationID: id, UpdatedAt: task.UpdatedAt,
			}, true, nil
		}
		if task.VerifyConversationID == id {
			return AdminChatSummary{
				Task: string(task.ID), TaskText: task.Text, State: string(task.State), Kind: "verify",
				ConversationID: id, UpdatedAt: task.UpdatedAt,
			}, true, nil
		}
	}
	return AdminChatSummary{}, false, nil
}

func (s *AdminService) gateState() AdminGateState {
	warnings := append([]string{}, s.gate.LastWarnings()...)
	state := AdminGateState{Warnings: warnings}
	if err := s.gate.LastError(); err != nil {
		state.LastError = err.Error()
	}
	return state
}

func (s *AdminService) watcherState(ctx context.Context) AdminWatcher {
	settings := s.store.Settings()
	defaultInterval := s.config.WatcherInterval.Duration()
	state := AdminWatcher{
		Paused:           settings.WatcherPaused,
		Interval:         defaultInterval.String(),
		DefaultInterval:  defaultInterval.String(),
		IntervalOverride: settings.WatcherInterval,
		Cooldown:         s.config.WatcherCooldown.String(),
		KeepConversation: s.config.WatcherKeepConversation,
		Notes:            s.watcherNotesIndex(),
	}
	if settings.WatcherInterval != "" {
		state.Interval = settings.WatcherInterval
	}
	if s.watcher == nil {
		s.fillWatcherRuns(&state)
		return state
	}
	snap := s.watcher.Snapshot()
	state.Enabled = true
	state.Paused = snap.Paused
	state.Interval = snap.Interval.String()
	state.DefaultInterval = snap.DefaultInterval.String()
	state.Cooldown = snap.Cooldown.String()
	if !snap.CooldownUntil.IsZero() {
		value := snap.CooldownUntil
		state.CooldownUntil = &value
	}
	state.KeepConversation = snap.KeepConversation
	state.ConversationID = snap.ConversationID
	if snap.ConversationID != "" && s.sessions != nil {
		if history, err := s.sessions.LoadHistory(ctx, snap.ConversationID); err == nil {
			state.ConversationMessages = len(history)
		}
	}
	if !snap.LastCheckAt.IsZero() {
		value := snap.LastCheckAt
		state.LastCheckAt = &value
	}
	if snap.LastVerdict != nil {
		verdict := *snap.LastVerdict
		state.LastVerdict = &verdict
	}
	state.Stats = AdminWatcherStats{
		Ticks: snap.Stats.Ticks, Checks: snap.Stats.Checks,
		TasksCreated: snap.Stats.TasksCreated, OKChecks: snap.Stats.OKChecks,
		Errors: snap.Stats.Errors, Notes: snap.Stats.Notes,
		Compactions: snap.Stats.Compactions, LastError: snap.Stats.LastError,
	}
	s.fillWatcherRuns(&state)
	return state
}

func (s *AdminService) fillWatcherRuns(state *AdminWatcher) {
	state.Runs = []AdminWatcherRun{}
	if s.watcherRuns == nil {
		return
	}
	items, err := s.watcherRuns.List()
	if err != nil {
		state.RunsError = err.Error()
		return
	}
	for _, item := range items {
		state.Runs = append(state.Runs, adminWatcherRun(item))
	}
}

func (s *AdminService) watcherNotesIndex() []AdminWatcherNote {
	notes := []AdminWatcherNote{}
	if s.memory == nil {
		return notes
	}
	index, ok := s.memory.(interface {
		NoteIndex(host, scope string, limit int) ([]memory.Note, error)
	})
	if !ok {
		return notes
	}
	loaded, err := index.NoteIndex(s.targetHost, "", s.config.MemoryNotes)
	if err != nil {
		return notes
	}
	for _, note := range loaded {
		if note.Name == "" {
			continue
		}
		notes = append(notes, AdminWatcherNote{
			Name: note.Name, Scope: note.Scope, Host: note.Host,
			Description: note.Description, Updated: note.Ts,
		})
	}
	return notes
}

func (s *AdminService) metricsState() AdminMetrics {
	_, history := s.store.Snapshot()
	state := AdminMetrics{
		History:      history,
		HistoryLimit: s.store.HistoryLimit(),
	}
	if len(history) > 0 {
		last := history[len(history)-1]
		state.Last = &last
	}
	return state
}

func (s *AdminService) journalState() AdminJournal {
	events, err := journal.Read(s.journalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AdminJournal{Events: []AdminJournalEvent{}}
		}
		return AdminJournal{Events: []AdminJournalEvent{}, Error: err.Error()}
	}
	total := len(events)
	if len(events) > adminJournalLimit {
		events = events[len(events)-adminJournalLimit:]
	}
	out := make([]AdminJournalEvent, 0, len(events))
	for _, ev := range events {
		var exitCode *int
		if ev.ExitCode != nil {
			code := *ev.ExitCode
			exitCode = &code
		}
		out = append(out, AdminJournalEvent{
			Ts: ev.Ts, Task: ev.Task, Actor: string(ev.Actor), Type: string(ev.Type),
			Content: ev.Content, Text: ev.Text, Preflight: ev.Preflight,
			ExitCode: exitCode, Output: ev.Output, OutputFile: ev.OutputFile,
		})
	}
	return AdminJournal{Total: total, Events: out}
}

func buildAdminTasks(views []domain.TaskView) AdminTasks {
	tasks := AdminTasks{Items: []AdminTaskItem{}}
	for _, view := range views {
		tasks.Counts.Total++
		switch view.State {
		case string(domain.StateInvestigating):
			tasks.Counts.Investigating++
		case string(domain.StateAwaitingApproval):
			tasks.Counts.AwaitingApproval++
		case string(domain.StateAwaitingReply):
			tasks.Counts.AwaitingReply++
		case string(domain.StateExecuting):
			tasks.Counts.Executing++
		case string(domain.StateVerifying):
			tasks.Counts.Verifying++
		case string(domain.StateDone):
			tasks.Counts.Done++
		case string(domain.StateFailed):
			tasks.Counts.Failed++
		}
		if view.Usage != nil {
			usage := view.Usage
			tasks.Usage.InputTokens += usage.InputTokens
			tasks.Usage.OutputTokens += usage.OutputTokens
			tasks.Usage.ReasoningTokens += usage.ReasoningTokens
			tasks.Usage.CacheReadTokens += usage.CacheReadTokens
			tasks.Usage.CacheWriteTokens += usage.CacheWriteTokens
			tasks.Usage.Cost += usage.Cost
			tasks.Usage.Turns += usage.Turns
			tasks.Usage.ToolCalls += usage.ToolCalls
			tasks.Usage.TasksWithUsage++
			if tasks.Usage.Currency == "" {
				tasks.Usage.Currency = usage.Currency
			}
		}
		item := AdminTaskItem{
			ID: view.ID, State: view.State, Text: view.Text, Message: view.Message,
			Failed: view.Failed, UpdatedAt: view.UpdatedAt,
		}
		if view.Plan != nil {
			item.Risk = string(view.Plan.Risk)
		}
		if view.Usage != nil {
			copied := *view.Usage
			item.Usage = &copied
		}
		tasks.Items = append(tasks.Items, item)
	}
	sort.SliceStable(tasks.Items, func(i, j int) bool {
		if !tasks.Items[i].UpdatedAt.Equal(tasks.Items[j].UpdatedAt) {
			return tasks.Items[i].UpdatedAt.After(tasks.Items[j].UpdatedAt)
		}
		return tasks.Items[i].ID > tasks.Items[j].ID
	})
	if len(tasks.Items) > adminTasksLimit {
		tasks.Items = tasks.Items[:adminTasksLimit]
	}
	return tasks
}

func buildAdminMemory(notes []memory.Note) []AdminMemoryNote {
	out := make([]AdminMemoryNote, 0, len(notes))
	for _, note := range notes {
		out = append(out, AdminMemoryNote{
			Ts: note.Ts, Updated: note.Ts, Source: note.Source, Scope: note.Scope,
			Host: note.Host, Task: note.Task, Name: note.Name,
			Description: note.Description, Text: note.Text, Key: note.Key,
		})
	}
	return out
}

func adminObservation(m watcher.TargetMetrics) AdminObservation {
	out := AdminObservation{
		CollectedAt: m.CollectedAt,
		Load1:       m.Load1, Load5: m.Load5, Load15: m.Load15,
		UptimeSeconds:    m.UptimeSeconds,
		MemoryTotalBytes: m.MemoryTotalBytes, MemoryAvailableBytes: m.MemoryAvailableBytes,
		MemoryUsedPercent: m.MemoryUsedPercent,
		Disks:             make([]AdminDiskMetric, 0, len(m.Disks)),
		FailedUnits:       append([]string{}, m.FailedUnits...),
		ListeningPorts:    append([]int{}, m.ListeningPorts...),
		Backups:           make([]AdminBackupMetric, 0, len(m.Backups)),
		OOMEvents:         m.OOMEvents,
	}
	for _, disk := range m.Disks {
		out.Disks = append(out.Disks, AdminDiskMetric{
			Filesystem: disk.Filesystem, Mount: disk.Mount,
			UsedPercent: disk.UsedPercent, UsedKB: disk.UsedKB, TotalKB: disk.TotalKB,
		})
	}
	if m.HTTPS != nil {
		https := &AdminHTTPSMetric{
			Port: m.HTTPS.Port, Listening: m.HTTPS.Listening, Reachable: m.HTTPS.Reachable,
		}
		if m.HTTPS.CertExpiresAt != nil {
			expiry := *m.HTTPS.CertExpiresAt
			https.CertExpiresAt = &expiry
		}
		if m.HTTPS.CertDaysLeft != nil {
			days := *m.HTTPS.CertDaysLeft
			https.CertDaysLeft = &days
		}
		out.HTTPS = https
	}
	for _, backup := range m.Backups {
		item := AdminBackupMetric{Dir: backup.Dir, Checked: backup.Checked}
		if backup.LatestAt != nil {
			latest := *backup.LatestAt
			item.LatestAt = &latest
		}
		if backup.AgeSeconds != nil {
			age := *backup.AgeSeconds
			item.AgeSeconds = &age
		}
		out.Backups = append(out.Backups, item)
	}
	return out
}

func adminWatcherRun(summary watcher.RunSummary) AdminWatcherRun {
	out := AdminWatcherRun{
		ID: summary.ID, Kind: summary.Kind, Trigger: summary.Trigger,
		StartedAt: summary.StartedAt, FinishedAt: summary.FinishedAt,
		Status: summary.Status, StopReason: summary.StopReason, Error: summary.Error,
		VerdictSummary: summary.VerdictSummary, VerdictTask: summary.VerdictTask,
		TaskID: summary.TaskID, ConversationID: summary.ConversationID,
		SessionID: summary.SessionID, Turns: summary.Turns, ToolCalls: summary.ToolCalls,
		CostUSD: summary.CostUSD, Currency: summary.Currency,
		InputTokens: summary.InputTokens, OutputTokens: summary.OutputTokens,
		NotesWritten: summary.NotesWritten,
	}
	if summary.VerdictOK != nil {
		ok := *summary.VerdictOK
		out.VerdictOK = &ok
	}
	return out
}
