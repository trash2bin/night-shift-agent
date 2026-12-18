// core_test.go: проверка сборки ядра, обязательных зависимостей и LoopConfig из конфига.
package orchestrator

import (
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

func defaultCoreConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	return &cfg
}

func validCoreOptions(t *testing.T) CoreOptions {
	t.Helper()
	store, err := filestore.Open(filestore.Config{
		Root: filepath.Join(t.TempDir(), "engine"),
		DefaultBudget: core.Budget{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxDurationMillis: 60_000,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return CoreOptions{
		Config: defaultCoreConfig(),
		LLM:    &corellm.ScriptedClient{},
		Tools: func(core.SessionRef) tools.ToolProvider {
			return nil
		},
		Store:  store,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestCoreLoopConfigMapsDefaultsAndPrompt(t *testing.T) {
	cfg := defaultCoreConfig()
	loop, err := CoreLoopConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if loop.ExtraTurns != 2 || loop.MaxToolParallelism != 6 ||
		loop.ToolRatePerSecond != 50 || loop.ToolRateBurst != 10 ||
		loop.ParkingTTLMillis != (876000*time.Hour).Milliseconds() {
		t.Fatalf("default loop = %+v", loop)
	}
	if loop.WrapUpPrompt != prompts.WrapUp() || strings.TrimSpace(loop.WrapUpPrompt) == "" {
		t.Fatalf("wrap up prompt = %q, want prompts.WrapUp()", loop.WrapUpPrompt)
	}
	cfg.ToolParallelism = 2
	cfg.ToolRatePerSecond = 7
	cfg.ToolRateBurst = 3
	cfg.ExtraTurns = 0
	cfg.ParkingTTL = config.Duration(4 * time.Hour)
	loop, err = CoreLoopConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if loop.ExtraTurns != 0 || loop.MaxToolParallelism != 2 ||
		loop.ToolRatePerSecond != 7 || loop.ToolRateBurst != 3 ||
		loop.ParkingTTLMillis != (4*time.Hour).Milliseconds() {
		t.Fatalf("custom loop = %+v", loop)
	}
}

func TestNewCoreServiceRequiresMandatoryDependencies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*CoreOptions)
		want   string
	}{
		{"config", func(opts *CoreOptions) { opts.Config = nil }, "core config"},
		{"llm", func(opts *CoreOptions) { opts.LLM = nil }, "dependency llm"},
		{"tools", func(opts *CoreOptions) { opts.Tools = nil }, "dependency tools"},
		{"store", func(opts *CoreOptions) { opts.Store = nil }, "dependency store"},
		{"tool_parallelism", func(opts *CoreOptions) { opts.Config.ToolParallelism = 0 }, "tool_parallelism"},
		{"tool_rate_per_second", func(opts *CoreOptions) { opts.Config.ToolRatePerSecond = 0 }, "tool_rate_per_second"},
		{"tool_rate_burst", func(opts *CoreOptions) { opts.Config.ToolRateBurst = 0 }, "tool_rate_burst"},
		{"extra_turns", func(opts *CoreOptions) { opts.Config.ExtraTurns = -1 }, "extra_turns"},
		{"parking_ttl", func(opts *CoreOptions) { opts.Config.ParkingTTL = 0 }, "parking_ttl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := validCoreOptions(t)
			tc.mutate(&opts)
			if _, err := NewCoreService(opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewCoreService error = %v, want mention %q", err, tc.want)
			}
		})
	}
}

func TestNewCoreServiceStartsWithDefaultConfig(t *testing.T) {
	opts := validCoreOptions(t)
	svc, err := NewCoreService(opts)
	if err != nil {
		t.Fatal(err)
	}
	if svc == nil {
		t.Fatal("NewCoreService returned nil")
	}
	if err := svc.RegisterFront("agent"); err != nil {
		t.Fatalf("RegisterFront on built service: %v", err)
	}
}
