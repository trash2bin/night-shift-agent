// runtime.go: рантайм сессий ops/verify поверх службы задач: старт, подписки, восстановление.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	agentstore "github.com/trash2bin/agentygo/store"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Зависимости рантайма сессий; собираются точкой входа serve.
type RuntimeOptions struct {
	Config       *config.Config
	Host         string
	Agent        agent.Agent
	Providers    *ops.Providers
	SessionStore agentstore.SessionStore
	Classifier   planner.Classifier
	Reader       target.Reader
	Planner      *planner.Planner
	Executor     *executor.Executor
	DBReader     db.Reader
	DBConfig     db.Config
	Journal      *journal.Writer
	Outputs      *journal.Outputs
	Memory       memory.Memory
	Sandbox      sandbox.Runner
	Logger       *slog.Logger
}

type sessionKind int

const (
	sessionOps sessionKind = iota
	sessionVerify
)

type trackedSession struct {
	taskID         domain.TaskID
	kind           sessionKind
	ops            *ops.Toolbox
	verify         *verify.Toolbox
	sessionID      string
	conversationID string
}

// Runtime владеет запуском сессий ядра и их событиями для одной службы задач.
type Runtime struct {
	cfg          *config.Config
	host         string
	agent        agent.Agent
	providers    *ops.Providers
	sessionStore agentstore.SessionStore
	classifier   planner.Classifier
	reader       target.Reader
	planner      *planner.Planner
	executor     *executor.Executor
	dbReader     db.Reader
	dbConfig     db.Config
	journal      *journal.Writer
	outputs      *journal.Outputs
	memory       memory.Memory
	sandbox      sandbox.Runner
	logger       *slog.Logger
	budget       core.Budget
	opsLimits    ops.Limits
	verifyLimits verify.Limits

	mu       sync.Mutex
	service  *Service
	sessions map[string]*trackedSession
}

var (
	_ Starter       = (*Runtime)(nil)
	_ Resumer       = (*Runtime)(nil)
	_ SessionAgent  = (*Runtime)(nil)
	_ ops.EventSink = (*Runtime)(nil)
)

// NewRuntime проверяет зависимости и создаёт рантайм сессий.
func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	switch {
	case opts.Config == nil:
		return nil, errors.New("runtime: config is required")
	case strings.TrimSpace(opts.Host) == "":
		return nil, errors.New("runtime: target host is required")
	case opts.Agent == nil:
		return nil, errors.New("runtime: core agent is required")
	case opts.Providers == nil:
		return nil, errors.New("runtime: tool providers registry is required")
	case opts.SessionStore == nil:
		return nil, errors.New("runtime: session store is required")
	case opts.Classifier == nil:
		return nil, errors.New("runtime: classifier is required")
	case opts.Reader == nil:
		return nil, errors.New("runtime: target reader is required")
	case opts.Planner == nil:
		return nil, errors.New("runtime: planner is required")
	case opts.Executor == nil:
		return nil, errors.New("runtime: executor is required")
	case opts.Journal == nil || opts.Outputs == nil:
		return nil, errors.New("runtime: journal writer and outputs are required")
	case opts.Memory == nil:
		return nil, errors.New("runtime: memory is required")
	case opts.Sandbox == nil:
		return nil, errors.New("runtime: sandbox runner is required")
	}
	budget, err := SessionBudget(opts.Config)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	cfg := opts.Config
	rt := &Runtime{
		cfg: cfg, host: opts.Host, agent: opts.Agent, providers: opts.Providers,
		sessionStore: opts.SessionStore, classifier: opts.Classifier, reader: opts.Reader,
		planner: opts.Planner, executor: opts.Executor,
		dbReader: opts.DBReader, dbConfig: opts.DBConfig, journal: opts.Journal,
		outputs: opts.Outputs, memory: opts.Memory, sandbox: opts.Sandbox,
		logger: logger, budget: budget,
		opsLimits: ops.Limits{
			PlansPerTask:        cfg.PlansPerTask,
			PlanMaxActions:      cfg.PlanMaxActions,
			PlanAddBatchMax:     cfg.PlanAddBatchMax,
			PlanAddCallsMax:     cfg.PlanAddCallsMax,
			PlanActionRepeatMax: cfg.PlanActionRepeatMax,
			ScriptMaxLines:      cfg.ScriptMaxLines,
			ReadOutputCap:       cfg.ReadOutputCap,
			ScriptOutputCap:     cfg.ScriptOutputCap,
			CommandTimeout:      cfg.CommandTimeout.Duration(),
			CommandTimeoutMax:   cfg.CommandTimeoutMax.Duration(),
			DBQueryMaxRows:      cfg.DBQueryMaxRows,
		},
		verifyLimits: verify.Limits{
			ScriptMaxLines:    cfg.ScriptMaxLines,
			ReadOutputCap:     cfg.ReadOutputCap,
			ScriptOutputCap:   cfg.ScriptOutputCap,
			CommandTimeout:    cfg.CommandTimeout.Duration(),
			CommandTimeoutMax: cfg.CommandTimeoutMax.Duration(),
			DBQueryMaxRows:    cfg.DBQueryMaxRows,
		},
		sessions: make(map[string]*trackedSession),
	}
	if err := ops.RegisterFront(rt.agent); err != nil {
		return nil, fmt.Errorf("runtime: register front: %w", err)
	}
	return rt, nil
}

func (r *Runtime) bind(service *Service) {
	r.mu.Lock()
	r.service = service
	r.mu.Unlock()
}

func (r *Runtime) getService() (*Service, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.service == nil {
		return nil, errors.New("runtime: task service is not bound")
	}
	return r.service, nil
}

func (r *Runtime) snapshot(taskID domain.TaskID) (domain.Task, error) {
	svc, err := r.getService()
	if err != nil {
		return domain.Task{}, err
	}
	actor, err := svc.actor(taskID)
	if err != nil {
		return domain.Task{}, err
	}
	return actor.Snapshot(context.Background())
}

func (r *Runtime) track(info *trackedSession) {
	r.mu.Lock()
	r.sessions[info.sessionID] = info
	r.mu.Unlock()
}

func (r *Runtime) lookupSession(sessionID string) *trackedSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[sessionID]
}

func (r *Runtime) untrack(info *trackedSession) {
	r.mu.Lock()
	if r.sessions[info.sessionID] == info {
		delete(r.sessions, info.sessionID)
	}
	r.mu.Unlock()
	r.providers.Unregister(core.SessionRef{
		SessionID: info.sessionID, UserID: shared.UserID, ConversationID: info.conversationID,
	})
}

// PrepareRecovery регистрирует провайдеры и подписки для сессий, переживших рестарт.
func (r *Runtime) PrepareRecovery(ctx context.Context, svc *Service) error {
	r.bind(svc)
	tasks, err := svc.store.List()
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.State.IsTerminal() {
			continue
		}
		switch task.State {
		case domain.StateVerifying:
			if task.VerifySessionID == "" {
				continue
			}
			toolbox, err := r.newVerifyToolbox(task)
			if err != nil {
				return fmt.Errorf("runtime: prepare verify for task %s: %w", task.ID, err)
			}
			provider, err := toolbox.Provider()
			if err != nil {
				return fmt.Errorf("runtime: prepare verify provider for task %s: %w", task.ID, err)
			}
			r.providers.Register(core.SessionRef{
				SessionID: task.VerifySessionID, UserID: shared.UserID,
				ConversationID: task.VerifyConversationID,
			}, provider)
			r.track(&trackedSession{
				taskID: task.ID, kind: sessionVerify, verify: toolbox,
				sessionID: task.VerifySessionID, conversationID: task.VerifyConversationID,
			})
		case domain.StateExecuting:
			// Исполнение после рестарта не возобновляется; восстановление переведёт задачу в failed.
		default:
			if task.OpsSessionID == "" {
				continue
			}
			toolbox, err := r.newOpsToolbox(task)
			if err != nil {
				return fmt.Errorf("runtime: prepare ops for task %s: %w", task.ID, err)
			}
			provider, err := toolbox.Provider()
			if err != nil {
				return fmt.Errorf("runtime: prepare ops provider for task %s: %w", task.ID, err)
			}
			r.providers.Register(core.SessionRef{
				SessionID: task.OpsSessionID, UserID: shared.UserID,
				ConversationID: task.OpsConversationID,
			}, provider)
			r.track(&trackedSession{
				taskID: task.ID, kind: sessionOps, ops: toolbox,
				sessionID: task.OpsSessionID, conversationID: task.OpsConversationID,
			})
		}
	}
	return nil
}

// StartTask запускает ops-сессию новой задачи.
func (r *Runtime) StartTask(ctx context.Context, task domain.Task) error {
	svc, err := r.getService()
	if err != nil {
		return err
	}
	toolbox, err := r.newOpsToolbox(task)
	if err != nil {
		return err
	}
	provider, err := toolbox.Provider()
	if err != nil {
		return fmt.Errorf("runtime: build ops tool provider: %w", err)
	}
	session, err := ops.StartSession(ctx, r.agent, ops.StartParams{
		TaskID:         task.ID,
		Repository:     svc,
		Providers:      r.providers,
		ConversationID: task.OpsConversationID,
		Text:           task.Text,
		SystemPrompt:   r.opsSystemPrompt(),
		Tools:          provider,
		DisableAskUser: r.cfg.DisableAskUser,
		Budget:         r.opsBudgetConfig(),
	})
	if err != nil {
		return err
	}
	info := &trackedSession{
		taskID: task.ID, kind: sessionOps, ops: toolbox,
		sessionID: session.ID, conversationID: session.ConversationID,
	}
	r.track(info)
	go r.consumeOps(session, info)
	return nil
}

// ResumeOps запускает новый ход ops-сессии в том же диалоге после отказа проверки.
func (r *Runtime) ResumeOps(ctx context.Context, task domain.Task, message string) error {
	svc, err := r.getService()
	if err != nil {
		return err
	}
	toolbox, err := r.newOpsToolbox(task)
	if err != nil {
		return err
	}
	provider, err := toolbox.Provider()
	if err != nil {
		return fmt.Errorf("runtime: build ops tool provider: %w", err)
	}
	session, err := ops.StartSession(ctx, r.agent, ops.StartParams{
		TaskID:         task.ID,
		Repository:     svc,
		Providers:      r.providers,
		ConversationID: task.OpsConversationID,
		Text:           message,
		SystemPrompt:   r.opsSystemPrompt(),
		Tools:          provider,
		DisableAskUser: r.cfg.DisableAskUser,
		Budget:         r.opsBudgetConfig(),
	})
	if err != nil {
		return err
	}
	info := &trackedSession{
		taskID: task.ID, kind: sessionOps, ops: toolbox,
		sessionID: session.ID, conversationID: session.ConversationID,
	}
	r.track(info)
	go r.consumeOps(session, info)
	return nil
}

// Attach переподключает сессию ядра и поднимает поток её событий для задачи.
func (r *Runtime) Attach(ctx context.Context, sessionID, userID string) (core.Session, error) {
	session, err := r.agent.Attach(ctx, sessionID, userID)
	if err != nil {
		return core.Session{}, err
	}
	info := r.lookupSession(sessionID)
	if info == nil {
		r.logger.Warn("attached session is not tracked by runtime",
			"session_id", sessionID, "user", userID)
		return session, nil
	}
	r.startWatcher(info, session)
	return session, nil
}

// Reply передаёт решение или ответ человека в запаркованную сессию ядра.
func (r *Runtime) Reply(ctx context.Context, sessionID, userID string, reply core.Reply) error {
	return r.agent.Reply(ctx, sessionID, userID, reply)
}

// State читает состояние сессии ядра.
func (r *Runtime) State(ctx context.Context, sessionID, userID string) (core.SessionState, error) {
	return r.agent.State(ctx, sessionID, userID)
}

// Stop останавливает сессию ядра.
func (r *Runtime) Stop(ctx context.Context, sessionID, userID string) error {
	return r.agent.Stop(ctx, sessionID, userID)
}

// Emit публикует событие шага приложения в поток задачи и slog.
func (r *Runtime) Emit(ev ops.Event) {
	if ev.Task == "" {
		return
	}
	svc, err := r.getService()
	if err != nil {
		return
	}
	kind := ev.Kind
	if kind == "" {
		kind = "tool"
	}
	svc.publish(ev.Task, domain.TaskEvent{
		TS: ev.TS, Task: ev.Task, Event: kind, Tool: ev.Tool, Phase: ev.Phase,
		Args: ev.ArgsSummary, Status: ev.Status, Error: ev.Error, Command: ev.Command,
		ExitCode: ev.ExitCode, PlanID: ev.PlanID, Index: ev.Index,
		ExecutionsUsed: ev.ExecutionsUsed, ExecutionsLimit: ev.ExecutionsLimit,
		DurationMS: ev.DurationMS, Truncated: ev.Truncated, TimedOut: ev.TimedOut,
		Detail: ev.Detail, Output: ev.Output, Stdout: ev.Stdout, Stderr: ev.Stderr,
	})
}

// noteGlobal пишет в общий пул памяти сбой конфигурации или привязки сессии.
func (r *Runtime) noteGlobal(taskID domain.TaskID, text string) {
	if r.memory == nil || strings.TrimSpace(text) == "" {
		return
	}
	if err := r.memory.Add(memory.Note{
		Source: memory.SourceCode, Scope: memory.ScopeGlobal, Task: taskID, Text: text,
	}); err != nil {
		r.logger.Warn("write global memory note failed", "task", string(taskID), "error", err)
	}
}

func (r *Runtime) opsSystemPrompt() string {
	return ops.LoadSystemPrompt(
		r.memory, r.host, r.cfg.MemoryNotes, r.cfg.DisableAskUser, r.logger, r.cfg.Language)
}

func (r *Runtime) opsBudgetConfig() ops.BudgetConfig {
	return ops.BudgetConfig{
		Model:        r.cfg.Model,
		Pool:         r.cfg.Pool,
		MaxTurns:     r.cfg.SessionMaxTurns,
		MaxToolCalls: r.cfg.SessionMaxToolCalls,
		MaxDuration:  r.cfg.SessionMaxDuration.Duration(),
		MaxCostUSD:   r.cfg.SessionMaxCostUSD,
	}
}

func (r *Runtime) newOpsToolbox(task domain.Task) (*ops.Toolbox, error) {
	svc, err := r.getService()
	if err != nil {
		return nil, err
	}
	return ops.NewToolbox(ops.Options{
		TaskID:      task.ID,
		Host:        r.host,
		Planner:     r.planner,
		Executor:    r.executor,
		Coordinator: serviceCoordinator{svc: svc, id: task.ID},
		Classifier:  r.classifier,
		Reader:      r.reader,
		Journal:     r.journal,
		Outputs:     r.outputs,
		Memory:      r.memory,
		Sandbox:     r.sandbox,
		DBReader:    r.dbReader,
		DBConfig:    r.dbConfig,
		Limits:      r.opsLimits,
		Logger:      r.logger,
		Observer:    r,
	})
}

func (r *Runtime) newVerifyToolbox(task domain.Task) (*verify.Toolbox, error) {
	svc, err := r.getService()
	if err != nil {
		return nil, err
	}
	return verify.NewToolbox(verify.Options{
		TaskID:            task.ID,
		Host:              r.host,
		Coordinator:       serviceCoordinator{svc: svc, id: task.ID},
		OpsConversationID: task.OpsConversationID,
		Classifier:        r.classifier,
		Reader:            r.reader,
		Journal:           r.journal,
		Outputs:           r.outputs,
		SessionStore:      r.sessionStore,
		Sandbox:           r.sandbox,
		Memory:            r.memory,
		DBReader:          r.dbReader,
		DBConfig:          r.dbConfig,
		Limits:            r.verifyLimits,
		Logger:            r.logger,
	})
}

type serviceCoordinator struct {
	svc *Service
	id  domain.TaskID
}

func (c serviceCoordinator) Snapshot(ctx context.Context) (domain.Task, error) {
	actor, err := c.svc.actor(c.id)
	if err != nil {
		return domain.Task{}, err
	}
	return actor.Snapshot(ctx)
}

func (c serviceCoordinator) Mutate(
	ctx context.Context,
	event domain.Event,
	fn func(*domain.Task) error,
) (domain.Task, error) {
	actor, err := c.svc.actor(c.id)
	if err != nil {
		return domain.Task{}, err
	}
	return actor.Mutate(ctx, event, fn)
}

func (c serviceCoordinator) Fail(ctx context.Context, reason domain.FailureReason) error {
	actor, err := c.svc.actor(c.id)
	if err != nil {
		return err
	}
	return actor.Fail(ctx, reason)
}

func (c serviceCoordinator) ExecutionContext(ctx context.Context) (context.Context, func()) {
	actor, err := c.svc.actor(c.id)
	if err != nil {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		return canceled, func() {}
	}
	return actor.ExecutionContext(ctx)
}
