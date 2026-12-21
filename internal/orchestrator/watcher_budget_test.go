// watcher_budget_test.go: отдельный бюджет watcher-сессий и неизменность бюджета ops/verify.
package orchestrator

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

func TestWatcherBudgetMapsWatcherLimitsSeparately(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	budget, err := WatcherBudget(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if budget.Model != "deepseek-chat" || budget.Pool != "smart" ||
		budget.MaxTurns != 8 || budget.MaxToolCalls != 20 ||
		budget.MaxDurationMillis != 120000 || budget.MaxCostUSD != 0 {
		t.Fatalf("default watcher budget = %+v", budget)
	}
	session, err := SessionBudget(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if session.MaxTurns != 60 || session.MaxToolCalls != 300 ||
		session.MaxDurationMillis != 1_800_000 {
		t.Fatalf("session budget changed by watcher defaults = %+v", session)
	}
	cfg.WatcherMaxTurns = -1
	cfg.WatcherMaxToolCalls = -1
	cfg.WatcherMaxDuration = config.Duration(5 * time.Second)
	budget, err = WatcherBudget(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if budget.MaxTurns != math.MaxInt32 || budget.MaxToolCalls != math.MaxInt32 ||
		budget.MaxDurationMillis != 5000 {
		t.Fatalf("unlimited watcher budget = %+v", budget)
	}
	// session_max_* не зависят от watcher_max_*.
	cfg.SessionMaxTurns = 11
	cfg.SessionMaxToolCalls = 12
	session, err = SessionBudget(&cfg)
	if err != nil || session.MaxTurns != 11 || session.MaxToolCalls != 12 {
		t.Fatalf("session budget = %+v err=%v", session, err)
	}
}

func TestWatcherBudgetRejectsInvalidValues(t *testing.T) {
	base := config.DefaultConfig()
	base.Model, base.Pool = "m", "p"
	cases := []struct {
		name   string
		mutate func(*config.Config)
		field  string
	}{
		{"model", func(c *config.Config) { c.Model = "" }, `"model"`},
		{"pool", func(c *config.Config) { c.Pool = "" }, `"pool"`},
		{"turns zero", func(c *config.Config) { c.WatcherMaxTurns = 0 }, "watcher_max_turns"},
		{"turns negative", func(c *config.Config) { c.WatcherMaxTurns = -2 }, "watcher_max_turns"},
		{"calls zero", func(c *config.Config) { c.WatcherMaxToolCalls = 0 }, "watcher_max_tool_calls"},
		{"duration zero", func(c *config.Config) { c.WatcherMaxDuration = 0 }, "watcher_max_duration"},
		{"duration sub-ms", func(c *config.Config) { c.WatcherMaxDuration = config.Duration(500 * time.Microsecond) }, "watcher_max_duration"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			_, err := WatcherBudget(&cfg)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error = %v, want field %s", err, tc.field)
			}
		})
	}
}
