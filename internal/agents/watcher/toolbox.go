// toolbox.go: read-only bash и control-тул вердикта watcher-сессии.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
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

// Limits пределы read-only bash watcher-сессии из конфига.
type Limits struct {
	ReadOutputCap     int
	CommandTimeout    time.Duration
	CommandTimeoutMax time.Duration
}

// ToolboxOptions зависимости набора тулов одной watcher-сессии.
type ToolboxOptions struct {
	Classifier Classifier
	Reader     target.Reader
	Recorder   *journal.Recorder
	Creator    TaskCreator
	Limits     Limits
	Logger     *slog.Logger
}

// Toolbox набор тулов watcher: read-only bash и submit_verdict.
type Toolbox struct {
	classifier Classifier
	reader     target.Reader
	recorder   *journal.Recorder
	creator    TaskCreator
	limits     Limits
	logger     *slog.Logger

	mu        sync.Mutex
	verdict   *VerdictInput
	createdID domain.TaskID
	createErr error
}

// NewToolbox проверяет зависимости и собирает набор тулов watcher-сессии.
func NewToolbox(opts ToolboxOptions) (*Toolbox, error) {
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
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Toolbox{
		classifier: opts.Classifier,
		reader:     opts.Reader,
		recorder:   opts.Recorder,
		creator:    opts.Creator,
		limits:     opts.Limits,
		logger:     logger,
	}, nil
}

// Register добавляет read-only bash и control-тул submit_verdict.
func (t *Toolbox) Register(r *tools.Registry) error {
	if err := tools.Register(r, tools.Typed[BashInput, BashOutput]{
		Name:          "bash",
		Description:   prompts.WatcherBashDescription(),
		TimeoutMillis: shared.ProviderToolTimeoutMillis,
		Handler:       t.bash,
	}); err != nil {
		return err
	}
	return tools.Register(r, tools.Typed[VerdictInput, VerdictOutput]{
		Name:          "submit_verdict",
		Description:   prompts.WatcherVerdictDescription(),
		TimeoutMillis: shared.ProviderToolTimeoutMillis,
		Handler:       t.submitVerdict,
	})
}

// Provider собирает провайдер тулов watcher-сессии.
func (t *Toolbox) Provider() (tools.ToolProvider, error) {
	registry := tools.NewRegistry()
	if err := t.Register(registry); err != nil {
		return nil, err
	}
	return tools.NewProvider(registry), nil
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
		TaskID: ProbeTaskID, Actor: journal.ActorWatcher,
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
		TaskID: ProbeTaskID, Actor: journal.ActorWatcher,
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
