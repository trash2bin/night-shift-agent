// serve.go: сборка и запуск демона службы задач на unix-сокете.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/trash2bin/agentygo/meter"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/watcher"
	"github.com/trash2bin/night-shift-agent/internal/channel/control"
	"github.com/trash2bin/night-shift-agent/internal/channel/web"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/llm"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const (
	shutdownTimeout = 5 * time.Second
	// webListenAddr зафиксирован контрактом: порт 8080 внутри контейнера.
	webListenAddr = ":8080"
)

func runServe(ctx context.Context, cfgPath string, logger *slog.Logger) error {
	return runServeOn(ctx, cfgPath, logger, webListenAddr)
}

func runServeOn(ctx context.Context, cfgPath string, logger *slog.Logger, listenWeb string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	env, err := config.LoadEnv(os.LookupEnv)
	if err != nil {
		return err
	}
	if env.DeepSeekModel != "" {
		cfg.Model = env.DeepSeekModel
	}
	registry, err := llm.LoadRegistryForModel(cfg.ModelRegistry, env.DeepSeekModel, cfg.Pool)
	if err != nil {
		return err
	}
	if err := llm.CheckModelPool(registry, cfg.Model, cfg.Pool); err != nil {
		return err
	}
	budget, err := orchestrator.SessionBudget(cfg)
	if err != nil {
		return err
	}
	stateDir, err := config.PrepareStateDirCanonical(cfg.StateDir)
	if err != nil {
		return err
	}
	if cfg.ControlSocket == filepath.Join(cfg.StateDir, "control.sock") {
		cfg.ControlSocket = filepath.Join(stateDir, "control.sock")
	}
	cfg.StateDir = stateDir
	if err := os.MkdirAll(filepath.Dir(cfg.JournalPath), 0o755); err != nil {
		return fmt.Errorf("journal dir: %w", err)
	}
	tasks, err := store.NewTaskStore(filepath.Join(cfg.StateDir, "tasks"))
	if err != nil {
		return err
	}
	engineStore, err := store.OpenFileStore(filepath.Join(cfg.StateDir, "engine"), budget)
	if err != nil {
		return err
	}
	writer, err := journal.Open(cfg.JournalPath)
	if err != nil {
		return err
	}
	defer func() { _ = writer.Close() }()
	outputs, err := journal.NewOutputs(filepath.Join(cfg.StateDir, "outputs"))
	if err != nil {
		return err
	}
	mem, err := memory.NewStore(filepath.Join(cfg.StateDir, "memory"), cfg.MemoryNoteMaxBytes, logger)
	if err != nil {
		return err
	}
	noteSetupFailure := func(err error) error {
		if err == nil {
			return nil
		}
		if addErr := mem.Add(memory.Note{
			Source: memory.SourceCode, Scope: memory.ScopeGlobal,
			Text: "startup failed: " + err.Error(),
		}); addErr != nil {
			logger.Warn("write startup failure memory note failed", "error", addErr)
		}
		return err
	}
	reloader, warnings, err := gate.NewReloader(cfg.GatePolicyPath(), cfg.GateRulesPath())
	if err != nil {
		return noteSetupFailure(err)
	}
	for _, warning := range warnings {
		logger.Warn("gate configuration warning", "warning", warning)
	}
	sshTarget, err := target.NewSSHFromEnv(env, cfg.ReadOutputCap, mem, logger)
	if err != nil {
		return noteSetupFailure(err)
	}
	dbConfig := db.FromConfig(cfg, filepath.Join(cfg.StateDir, "backups"))
	dbReader, err := db.NewReader(dbConfig, sshTarget)
	if err != nil {
		return noteSetupFailure(err)
	}
	dbWriter, err := db.NewWriter(dbConfig, sshTarget, sshTarget)
	if err != nil {
		return noteSetupFailure(err)
	}
	plan, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions:   cfg.PlanMaxActions,
			AddBatchMax:  cfg.PlanAddBatchMax,
			AddCallsMax:  cfg.PlanAddCallsMax,
			ActionRepeat: cfg.PlanActionRepeatMax,
		},
		Classifier:     reloader,
		Reader:         sshTarget,
		Journal:        writer,
		Outputs:        outputs,
		BackupsRoot:    filepath.Join(cfg.StateDir, "backups"),
		BackupMaxBytes: cfg.FileBackupMaxBytes,
		DBReader:       dbReader,
		DBConfig:       dbConfig,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	exec, err := executor.New(executor.Options{
		Host:           env.TargetSSHHost,
		Reader:         sshTarget,
		Executor:       sshTarget,
		Journal:        writer,
		Outputs:        outputs,
		Lock:           executor.NewChangeLock(),
		CommandTimeout: cfg.CommandTimeoutMax.Duration(),
		DBWriter:       dbWriter,
		Logger:         logger,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	sandboxRunner, err := orchestrator.NewSandboxLauncher(*cfg, logger)
	if err != nil {
		return noteSetupFailure(err)
	}
	router, err := llm.NewRouter(
		registry, env.DeepSeekAPIKey, env.DeepSeekBaseURL, engineStore, meter.Noop{}, logger)
	if err != nil {
		return noteSetupFailure(err)
	}
	providers := ops.NewProviders()
	coreService, err := orchestrator.NewCoreService(orchestrator.CoreOptions{
		Config: cfg,
		LLM:    router,
		Tools:  providers.Factory,
		Store:  engineStore.Store,
		Logger: logger,
		Meter:  meter.Noop{},
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	runtime, err := orchestrator.NewRuntime(orchestrator.RuntimeOptions{
		Config:       cfg,
		Host:         env.TargetSSHHost,
		Agent:        coreService,
		Providers:    providers,
		SessionStore: engineStore,
		Classifier:   reloader,
		Reader:       sshTarget,
		Planner:      plan,
		Executor:     exec,
		DBReader:     dbReader,
		DBConfig:     dbConfig,
		Journal:      writer,
		Outputs:      outputs,
		Memory:       mem,
		Sandbox:      sandboxRunner,
		Logger:       logger,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	service, err := orchestrator.NewService(orchestrator.Options{
		Store:      tasks,
		Journal:    writer,
		Agent:      runtime,
		Starter:    runtime,
		Resumer:    runtime,
		Observer:   runtime,
		Memory:     mem,
		TargetHost: env.TargetSSHHost,
		Limits: orchestrator.Limits{
			PlansPerTask:           cfg.PlansPerTask,
			Replies:                cfg.Replies,
			VerifyRounds:           cfg.VerifyRounds,
			TaskTimeout:            cfg.TaskTimeout.Duration(),
			PlanPoolResetOnNewPlan: cfg.PlanPoolResetOnNewPlan,
		},
		Logger: logger,
		ReleaseLock: func(_ context.Context, taskID domain.TaskID) error {
			return exec.ReleaseLock(taskID)
		},
		PrepareRecovery: runtime.PrepareRecovery,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	recorder, err := journal.NewRecorder(writer, outputs)
	if err != nil {
		return noteSetupFailure(err)
	}
	metricsCollector, err := watcher.NewMetricsCollector(watcher.MetricsOptions{
		Reader:     sshTarget,
		Classifier: reloader,
		Recorder:   recorder,
		Logger:     logger,
		Timeout:    cfg.CommandTimeout.Duration(),
		OutputCap:  cfg.ReadOutputCap,
		HTTPSPort:  cfg.MetricsHTTPSPort,
		BackupDirs: cfg.MetricsBackupDirs,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	runStore, err := watcher.NewFileRunStore(
		filepath.Join(cfg.StateDir, "watcher-runs"), cfg.WatcherRunsMax)
	if err != nil {
		return noteSetupFailure(err)
	}
	adminStore, err := orchestrator.OpenAdminStore(
		filepath.Join(cfg.StateDir, "admin.json"), orchestrator.AdminMetricsHistoryLimit)
	if err != nil {
		return noteSetupFailure(err)
	}
	var observer *watcher.Watcher
	var watcherControl orchestrator.AdminWatcherControl
	if cfg.WatcherEnabled {
		watcherBudget, err := orchestrator.WatcherBudget(cfg)
		if err != nil {
			return err
		}
		observer, err = watcher.New(watcher.Options{
			Creator:     service,
			Agent:       coreService,
			Providers:   providers,
			Classifier:  reloader,
			Reader:      sshTarget,
			Recorder:    recorder,
			Memory:      mem,
			Host:        env.TargetSSHHost,
			MemoryNotes: cfg.MemoryNotes,
			Budget:      watcherBudget,
			Language:    cfg.Language,
			Limits: watcher.Limits{
				ReadOutputCap:     cfg.ReadOutputCap,
				CommandTimeout:    cfg.CommandTimeout.Duration(),
				CommandTimeoutMax: cfg.CommandTimeoutMax.Duration(),
			},
			StatePath:          filepath.Join(cfg.StateDir, "watcher-state.json"),
			Cooldown:           cfg.WatcherCooldown.Duration(),
			Interval:           cfg.WatcherInterval.Duration(),
			KeepConversation:   cfg.WatcherKeepConversation,
			ContextMaxMessages: cfg.WatcherContextMaxMessages,
			Conversations:      engineStore,
			Runs:               runStore,
			Logger:             logger,
		})
		if err != nil {
			return noteSetupFailure(err)
		}
		watcherControl = observer
	}
	adminService, err := orchestrator.NewAdminService(orchestrator.AdminOptions{
		Tasks:       service,
		TaskRepo:    tasks,
		Sessions:    engineStore,
		Gate:        reloader,
		Metrics:     metricsCollector,
		Watcher:     watcherControl,
		WatcherRuns: runStore,
		Memory:      mem,
		Store:       adminStore,
		Config:      cfg,
		JournalPath: cfg.JournalPath,
		TargetHost:  env.TargetSSHHost,
		Logger:      logger,
	})
	if err != nil {
		return noteSetupFailure(err)
	}
	if observer != nil {
		go func() {
			if err := observer.Run(ctx); err != nil {
				logger.Error("watcher stopped with error", "error", err)
			}
		}()
	}
	return serveListeners(ctx, cfg.ControlSocket, listenWeb, service, adminService, logger)
}

func serveListeners(
	ctx context.Context,
	socketPath string,
	webAddr string,
	service *orchestrator.Service,
	admin *orchestrator.AdminService,
	logger *slog.Logger,
) error {
	if err := prepareControlSocket(socketPath); err != nil {
		return err
	}
	unixListener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen control socket %s: %w", socketPath, err)
	}
	defer func() {
		_ = unixListener.Close()
		_ = os.Remove(socketPath)
	}()
	if err := os.Chmod(socketPath, 0o600); err != nil {
		return fmt.Errorf("chmod control socket %s: %w", socketPath, err)
	}
	webListener, err := net.Listen("tcp", webAddr)
	if err != nil {
		return fmt.Errorf("listen web interface %s: %w", webAddr, err)
	}
	defer func() { _ = webListener.Close() }()

	api := control.NewHandler(service, control.Options{})
	servers := []*http.Server{
		{Handler: api},
		{Handler: web.NewHandler(service, api, admin)},
	}
	listeners := []net.Listener{unixListener, webListener}
	names := []string{"control", "web"}
	serveErr := make(chan error, len(servers))
	for i := range servers {
		go func(i int) {
			if err := servers[i].Serve(listeners[i]); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case serveErr <- fmt.Errorf("serve %s: %w", names[i], err):
				default:
				}
			}
		}(i)
	}
	logger.Info("task service listening", "socket", socketPath)
	logger.Info("web interface listening", "addr", webListener.Addr().String())
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		for i, server := range servers {
			if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("shutdown %s server: %w", names[i], err)
			}
		}
		return nil
	case err := <-serveErr:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		for _, server := range servers {
			_ = server.Shutdown(shutdownCtx)
		}
		return err
	}
}

func prepareControlSocket(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("control socket dir: %w", err)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("control socket %s: %w", path, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("control socket path %s exists and is not a socket", path)
	}
	conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		return fmt.Errorf("control socket %s is already in use", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale control socket %s: %w", path, err)
	}
	return nil
}
