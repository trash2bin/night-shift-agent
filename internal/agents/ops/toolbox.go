// toolbox.go: зависимости, общие пределы и сборка набора ops-тулов для одной задачи.
package ops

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
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// ProviderToolTimeoutMillis объявленный таймаут провайдерных тулов; больше нуля.
const ProviderToolTimeoutMillis = shared.ProviderToolTimeoutMillis

// гейт команд, доступный тулам только для классификации.
type Classifier interface {
	Classify(command string) gate.Result
}

// прикладные лимиты, нужные тулам (значения из конфига).
type Limits struct {
	PlansPerTask        int
	PlanMaxActions      int
	PlanAddBatchMax     int
	PlanAddCallsMax     int
	PlanActionRepeatMax int
	ScriptMaxLines      int
	ReadOutputCap       int
	ScriptOutputCap     int
	CommandTimeout      time.Duration
	CommandTimeoutMax   time.Duration
	DBQueryMaxRows      int
}

// зависимости набора тулов одной задачи.
type Options struct {
	TaskID      domain.TaskID
	Host        string
	Planner     *planner.Planner
	Executor    *executor.Executor
	Coordinator TaskCoordinator
	Classifier  Classifier
	Reader      target.Reader
	Journal     *journal.Writer
	Outputs     *journal.Outputs
	Memory      memory.Memory
	Sandbox     sandbox.Runner
	DBReader    db.Reader
	DBConfig    db.Config
	Limits      Limits
	Logger      *slog.Logger
	Observer    EventSink
}

// набор тулов и общие зависимости одной ops-сессии задачи.
type Toolbox struct {
	taskID      domain.TaskID
	host        string
	planner     *planner.Planner
	executor    *executor.Executor
	coordinator TaskCoordinator
	classifier  Classifier
	reader      target.Reader
	recorder    *journal.Recorder
	outputs     *journal.Outputs
	journal     *journal.Writer
	memory      memory.Memory
	sandbox     sandbox.Runner
	dbReader    db.Reader
	dbConfig    db.Config
	limits      Limits
	logger      *slog.Logger
	logSink     *LogSink
	observer    EventSink
	mu          sync.Mutex
	executed    map[string]int
}

// NewToolbox проверяет зависимости и собирает набор тулов.
func NewToolbox(opts Options) (*Toolbox, error) {
	switch {
	case opts.TaskID == "":
		return nil, errors.New("ops toolbox: task id is required")
	case strings.TrimSpace(opts.Host) == "":
		return nil, errors.New("ops toolbox: target host is required")
	case opts.Planner == nil:
		return nil, errors.New("ops toolbox: planner is required")
	case opts.Executor == nil:
		return nil, errors.New("ops toolbox: executor is required")
	case opts.Coordinator == nil:
		return nil, errors.New("ops toolbox: task coordinator is required")
	case opts.Classifier == nil:
		return nil, errors.New("ops toolbox: classifier is required")
	case opts.Reader == nil:
		return nil, errors.New("ops toolbox: target reader is required")
	case opts.Journal == nil || opts.Outputs == nil:
		return nil, errors.New("ops toolbox: journal writer and outputs are required")
	case opts.Memory == nil:
		return nil, errors.New("ops toolbox: memory is required")
	case opts.Sandbox == nil:
		return nil, errors.New("ops toolbox: sandbox runner is required")
	}
	if err := validateLimits(opts.Limits); err != nil {
		return nil, err
	}
	recorder, err := journal.NewRecorder(opts.Journal, opts.Outputs)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Toolbox{
		taskID:      opts.TaskID,
		host:        opts.Host,
		planner:     opts.Planner,
		executor:    opts.Executor,
		coordinator: opts.Coordinator,
		classifier:  opts.Classifier,
		reader:      opts.Reader,
		recorder:    recorder,
		outputs:     opts.Outputs,
		journal:     opts.Journal,
		memory:      opts.Memory,
		sandbox:     opts.Sandbox,
		dbReader:    opts.DBReader,
		dbConfig:    opts.DBConfig,
		limits:      opts.Limits,
		logger:      logger,
		logSink:     NewLogSink(logger),
		observer:    opts.Observer,
		executed:    make(map[string]int),
	}, nil
}

func validateLimits(lim Limits) error {
	for _, item := range []struct {
		name  string
		value int
	}{
		{"plans_per_task", lim.PlansPerTask},
		{"plan_max_actions", lim.PlanMaxActions},
		{"plan_add_batch_max", lim.PlanAddBatchMax},
		{"plan_add_calls_max", lim.PlanAddCallsMax},
		{"plan_action_repeat_max", lim.PlanActionRepeatMax},
		{"script_max_lines", lim.ScriptMaxLines},
	} {
		if item.value == 0 || item.value < -1 {
			return fmt.Errorf("ops toolbox: %s must be -1 or positive", item.name)
		}
	}
	if lim.ReadOutputCap <= 0 || lim.ScriptOutputCap <= 0 {
		return errors.New("ops toolbox: output caps must be positive")
	}
	if lim.CommandTimeout <= 0 || lim.CommandTimeoutMax <= 0 {
		return errors.New("ops toolbox: command timeouts must be positive")
	}
	if lim.CommandTimeout > lim.CommandTimeoutMax {
		return errors.New("ops toolbox: command timeout exceeds maximum")
	}
	return nil
}

func (t *Toolbox) requireActive(ctx context.Context) (domain.Task, error) {
	task, err := t.coordinator.Snapshot(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	if task.State.IsTerminal() {
		return domain.Task{}, fmt.Errorf("task_terminal: task is %s and accepts no more actions", task.State)
	}
	return task, nil
}

func (t *Toolbox) mutateActive(ctx context.Context, event domain.Event, fn func(*domain.Task) error) (domain.Task, error) {
	return t.coordinator.Mutate(ctx, event, func(task *domain.Task) error {
		if task.State.IsTerminal() {
			return fmt.Errorf("task_terminal: task is %s and accepts no more actions", task.State)
		}
		return fn(task)
	})
}

func (t *Toolbox) noteCode(text string) {
	if t.memory == nil || strings.TrimSpace(text) == "" {
		return
	}
	note := memory.Note{
		Source: memory.SourceCode,
		Scope:  memory.ScopeServer,
		Host:   t.host,
		Task:   t.taskID,
		Text:   text,
	}
	if err := t.memory.Add(note); err != nil {
		t.logger.Warn("write code memory note failed", "task", string(t.taskID), "error", err)
	}
}

func (t *Toolbox) observe(ev Event) {
	if ev.TS.IsZero() {
		ev.TS = time.Now().UTC()
	}
	ev.Task = t.taskID
	t.logSink.Emit(ev)
	if t.observer != nil {
		t.observer.Emit(ev)
	}
}

func (t *Toolbox) startTool(name, args string) func(error) {
	start := time.Now()
	t.observe(Event{Kind: "tool", Tool: name, Phase: "started", ArgsSummary: args})
	return func(err error) {
		status := "ok"
		errText := ""
		if err != nil {
			if _, parked := tools.ParkOf(err); parked {
				status = "parked"
			} else {
				status = "error"
				errText = err.Error()
			}
		}
		t.observe(Event{
			Kind:        "tool",
			Tool:        name,
			Phase:       "finished",
			ArgsSummary: args,
			Status:      status,
			Error:       errText,
			DurationMS:  time.Since(start).Milliseconds(),
		})
	}
}

func (t *Toolbox) resolveTimeout(timeoutMS *int) (time.Duration, error) {
	return shared.ResolveTimeout(timeoutMS, t.limits.CommandTimeout, t.limits.CommandTimeoutMax)
}

func (t *Toolbox) readGuard(timeout time.Duration) shared.ReadGuard {
	return shared.ReadGuard{
		TaskID: t.taskID, Actor: journal.ActorOps,
		Classifier: shared.AsReadClassifier(t.classifier),
		Reader:     t.reader, Recorder: t.recorder, Timeout: timeout, OutputCap: t.limits.ReadOutputCap,
	}
}

func (t *Toolbox) readCommand(ctx context.Context, command string, timeout time.Duration) (target.Result, error) {
	return shared.ReadCommand(ctx, shared.ReadOptions{
		TaskID: t.taskID, Actor: journal.ActorOps, Command: command, Timeout: timeout,
		OutputCap: t.limits.ReadOutputCap, Reader: t.reader, Recorder: t.recorder, Logger: t.logger,
	})
}
