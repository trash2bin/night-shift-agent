//go:build wrvstand

// harness_test.go: сборка реальных planner/executor/toolbox/orchestrator поверх SSH-таргета стенда.
package wrvstand_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

type noopSandbox struct{}

func (noopSandbox) Run(context.Context, sandbox.Request) (sandbox.Result, error) {
	return sandbox.Result{}, errors.New("sandbox is not used in wrv-boundaries stand")
}

type memSessionStore struct{}

func (memSessionStore) CommitTurn(context.Context, core.SessionState, []core.Message) error {
	return nil
}

func (memSessionStore) LoadState(context.Context, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}

func (memSessionStore) LoadHistory(context.Context, string) ([]core.Message, error) {
	return nil, nil
}

func (memSessionStore) LoadContext(context.Context, string) ([]core.Message, error) {
	return nil, nil
}

type staticCoordinator struct {
	task domain.Task
}

func (c *staticCoordinator) Snapshot(context.Context) (domain.Task, error) {
	return c.task, nil
}

type memCoordinator struct {
	mu   sync.Mutex
	task domain.Task
}

func (c *memCoordinator) Snapshot(context.Context) (domain.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.task, nil
}

func (c *memCoordinator) Mutate(_ context.Context, _ domain.Event, fn func(*domain.Task) error) (domain.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.task
	if err := fn(&next); err != nil {
		return domain.Task{}, err
	}
	c.task = next
	return next, nil
}

func (c *memCoordinator) Fail(_ context.Context, reason domain.FailureReason) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.task.State = domain.StateFailed
	c.task.Failed = reason
	return nil
}

func (c *memCoordinator) ExecutionContext(ctx context.Context) (context.Context, func()) {
	return context.WithCancel(ctx)
}

// readProbeSandbox вызывает мост target_read для списка команд и собирает ошибки.
type readProbeSandbox struct {
	commands []string
	mu       sync.Mutex
	errs     []error
}

func (s *readProbeSandbox) Run(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
	var failures []error
	for _, command := range s.commands {
		_, err := req.TargetRead(ctx, command)
		s.mu.Lock()
		s.errs = append(s.errs, err)
		s.mu.Unlock()
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return sandbox.Result{}, errors.Join(failures...)
	}
	return sandbox.Result{}, nil
}

func (s *readProbeSandbox) Errors() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.errs...)
}

func openJournalOutputs(dir string) (*journal.Writer, *journal.Outputs, string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, "", err
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		return nil, nil, "", err
	}
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		_ = writer.Close()
		return nil, nil, "", err
	}
	return writer, outputs, journalPath, nil
}

func newStandExecutor(e *standEnv, writer *journal.Writer, outputs *journal.Outputs) (*executor.Executor, error) {
	cfg := config.DefaultConfig()
	return executor.New(executor.Options{
		Host: e.host, Reader: e.ssh, Executor: e.ssh, Journal: writer, Outputs: outputs,
		Lock:           executor.NewChangeLock(),
		CommandTimeout: cfg.CommandTimeoutMax.Duration(),
		Logger:         e.logger,
	})
}

type plannerHarness struct {
	planner     *planner.Planner
	writer      *journal.Writer
	outputs     *journal.Outputs
	reloader    *gate.Reloader
	journalPath string
}

func newPlannerHarness(e *standEnv, dir, policyPath string) (*plannerHarness, error) {
	writer, outputs, journalPath, err := openJournalOutputs(dir)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = writer.Close()
		}
	}()
	reloader, _, err := gate.NewReloader(policyPath, "")
	if err != nil {
		return nil, err
	}
	cfg := config.DefaultConfig()
	pl, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: cfg.PlanMaxActions, AddBatchMax: cfg.PlanAddBatchMax,
			AddCallsMax: cfg.PlanAddCallsMax, ActionRepeat: cfg.PlanActionRepeatMax,
		},
		Classifier: reloader, Reader: e.ssh, Journal: writer, Outputs: outputs,
		BackupsRoot:    filepath.Join(dir, "backups"),
		BackupMaxBytes: config.DefaultConfig().FileBackupMaxBytes,
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return &plannerHarness{
		planner: pl, writer: writer, outputs: outputs, reloader: reloader, journalPath: journalPath,
	}, nil
}

func (h *plannerHarness) close() {
	_ = h.writer.Close()
}

type opsStandHarness struct {
	toolbox     *ops.Toolbox
	planner     *plannerHarness
	coordinator *memCoordinator
	journalPath string
}

func newOpsStandHarness(
	e *standEnv,
	dir, policyPath string,
	coordinator *memCoordinator,
	runner sandbox.Runner,
) (*opsStandHarness, error) {
	ph, err := newPlannerHarness(e, filepath.Join(dir, "planner"), policyPath)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			ph.close()
		}
	}()
	exec, err := newStandExecutor(e, ph.writer, ph.outputs)
	if err != nil {
		return nil, err
	}
	cfg := config.DefaultConfig()
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), cfg.MemoryNoteMaxBytes, e.logger)
	if err != nil {
		return nil, err
	}
	if coordinator == nil {
		coordinator = &memCoordinator{task: domain.Task{ID: "1", State: domain.StateInvestigating}}
	}
	if runner == nil {
		runner = noopSandbox{}
	}
	toolbox, err := ops.NewToolbox(ops.Options{
		TaskID: "1", Host: e.host, Planner: ph.planner, Executor: exec,
		Coordinator: coordinator, Classifier: ph.reloader, Reader: e.ssh,
		Journal: ph.writer, Outputs: ph.outputs, Memory: mem, Sandbox: runner,
		Limits: ops.Limits{
			PlansPerTask: cfg.PlansPerTask, PlanMaxActions: cfg.PlanMaxActions,
			PlanAddBatchMax: cfg.PlanAddBatchMax, PlanAddCallsMax: cfg.PlanAddCallsMax,
			PlanActionRepeatMax: cfg.PlanActionRepeatMax, ScriptMaxLines: cfg.ScriptMaxLines,
			ReadOutputCap: cfg.ReadOutputCap, ScriptOutputCap: cfg.ScriptOutputCap,
			CommandTimeout: cfg.CommandTimeout.Duration(), CommandTimeoutMax: cfg.CommandTimeoutMax.Duration(),
		},
		Logger: e.logger,
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return &opsStandHarness{
		toolbox: toolbox, planner: ph, coordinator: coordinator, journalPath: ph.journalPath,
	}, nil
}

func (h *opsStandHarness) close() {
	h.planner.close()
}

type verifyStandHarness struct {
	toolbox     *verify.Toolbox
	writer      *journal.Writer
	coordinator *staticCoordinator
	journalPath string
}

func newVerifyStandHarness(
	e *standEnv,
	dir, policyPath string,
	coordinator *staticCoordinator,
	runner sandbox.Runner,
) (*verifyStandHarness, error) {
	writer, outputs, journalPath, err := openJournalOutputs(dir)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = writer.Close()
		}
	}()
	cfg := config.DefaultConfig()
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), cfg.MemoryNoteMaxBytes, e.logger)
	if err != nil {
		return nil, err
	}
	reloader, _, err := gate.NewReloader(policyPath, "")
	if err != nil {
		return nil, err
	}
	if coordinator == nil {
		coordinator = &staticCoordinator{task: domain.Task{ID: "1", State: domain.StateVerifying}}
	}
	if runner == nil {
		runner = noopSandbox{}
	}
	toolbox, err := verify.NewToolbox(verify.Options{
		TaskID: "1", Host: e.host, Coordinator: coordinator, OpsConversationID: "conv-ops",
		Classifier: reloader, Reader: e.ssh, Journal: writer, Outputs: outputs,
		SessionStore: memSessionStore{}, Sandbox: runner, Memory: mem,
		Limits: verify.Limits{
			ScriptMaxLines: cfg.ScriptMaxLines, ReadOutputCap: cfg.ReadOutputCap,
			ScriptOutputCap:   cfg.ScriptOutputCap,
			CommandTimeout:    cfg.CommandTimeout.Duration(),
			CommandTimeoutMax: cfg.CommandTimeoutMax.Duration(),
		},
		Logger: e.logger,
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return &verifyStandHarness{
		toolbox: toolbox, writer: writer, coordinator: coordinator, journalPath: journalPath,
	}, nil
}

func (h *verifyStandHarness) close() {
	_ = h.writer.Close()
}

type orchestrationHarness struct {
	svc         *orchestrator.Service
	store       *store.TaskStore
	journalPath string
	llm         *corellm.ScriptedClient
	core        *agent.Service
	sessions    *store.FileStore
	writer      *journal.Writer
}

func newOrchestrationHarness(
	e *standEnv,
	dir string,
	responses ...corellm.Response,
) (*orchestrationHarness, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	cfg.StateDir = dir
	// Исход unachievable/refused должен победить лимит verify_rounds=1.
	cfg.VerifyRounds = 1
	tasks, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		return nil, err
	}
	writer, outputs, journalPath, err := openJournalOutputs(dir)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = writer.Close()
		}
	}()
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), cfg.MemoryNoteMaxBytes, e.logger)
	if err != nil {
		return nil, err
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		return nil, err
	}
	pl, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: cfg.PlanMaxActions, AddBatchMax: cfg.PlanAddBatchMax,
			AddCallsMax: cfg.PlanAddCallsMax, ActionRepeat: cfg.PlanActionRepeatMax,
		},
		Classifier: reloader, Reader: e.ssh, Journal: writer, Outputs: outputs,
		BackupsRoot:    filepath.Join(dir, "backups"),
		BackupMaxBytes: config.DefaultConfig().FileBackupMaxBytes,
	})
	if err != nil {
		return nil, err
	}
	exec, err := newStandExecutor(e, writer, outputs)
	if err != nil {
		return nil, err
	}
	budget, err := orchestrator.SessionBudget(&cfg)
	if err != nil {
		return nil, err
	}
	fs, err := store.OpenFileStore(filepath.Join(dir, "engine"), budget)
	if err != nil {
		return nil, err
	}
	scriptedLLM := &corellm.ScriptedClient{Responses: responses}
	providers := ops.NewProviders()
	coreService, err := orchestrator.NewCoreService(orchestrator.CoreOptions{
		Config: &cfg, LLM: scriptedLLM, Tools: providers.Factory,
		Store: fs.Store, Logger: e.logger,
	})
	if err != nil {
		return nil, err
	}
	runtime, err := orchestrator.NewRuntime(orchestrator.RuntimeOptions{
		Config: &cfg, Host: e.host, Agent: coreService, Providers: providers,
		SessionStore: fs, Classifier: reloader, Reader: e.ssh, Planner: pl,
		Executor: exec, Journal: writer, Outputs: outputs, Memory: mem,
		Sandbox: noopSandbox{}, Logger: e.logger,
	})
	if err != nil {
		return nil, err
	}
	svc, err := orchestrator.NewService(orchestrator.Options{
		Store: tasks, Journal: writer, Agent: runtime, Starter: runtime,
		Resumer: runtime, Observer: runtime, Memory: mem, TargetHost: e.host,
		Limits: orchestrator.Limits{
			PlansPerTask: cfg.PlansPerTask, Replies: cfg.Replies,
			VerifyRounds: cfg.VerifyRounds, TaskTimeout: time.Hour,
		},
		Logger: e.logger,
		ReleaseLock: func(_ context.Context, taskID domain.TaskID) error {
			return exec.ReleaseLock(taskID)
		},
		PrepareRecovery: runtime.PrepareRecovery,
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return &orchestrationHarness{
		svc: svc, store: tasks, journalPath: journalPath, llm: scriptedLLM,
		core: coreService, sessions: fs, writer: writer,
	}, nil
}

func (h *orchestrationHarness) close() {
	_ = h.writer.Close()
}

func scriptedText(text string) corellm.Response {
	return corellm.Response{Message: core.Message{
		Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: text}},
	}}
}

func scriptedCalls(calls ...core.ToolCall) corellm.Response {
	parts := make([]core.Part, 0, len(calls))
	for i := range calls {
		call := calls[i]
		parts = append(parts, core.Part{Kind: "tool_call", ToolCall: &call})
	}
	return corellm.Response{Message: core.Message{Role: core.RoleAssistant, Parts: parts}}
}

func waitTaskState(
	tasks *store.TaskStore,
	id domain.TaskID,
	want domain.State,
	timeout time.Duration,
) (domain.Task, error) {
	deadline := time.Now().Add(timeout)
	var last domain.Task
	var lastErr error
	for {
		task, err := tasks.Get(id)
		if err == nil {
			last = task
			lastErr = nil
			if task.State == want {
				return task, nil
			}
			if task.State.IsTerminal() && want != task.State {
				return task, fmt.Errorf("task reached %s while waiting for %s", task.State, want)
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("timeout waiting for %s: last state=%s failed=%s err=%v",
				want, last.State, last.Failed, lastErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitCoreWaiting(
	service *agent.Service,
	sessions *store.FileStore,
	task domain.Task,
	timeout time.Duration,
) error {
	if task.OpsSessionID == "" {
		return errors.New("task has no ops session")
	}
	deadline := time.Now().Add(timeout)
	var live core.SessionState
	var liveErr error
	var stored core.SessionState
	var storedErr error
	for {
		live, liveErr = service.State(context.Background(), task.OpsSessionID, shared.UserID)
		stored, storedErr = sessions.LoadState(context.Background(), task.OpsSessionID)
		if liveErr == nil && storedErr == nil &&
			live.Status == core.StatusWaiting && stored.Status == core.StatusWaiting {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %s did not reach waiting: live=%q/%v stored=%q/%v",
				task.OpsSessionID, live.Status, liveErr, stored.Status, storedErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitJournal(
	path string,
	pred func([]journal.Event) error,
	timeout time.Duration,
) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		events, err := journal.Read(path)
		if err == nil {
			if err := pred(events); err == nil {
				return nil
			} else {
				lastErr = err
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("journal condition not met: %v", lastErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readEvents(path string) ([]journal.Event, error) {
	events, err := journal.Read(path)
	if err != nil {
		return nil, err
	}
	return events, nil
}

func taskJournalHas(events []journal.Event, taskID domain.TaskID, pred func(journal.Event) bool) bool {
	for _, event := range events {
		if event.Task == string(taskID) && pred(event) {
			return true
		}
	}
	return false
}

func callArgs(args any) json.RawMessage {
	return mustJSON(args)
}
