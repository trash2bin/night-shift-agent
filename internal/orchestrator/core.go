// core.go: сборка ядра agentygo с зависимостями и LoopConfig из конфига сервиса.
package orchestrator

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// Options сборки ядра: обязательны конфиг, LLM, фабрика тулов и filestore.
type CoreOptions struct {
	Config *config.Config
	LLM    corellm.Client
	Tools  func(core.SessionRef) tools.ToolProvider
	Store  *filestore.Store
	Logger *slog.Logger
	Meter  meter.Meter
}

// CoreLoopConfig переносит значения Loop из конфига сервиса и текст WrapUpPrompt из prompts.
func CoreLoopConfig(cfg *config.Config) (core.LoopConfig, error) {
	if cfg == nil {
		return core.LoopConfig{}, errors.New("orchestrator: core config is required")
	}
	switch {
	case cfg.ToolParallelism <= 0:
		return core.LoopConfig{}, errors.New("orchestrator: config field tool_parallelism must be positive")
	case cfg.ToolRatePerSecond <= 0:
		return core.LoopConfig{}, errors.New("orchestrator: config field tool_rate_per_second must be positive")
	case cfg.ToolRateBurst <= 0:
		return core.LoopConfig{}, errors.New("orchestrator: config field tool_rate_burst must be positive")
	case cfg.ExtraTurns < 0:
		return core.LoopConfig{}, errors.New("orchestrator: config field extra_turns must not be negative")
	case cfg.ParkingTTL.Duration() <= 0:
		return core.LoopConfig{}, errors.New("orchestrator: config field parking_ttl must be positive")
	}
	return core.LoopConfig{
		ExtraTurns:         cfg.ExtraTurns,
		MaxToolParallelism: cfg.ToolParallelism,
		ToolRatePerSecond:  float64(cfg.ToolRatePerSecond),
		ToolRateBurst:      cfg.ToolRateBurst,
		ParkingTTLMillis:   cfg.ParkingTTL.Duration().Milliseconds(),
		WrapUpPrompt:       prompts.WrapUp(),
	}, nil
}

// SessionBudget собирает core.Budget из настроек сессии конфига.
func SessionBudget(cfg *config.Config) (core.Budget, error) {
	if cfg == nil {
		return core.Budget{}, errors.New("orchestrator: session config is required")
	}
	return ops.BuildBudget(ops.BudgetConfig{
		Model:        cfg.Model,
		Pool:         cfg.Pool,
		MaxTurns:     cfg.SessionMaxTurns,
		MaxToolCalls: cfg.SessionMaxToolCalls,
		MaxDuration:  cfg.SessionMaxDuration.Duration(),
		MaxCostUSD:   cfg.SessionMaxCostUSD,
	})
}

// WatcherBudget собирает отдельный короткий бюджет сессии watcher из watcher_max_*.
func WatcherBudget(cfg *config.Config) (core.Budget, error) {
	if cfg == nil {
		return core.Budget{}, errors.New("orchestrator: watcher config is required")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return core.Budget{}, errors.New(`config field "model": must not be empty`)
	}
	if strings.TrimSpace(cfg.Pool) == "" {
		return core.Budget{}, errors.New(`config field "pool": must not be empty`)
	}
	maxTurns, err := watcherLimit(cfg.WatcherMaxTurns, "watcher_max_turns")
	if err != nil {
		return core.Budget{}, err
	}
	maxToolCalls, err := watcherLimit(cfg.WatcherMaxToolCalls, "watcher_max_tool_calls")
	if err != nil {
		return core.Budget{}, err
	}
	if cfg.WatcherMaxDuration.Duration() <= 0 {
		return core.Budget{}, errors.New(`config field "watcher_max_duration": must be positive`)
	}
	durationMS := cfg.WatcherMaxDuration.Duration().Milliseconds()
	if durationMS < 1 {
		return core.Budget{}, errors.New(`config field "watcher_max_duration": must be at least 1ms`)
	}
	return core.Budget{
		MaxTurns: maxTurns, MaxToolCalls: maxToolCalls,
		MaxDurationMillis: durationMS, MaxCostUSD: 0,
		Model: cfg.Model, Pool: cfg.Pool,
	}, nil
}

func watcherLimit(value int, field string) (int, error) {
	switch {
	case value == -1:
		return math.MaxInt32, nil
	case value < 1:
		return 0, fmt.Errorf("config field %q: must be -1 or positive", field)
	default:
		return value, nil
	}
}

// NewCoreService проверяет обязательные зависимости и собирает agent.Service ядра.
func NewCoreService(opts CoreOptions) (*agent.Service, error) {
	switch {
	case opts.Config == nil:
		return nil, errors.New("orchestrator: core config is required")
	case opts.LLM == nil:
		return nil, errors.New("orchestrator: core dependency llm is required")
	case opts.Tools == nil:
		return nil, errors.New("orchestrator: core dependency tools is required")
	case opts.Store == nil:
		return nil, errors.New("orchestrator: core dependency store is required")
	}
	loop, err := CoreLoopConfig(opts.Config)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	metrics := opts.Meter
	if metrics == nil {
		metrics = meter.Noop{}
	}
	service, err := agent.NewService(agent.Dependencies{
		LLM:           opts.LLM,
		Tools:         opts.Tools,
		Sessions:      opts.Store,
		Plans:         opts.Store,
		SessionSink:   opts.Store,
		UsageSink:     opts.Store,
		Conversations: opts.Store,
		Index:         opts.Store,
		Guard:         agent.NilGuard{},
		Meter:         metrics,
		Logger:        logger,
		Loop:          loop,
	})
	if err != nil {
		return nil, fmt.Errorf("orchestrator: build agent service: %w", err)
	}
	return service, nil
}
