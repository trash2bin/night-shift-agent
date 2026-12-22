//go:build dbdatastand

// harness.go: окружение стенда и сборка production-зависимостей поверх SSH-таргета.
package dbdatastand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const (
	defaultTaskID  = "1"
	defaultSSHUser = "ops"
	approvalWait   = 90 * time.Second
	resultWait     = 150 * time.Second
)

type noopSandbox struct{}

func (noopSandbox) Run(context.Context, sandbox.Request) (sandbox.Result, error) {
	return sandbox.Result{}, errors.New("sandbox is not used in db data stand")
}

type standEnv struct {
	addr            string
	host            string
	user            string
	key             string
	stateDir        string
	taskID          string
	planSnapshot    string
	capturePlan     string
	captureJournal  string
	captureTask     string
	approvalTimeout time.Duration
	resultTimeout   time.Duration
}

type harness struct {
	env          *standEnv
	sc           Scenario
	ctx          context.Context
	logger       *slog.Logger
	ssh          *target.SSH
	dbReader     *db.Adapter
	dbConfig     db.Config
	tasks        *store.TaskStore
	writer       *journal.Writer
	outputs      *journal.Outputs
	svc          *orchestrator.Service
	core         *agent.Service
	sessions     *store.FileStore
	llm          *corellm.ScriptedClient
	responses    []corellm.Response
	journalPath  string
	taskStoreDir string
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func loadEnv(t *testing.T) (*standEnv, error) {
	addr := strings.TrimSpace(os.Getenv("DB_STAND_SSH_ADDR"))
	if addr == "" {
		return nil, errors.New("DB_STAND_SSH_ADDR is not set")
	}
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	key := envOr("DB_STAND_SSH_KEY", filepath.Join(root, "secrets", "lab_key"))
	stateDir := strings.TrimSpace(os.Getenv("STAND_STATE_DIR"))
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, fmt.Errorf("state dir %s: %w", stateDir, err)
	}
	if err := os.MkdirAll(absState, 0o755); err != nil {
		return nil, fmt.Errorf("state dir %s: %w", absState, err)
	}
	return &standEnv{
		addr:            addr,
		host:            envOr("DB_STAND_HOST", "target"),
		user:            envOr("DB_STAND_SSH_USER", defaultSSHUser),
		key:             key,
		stateDir:        absState,
		taskID:          envOr("STAND_TASK_ID", defaultTaskID),
		planSnapshot:    filepath.Join(absState, "plan-snapshot.json"),
		capturePlan:     strings.TrimSpace(os.Getenv("STAND_CAPTURE_PLAN")),
		captureJournal:  strings.TrimSpace(os.Getenv("STAND_CAPTURE_JOURNAL")),
		captureTask:     strings.TrimSpace(os.Getenv("STAND_CAPTURE_TASK")),
		approvalTimeout: approvalWait,
		resultTimeout:   resultWait,
	}, nil
}

func newHarness(env *standEnv, sc Scenario) (*harness, error) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	cfg.StateDir = env.stateDir
	cfg.DBDefaultDatabase = sc.Database

	mem, err := memory.NewStore(filepath.Join(env.stateDir, "memory"), cfg.MemoryNoteMaxBytes, logger)
	if err != nil {
		return nil, err
	}
	sshTarget, err := target.NewSSH(target.SSHOptions{
		Host: env.host, Addr: env.addr, User: env.user, KeyPath: env.key,
		OutputCap: cfg.ReadOutputCap, Pinner: mem, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	dbConfig := db.FromConfig(&cfg, filepath.Join(env.stateDir, "backups"))
	dbReader, err := db.NewReader(dbConfig, sshTarget)
	if err != nil {
		return nil, err
	}
	dbWriter, err := db.NewWriter(dbConfig, sshTarget, sshTarget)
	if err != nil {
		return nil, err
	}
	tasks, err := store.NewTaskStore(filepath.Join(env.stateDir, "tasks"))
	if err != nil {
		return nil, err
	}
	journalPath := filepath.Join(env.stateDir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = writer.Close()
		}
	}()
	outputs, err := journal.NewOutputs(filepath.Join(env.stateDir, "outputs"))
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
		Classifier: reloader, Reader: sshTarget, Journal: writer, Outputs: outputs,
		BackupsRoot:    filepath.Join(env.stateDir, "backups"),
		BackupMaxBytes: config.DefaultConfig().FileBackupMaxBytes,
		DBReader:       dbReader, DBConfig: dbConfig,
	})
	if err != nil {
		return nil, err
	}
	exec, err := executor.New(executor.Options{
		Host: env.host, Reader: sshTarget, Executor: sshTarget, Journal: writer, Outputs: outputs,
		Lock: executor.NewChangeLock(), CommandTimeout: cfg.CommandTimeoutMax.Duration(),
		DBWriter: dbWriter, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	budget, err := orchestrator.SessionBudget(&cfg)
	if err != nil {
		return nil, err
	}
	fs, err := store.OpenFileStore(filepath.Join(env.stateDir, "engine"), budget)
	if err != nil {
		return nil, err
	}
	responses := buildResponses(env.taskID, sc)
	scriptedLLM := &corellm.ScriptedClient{Responses: responses}
	providers := ops.NewProviders()
	coreService, err := orchestrator.NewCoreService(orchestrator.CoreOptions{
		Config: &cfg, LLM: scriptedLLM, Tools: providers.Factory, Store: fs.Store, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	runtime, err := orchestrator.NewRuntime(orchestrator.RuntimeOptions{
		Config: &cfg, Host: env.host, Agent: coreService, Providers: providers,
		SessionStore: fs, Classifier: reloader, Reader: sshTarget, Planner: pl, Executor: exec,
		DBReader: dbReader, DBConfig: dbConfig, Journal: writer, Outputs: outputs,
		Memory: mem, Sandbox: noopSandbox{}, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	svc, err := orchestrator.NewService(orchestrator.Options{
		Store: tasks, Journal: writer, Agent: runtime, Starter: runtime, Resumer: runtime,
		Observer: runtime, Memory: mem, TargetHost: env.host,
		Limits: orchestrator.Limits{
			PlansPerTask: cfg.PlansPerTask, Replies: cfg.Replies,
			VerifyRounds: cfg.VerifyRounds, TaskTimeout: cfg.TaskTimeout.Duration(),
		},
		Logger: logger,
		ReleaseLock: func(_ context.Context, taskID domain.TaskID) error {
			return exec.ReleaseLock(taskID)
		},
		PrepareRecovery: runtime.PrepareRecovery,
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return &harness{
		env: env, sc: sc, ctx: context.Background(), logger: logger, ssh: sshTarget,
		dbReader: dbReader, dbConfig: dbConfig, tasks: tasks, writer: writer, outputs: outputs,
		svc: svc, core: coreService, sessions: fs, llm: scriptedLLM, responses: responses,
		journalPath: journalPath, taskStoreDir: filepath.Join(env.stateDir, "tasks"),
	}, nil
}

func (h *harness) close() {
	_ = h.writer.Close()
}

func (h *harness) taskFile(id domain.TaskID) string {
	return filepath.Join(h.taskStoreDir, string(id)+".json")
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("repository root (go.mod) not found")
}
