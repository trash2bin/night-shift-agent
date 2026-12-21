// admin_test.go: тесты JSON-хранилища админки и AdminService с фейками задач/гейта/метрик.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/watcher"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
)

type adminTaskFake struct {
	views []domain.TaskView
	err   error
}

func (f adminTaskFake) List(context.Context) ([]domain.TaskView, error) {
	return f.views, f.err
}

type adminGateFake struct {
	mu        sync.Mutex
	classify  gate.Result
	warnings  []string
	lastErr   error
	reloadErr error
	reloads   int
}

func (g *adminGateFake) Classify(string) gate.Result {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.classify
}
func (g *adminGateFake) LastWarnings() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.warnings...)
}
func (g *adminGateFake) LastError() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastErr
}
func (g *adminGateFake) Reload() ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reloads++
	if g.reloadErr != nil {
		g.lastErr = g.reloadErr
		return nil, g.reloadErr
	}
	g.lastErr = nil
	return append([]string{}, g.warnings...), nil
}

type adminMetricsFake struct {
	obs   watcher.TargetMetrics
	err   error
	calls int
}

func (p *adminMetricsFake) Collect(context.Context) (watcher.TargetMetrics, error) {
	p.calls++
	return p.obs, p.err
}

type adminWatcherFake struct {
	mu            sync.Mutex
	snap          watcher.Snapshot
	paused        bool
	resetCalls    int
	resetErr      error
	pausedHistory []bool
	intervals     []time.Duration
	intervalErr   error
	runCalls      int
	runID         domain.TaskID
	runCreated    bool
	runErr        error
}

func (w *adminWatcherFake) Snapshot() watcher.Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap := w.snap
	snap.Paused = w.paused
	return snap
}
func (w *adminWatcherFake) SetPaused(paused bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.paused = paused
	w.pausedHistory = append(w.pausedHistory, paused)
}
func (w *adminWatcherFake) ResetCooldown() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.resetCalls++
	return w.resetErr
}
func (w *adminWatcherFake) SetInterval(interval time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.intervals = append(w.intervals, interval)
	if w.intervalErr != nil {
		return w.intervalErr
	}
	w.snap.Interval = interval
	return nil
}
func (w *adminWatcherFake) RunNow(context.Context) (domain.TaskID, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runCalls++
	if w.runErr != nil {
		return "", false, w.runErr
	}
	return w.runID, w.runCreated, nil
}

type adminTaskRepoFake struct {
	tasks []domain.Task
	err   error
}

func (r adminTaskRepoFake) List() ([]domain.Task, error) { return r.tasks, r.err }
func (r adminTaskRepoFake) Get(id domain.TaskID) (domain.Task, error) {
	for _, task := range r.tasks {
		if task.ID == id {
			return task, nil
		}
	}
	return domain.Task{}, os.ErrNotExist
}
func (r adminTaskRepoFake) Save(domain.Task) error { return nil }

type adminConversationsFake struct {
	conversations []core.Conversation
	history       map[string][]core.Message
	listErr       error
	loadErr       error
}

func (c *adminConversationsFake) ListConversations(_ context.Context, userID string) ([]core.Conversation, error) {
	if c.listErr != nil {
		return nil, c.listErr
	}
	var out []core.Conversation
	for _, conversation := range c.conversations {
		if conversation.UserID == userID {
			out = append(out, conversation)
		}
	}
	return out, nil
}
func (c *adminConversationsFake) LoadHistory(_ context.Context, id string) ([]core.Message, error) {
	if c.loadErr != nil {
		return nil, c.loadErr
	}
	history, ok := c.history[id]
	if !ok {
		return nil, os.ErrNotExist
	}
	return history, nil
}

func sampleAdminHistory() []core.Message {
	return []core.Message{
		{Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "fix web"}}},
		{Role: core.RoleAssistant, Parts: []core.Part{
			{Kind: "text", Text: "checking"},
			{Kind: "tool_call", ToolCall: &core.ToolCall{
				ID: "call-1", Name: "bash", Arguments: json.RawMessage(`{"command":"uptime"}`),
			}},
		}},
		{Role: core.RoleTool, Parts: []core.Part{{Kind: "tool_result", ToolResult: &core.ToolResult{
			CallID: "call-1", Name: "bash", Output: json.RawMessage(`{"ok":true}`),
		}}}},
	}
}

func sampleAdminObservation() watcher.TargetMetrics {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	expiry := now.Add(30 * 24 * time.Hour)
	days := 30.0
	age := 3600.0
	latest := now.Add(-time.Hour)
	return watcher.TargetMetrics{
		CollectedAt: now, Load1: 0.5, Load5: 0.4, Load15: 0.3, UptimeSeconds: 100,
		MemoryTotalBytes: 1000, MemoryAvailableBytes: 400, MemoryUsedPercent: 60,
		Disks:          []watcher.DiskMetric{{Filesystem: "/dev/sda1", Mount: "/", UsedPercent: 40, UsedKB: 4, TotalKB: 10}},
		FailedUnits:    []string{"web.service"},
		ListeningPorts: []int{443},
		HTTPS:          &watcher.HTTPSMetric{Port: 443, Listening: true, Reachable: true, CertExpiresAt: &expiry, CertDaysLeft: &days},
		Backups:        []watcher.BackupMetric{{Dir: "/var/backups", Checked: true, LatestAt: &latest, AgeSeconds: &age}},
		OOMEvents:      1,
	}
}

func TestAdminStorePersistsSettingsAndHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "admin.json")
	store, err := OpenAdminStore(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("admin store file created on open: %v", err)
	}
	if store.Settings().WatcherPaused {
		t.Fatal("watcher paused by default")
	}
	for i := range 3 {
		obs := sampleAdminObservation()
		obs.CollectedAt = obs.CollectedAt.Add(time.Duration(i) * time.Minute)
		if err := store.RecordObservation(obs); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("admin store mode = %o, want 600", info.Mode().Perm())
	}
	if dirInfo, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	} else if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("admin store dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
	if err := store.SetWatcherPaused(true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetWatcherInterval(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAdminStore(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	settings, history := reopened.Snapshot()
	if !settings.WatcherPaused {
		t.Fatal("watcher pause did not persist")
	}
	if settings.WatcherInterval != "30s" {
		t.Fatalf("watcher interval override = %q, want 30s", settings.WatcherInterval)
	}
	if len(history) != 2 {
		t.Fatalf("history = %d, want limit 2", len(history))
	}
	if !history[1].CollectedAt.Equal(sampleAdminObservation().CollectedAt.Add(2 * time.Minute)) {
		t.Fatalf("history order = %+v", history)
	}
	if len(history[0].Disks) != 1 || history[0].HTTPS == nil || history[0].HTTPS.CertDaysLeft == nil {
		t.Fatalf("observation lost fields: %+v", history[0])
	}
}

func TestAdminStoreRejectsCorruptAndUnsupportedVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "admin.json")
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAdminStore(path, 10); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("corrupt open err = %v, want path", err)
	}
	if err := os.WriteFile(path, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAdminStore(path, 10); err == nil || !strings.Contains(err.Error(), "unsupported version") {
		t.Fatalf("version open err = %v", err)
	}
	for _, body := range []string{
		`{"version":1,"settings":{"watcher_interval":"bad"}}`,
		`{"version":1,"settings":{"watcher_interval":"0s"}}`,
		`{"version":1,"settings":{"watcher_interval":"-1s"}}`,
		`{"version":1,"settings":{"watcher_interval":"25h"}}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenAdminStore(path, 10); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("invalid interval %s open err = %v, want path", body, err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"settings":{"watcher_paused":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, err := OpenAdminStore(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Settings().WatcherInterval != "" || !legacy.Settings().WatcherPaused {
		t.Fatalf("legacy settings = %+v", legacy.Settings())
	}
}

func newAdminHarness(t *testing.T) (*AdminService, *AdminStore, *adminWatcherFake, *adminMetricsFake, *adminGateFake, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenAdminStore(filepath.Join(dir, "admin.json"), 10)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	code := 0
	if err := writer.Append(journal.Event{
		Ts: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), Task: "7", Actor: journal.ActorHuman,
		Type: journal.TypeApproval, Content: `{"decision":"approve"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Append(journal.Event{
		Ts: time.Date(2026, 12, 21, 12, 1, 0, 0, time.UTC), Task: "0", Actor: journal.ActorWatcher,
		Type: journal.TypeCommand, Content: "df -P -k", ExitCode: &code, Output: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.Add(memory.Note{
		Source: memory.SourceTool, Scope: memory.ScopeGlobal, Task: "7", Text: "note text",
	}); err != nil {
		t.Fatal(err)
	}
	if err := mem.Add(memory.Note{
		Source: memory.SourceCode, Scope: memory.ScopeServer, Host: "other-host", Task: "6", Text: "other host note",
	}); err != nil {
		t.Fatal(err)
	}
	if err := mem.Add(memory.Note{
		Source: memory.SourceTool, Scope: memory.ScopeServer, Host: "target", Task: "7", Text: "target note",
	}); err != nil {
		t.Fatal(err)
	}
	views := []domain.TaskView{
		{
			ID: "6", State: string(domain.StateDone), Text: "old", Message: "done",
			UpdatedAt: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
			Usage:     &domain.Usage{InputTokens: 10, OutputTokens: 20, Cost: 0.01, Currency: "USD", Turns: 2, ToolCalls: 3},
		},
		{
			ID: "7", State: string(domain.StateAwaitingApproval), Text: "fix web", Message: "plan ready",
			UpdatedAt: time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC),
			Plan:      &domain.Plan{Risk: domain.RiskHigh},
			Usage:     &domain.Usage{InputTokens: 30, OutputTokens: 40, Cost: 0.02, Currency: "USD", Turns: 1, ToolCalls: 2},
		},
		{ID: "8", State: string(domain.StateFailed), Message: "failed", Failed: "llm_error",
			UpdatedAt: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)},
	}
	tasks := adminTaskFake{views: views}
	gateFake := &adminGateFake{
		classify: gate.Result{Class: gate.Mutate, Rule: "unknown-command", Cause: "unknown command"},
		warnings: []string{"warning one"},
	}
	metrics := &adminMetricsFake{obs: sampleAdminObservation()}
	checkAt := time.Date(2026, 12, 21, 11, 55, 0, 0, time.UTC)
	wf := &adminWatcherFake{snap: watcher.Snapshot{
		Paused: false, Interval: time.Minute, DefaultInterval: time.Minute,
		Cooldown: 10 * time.Minute, CooldownUntil: checkAt.Add(10 * time.Minute),
		KeepConversation: true, ConversationID: "conv-watcher",
		ContextMaxMessages: 40, LastCheckAt: checkAt,
		LastVerdict: &watcher.StoredVerdict{OK: true, Summary: "healthy", At: checkAt},
		Stats: watcher.Stats{
			Ticks: 5, Checks: 2, TasksCreated: 1, OKChecks: 1,
			Errors: 0, Notes: 3, Compactions: 1,
		},
	}}
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	cfg.WatcherInterval = config.Duration(time.Minute)
	if err := store.SetWatcherPaused(true); err != nil {
		t.Fatal(err)
	}
	repo := adminTaskRepoFake{tasks: []domain.Task{
		{ID: "6", Text: "old", State: domain.StateDone, UpdatedAt: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
			OpsConversationID: "conv-ops-6"},
		{ID: "7", Text: "fix web", State: domain.StateAwaitingApproval, UpdatedAt: time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC),
			OpsConversationID: "conv-ops-7", VerifyConversationID: "conv-verify-7"},
		{ID: "8", Text: "failed", State: domain.StateFailed, UpdatedAt: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)},
	}}
	conversations := &adminConversationsFake{
		conversations: []core.Conversation{
			{ID: "conv-ops-7", UserID: "duty", UpdatedAtUnixMillis: time.Date(2026, 12, 21, 11, 30, 0, 0, time.UTC).UnixMilli()},
			{ID: "conv-ops-6", UserID: "duty", UpdatedAtUnixMillis: time.Date(2026, 12, 21, 10, 5, 0, 0, time.UTC).UnixMilli()},
		},
		history: map[string][]core.Message{
			"conv-ops-7": sampleAdminHistory(),
			"conv-watcher": {
				{Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "check"}}},
				{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: "ok"}}},
			},
		},
	}
	runStore, err := watcher.NewFileRunStore(filepath.Join(dir, "watcher-runs"), 10)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := NewAdminService(AdminOptions{
		Tasks: tasks, TaskRepo: repo, Sessions: conversations,
		Gate: gateFake, Metrics: metrics, Watcher: wf, WatcherRuns: runStore, Memory: mem,
		Store: store, Config: &cfg, JournalPath: journalPath, TargetHost: "target",
		Now: func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return admin, store, wf, metrics, gateFake, journalPath
}

func TestAdminServiceStateAggregatesSources(t *testing.T) {
	admin, _, wf, _, _, _ := newAdminHarness(t)
	if !wf.paused || len(wf.pausedHistory) != 1 || !wf.pausedHistory[0] {
		t.Fatalf("persisted pause was not applied: %+v", wf)
	}
	if _, err := admin.CollectMetricsNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := admin.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Tasks.Counts.Total != 3 || state.Tasks.Counts.AwaitingApproval != 1 ||
		state.Tasks.Counts.Done != 1 || state.Tasks.Counts.Failed != 1 {
		t.Fatalf("task counts = %+v", state.Tasks.Counts)
	}
	if state.Tasks.Usage.InputTokens != 40 || state.Tasks.Usage.OutputTokens != 60 ||
		state.Tasks.Usage.Cost != 0.03 || state.Tasks.Usage.Currency != "USD" || state.Tasks.Usage.TasksWithUsage != 2 {
		t.Fatalf("task usage = %+v", state.Tasks.Usage)
	}
	if len(state.Tasks.Items) != 3 || state.Tasks.Items[0].ID != "8" {
		t.Fatalf("task items = %+v", state.Tasks.Items)
	}
	if state.Journal.Total != 2 || len(state.Journal.Events) != 2 {
		t.Fatalf("journal = %+v", state.Journal)
	}
	if len(state.Memory) != 3 || state.Memory[0].Text != "target note" ||
		state.Memory[1].Text != "other host note" || state.Memory[2].Text != "note text" {
		t.Fatalf("memory = %+v", state.Memory)
	}
	if state.Chats.Total != 3 || len(state.Chats.Items) != 3 {
		t.Fatalf("chats = %+v", state.Chats)
	}
	if state.Chats.Items[0].ConversationID != "conv-ops-7" || state.Chats.Items[0].Kind != "ops" {
		t.Fatalf("first chat = %+v", state.Chats.Items[0])
	}
	if state.Watcher.Enabled != true || !state.Watcher.Paused || state.Watcher.Interval != "1m0s" ||
		state.Watcher.DefaultInterval != "1m0s" || state.Watcher.Cooldown != "10m0s" ||
		state.Watcher.CooldownUntil == nil || !state.Watcher.CooldownUntil.Equal(time.Date(2026, 12, 21, 12, 5, 0, 0, time.UTC)) ||
		state.Watcher.ConversationID != "conv-watcher" || state.Watcher.ConversationMessages != 2 ||
		!state.Watcher.KeepConversation || state.Watcher.LastCheckAt == nil ||
		state.Watcher.LastVerdict == nil || !state.Watcher.LastVerdict.OK ||
		state.Watcher.Stats.Checks != 2 || state.Watcher.Stats.Notes != 3 || state.Watcher.Stats.Compactions != 1 {
		t.Fatalf("watcher = %+v", state.Watcher)
	}
	if state.Metrics.Last == nil || len(state.Metrics.History) != 1 || state.Metrics.HistoryLimit != 10 {
		t.Fatalf("metrics = %+v", state.Metrics)
	}
	if state.Watcher.Runs == nil || len(state.Watcher.Runs) != 0 || state.Watcher.RunsError != "" {
		t.Fatalf("empty runs = %+v", state.Watcher)
	}
	if state.Gate.LastError != "" || len(state.Gate.Warnings) != 1 || state.Gate.Warnings[0] != "warning one" {
		t.Fatalf("gate = %+v", state.Gate)
	}
	var cfg map[string]any
	if err := json.Unmarshal(state.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["model"] != "deepseek-chat" || cfg["watcher_interval"] == nil {
		t.Fatalf("config = %v", cfg)
	}
}

func TestAdminServiceActions(t *testing.T) {
	admin, store, wf, metrics, gateFake, _ := newAdminHarness(t)
	ctx := context.Background()
	if err := admin.SetWatcherPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if store.Settings().WatcherPaused || wf.paused {
		t.Fatal("resume did not apply and persist")
	}
	if err := admin.ResetCooldown(ctx); err != nil {
		t.Fatal(err)
	}
	if wf.resetCalls != 1 {
		t.Fatalf("reset calls = %d", wf.resetCalls)
	}
	obs, err := admin.CollectMetricsNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.calls != 1 || obs.Load1 != 0.5 || len(obs.Disks) != 1 {
		t.Fatalf("metrics = %+v calls=%d", obs, metrics.calls)
	}
	check, err := admin.CheckGate(ctx, "rm -rf /")
	if err != nil {
		t.Fatal(err)
	}
	if check.Class != "mutate" || check.Rule != "unknown-command" || check.Cause != "unknown command" {
		t.Fatalf("gate check = %+v", check)
	}
	gateState, err := admin.ReloadGate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if gateFake.reloads != 1 || len(gateState.Warnings) != 1 {
		t.Fatalf("reload = %+v reloads=%d", gateState, gateFake.reloads)
	}
	gateFake.reloadErr = errors.New("broken rules")
	if state, err := admin.ReloadGate(ctx); err == nil || state.LastError == "" {
		t.Fatalf("reload error = %v state=%+v", err, state)
	}
}

func TestAdminServiceIntervalRunAndNotes(t *testing.T) {
	admin, store, wf, _, _, _ := newAdminHarness(t)
	ctx := context.Background()
	if err := admin.SetWatcherInterval(ctx, "30s"); err != nil {
		t.Fatal(err)
	}
	if store.Settings().WatcherInterval != "30s" || len(wf.intervals) != 1 || wf.intervals[0] != 30*time.Second {
		t.Fatalf("interval not applied: settings=%+v intervals=%v", store.Settings(), wf.intervals)
	}
	state, err := admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Watcher.Interval != "30s" || state.Watcher.DefaultInterval != "1m0s" ||
		state.Watcher.IntervalOverride != "30s" {
		t.Fatalf("interval state = %+v", state.Watcher)
	}
	if err := admin.SetWatcherInterval(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if store.Settings().WatcherInterval != "" || len(wf.intervals) != 2 || wf.intervals[1] != time.Minute {
		t.Fatalf("interval reset: settings=%+v intervals=%v", store.Settings(), wf.intervals)
	}
	for _, bad := range []string{"0s", "-5s", "bad", "25h"} {
		err := admin.SetWatcherInterval(ctx, bad)
		if !errors.Is(err, ErrInvalidWatcherInterval) {
			t.Fatalf("invalid interval %q err = %v", bad, err)
		}
	}
	if len(wf.intervals) != 2 {
		t.Fatalf("invalid intervals reached watcher: %v", wf.intervals)
	}
	wf.runID, wf.runCreated = "42", true
	run, err := admin.RunWatcherNow(ctx)
	if err != nil || !run.OK || !run.Created || run.TaskID != "42" || wf.runCalls != 1 {
		t.Fatalf("RunWatcherNow = %+v err=%v calls=%d", run, err, wf.runCalls)
	}
	wf.runErr = errors.New("llm down")
	if _, err := admin.RunWatcherNow(ctx); err == nil || !strings.Contains(err.Error(), "llm down") {
		t.Fatalf("RunWatcherNow error = %v", err)
	}
	// Удаление именованной и анонимной заметки через память harness.
	mem, err := memory.NewStore(filepath.Join(t.TempDir(), "memory"), 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range []memory.Note{
		{Source: memory.SourceTool, Scope: memory.ScopeServer, Host: "target", Name: "profile", Description: "d", Text: "old"},
		{Source: memory.SourceTool, Scope: memory.ScopeServer, Host: "target", Name: "profile", Description: "d2", Text: "new"},
		{Source: memory.SourceTool, Scope: memory.ScopeGlobal, Task: "7", Text: "anonymous"},
	} {
		if err := mem.Add(note); err != nil {
			t.Fatal(err)
		}
	}
	admin.memory = mem
	state, err = admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Memory) != 2 || len(state.Watcher.Notes) != 1 || state.Watcher.Notes[0].Name != "profile" {
		t.Fatalf("memory state = %+v watcher notes=%+v", state.Memory, state.Watcher.Notes)
	}
	namedFound := false
	for _, note := range state.Memory {
		if note.Name == "profile" {
			namedFound = note.Description == "d2" && note.Key != "" && !note.Updated.IsZero()
		}
	}
	if !namedFound {
		t.Fatalf("named note missing metadata: %+v", state.Memory)
	}
	if err := admin.DeleteNote(ctx, AdminNoteRef{Scope: memory.ScopeServer, Host: "target", Name: "profile"}); err != nil {
		t.Fatal(err)
	}
	state, err = admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Memory) != 1 || state.Memory[0].Text != "anonymous" {
		t.Fatalf("memory after named delete = %+v", state.Memory)
	}
	if err := admin.DeleteNote(ctx, AdminNoteRef{Key: state.Memory[0].Key}); err != nil {
		t.Fatal(err)
	}
	if err := admin.DeleteNote(ctx, AdminNoteRef{Key: "anon:missing"}); !errors.Is(err, ErrNoteNotFound) {
		t.Fatalf("unknown note delete err = %v", err)
	}
}

func TestAdminServiceAppliesStoredIntervalAndIntervalError(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenAdminStore(filepath.Join(dir, "admin.json"), 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetWatcherInterval(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Model, cfg.Pool = "deepseek-chat", "smart"
	wf := &adminWatcherFake{snap: watcher.Snapshot{Interval: time.Minute, DefaultInterval: time.Minute}}
	tasks := adminTaskFake{}
	_, err = NewAdminService(AdminOptions{
		Tasks: tasks, Gate: &adminGateFake{}, Watcher: wf, Store: store, Config: &cfg,
		JournalPath: filepath.Join(dir, "journal.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(wf.intervals) != 1 || wf.intervals[0] != 30*time.Second {
		t.Fatalf("stored interval not applied: %v", wf.intervals)
	}
	wf.intervalErr = errors.New("interval refused")
	if err := store.SetWatcherInterval(2 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAdminService(AdminOptions{
		Tasks: tasks, Gate: &adminGateFake{}, Watcher: wf, Store: store, Config: &cfg,
		JournalPath: filepath.Join(dir, "journal.jsonl"),
	}); err == nil || !strings.Contains(err.Error(), "interval refused") {
		t.Fatalf("NewAdminService interval error = %v", err)
	}
}

func TestAdminServiceWithoutWatcherAndErrors(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenAdminStore(filepath.Join(dir, "admin.json"), 5)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	metrics := &adminMetricsFake{err: errors.New("ssh down")}
	admin, err := NewAdminService(AdminOptions{
		Tasks: adminTaskFake{}, Gate: &adminGateFake{},
		Metrics: metrics, Store: store, Config: &cfg,
		JournalPath: filepath.Join(dir, "missing-journal.jsonl"),
		Now:         func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err := admin.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Watcher.Enabled || state.Watcher.Paused || state.Watcher.Interval != "15m0s" ||
		state.Watcher.DefaultInterval != "15m0s" || state.Watcher.Cooldown != "15m0s" ||
		state.Watcher.Notes == nil {
		t.Fatalf("disabled watcher = %+v", state.Watcher)
	}
	if state.Journal.Error != "" || len(state.Journal.Events) != 0 {
		t.Fatalf("missing journal = %+v", state.Journal)
	}
	if err := admin.ResetCooldown(context.Background()); !errors.Is(err, ErrWatcherDisabled) {
		t.Fatalf("reset with disabled watcher = %v", err)
	}
	if err := admin.SetWatcherPaused(context.Background(), true); !errors.Is(err, ErrWatcherDisabled) {
		t.Fatalf("pause with disabled watcher = %v", err)
	}
	if store.Settings().WatcherPaused {
		t.Fatal("disabled pause wrote admin.json")
	}
	if _, err := admin.RunWatcherNow(context.Background()); !errors.Is(err, ErrWatcherDisabled) {
		t.Fatalf("run with disabled watcher = %v", err)
	}
	// Override интервала сохраняется и без включённого watcher, пустое значение сбрасывает.
	if err := admin.SetWatcherInterval(context.Background(), "45s"); err != nil {
		t.Fatal(err)
	}
	state, err = admin.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Watcher.Interval != "45s" || state.Watcher.IntervalOverride != "45s" || state.Watcher.Enabled {
		t.Fatalf("disabled watcher override = %+v", state.Watcher)
	}
	if err := admin.SetWatcherInterval(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CollectMetricsNow(context.Background()); err == nil || !strings.Contains(err.Error(), "ssh down") {
		t.Fatalf("metrics error = %v", err)
	}
	// Невалидная запись журнала отдаётся полем ошибки, а не валит state.
	if err := os.WriteFile(filepath.Join(dir, "missing-journal.jsonl"), []byte("{bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err = admin.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Journal.Error == "" {
		t.Fatalf("corrupt journal error missing: %+v", state.Journal)
	}
}

func TestAdminServiceRequiredDependencies(t *testing.T) {
	store, err := OpenAdminStore(filepath.Join(t.TempDir(), "admin.json"), 5)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cases := []struct {
		name string
		opts AdminOptions
	}{
		{"tasks", AdminOptions{Gate: &adminGateFake{}, Store: store, Config: &cfg, JournalPath: "j"}},
		{"gate", AdminOptions{Tasks: adminTaskFake{}, Store: store, Config: &cfg, JournalPath: "j"}},
		{"store", AdminOptions{Tasks: adminTaskFake{}, Gate: &adminGateFake{}, Config: &cfg, JournalPath: "j"}},
		{"config", AdminOptions{Tasks: adminTaskFake{}, Gate: &adminGateFake{}, Store: store, JournalPath: "j"}},
		{"journal", AdminOptions{Tasks: adminTaskFake{}, Gate: &adminGateFake{}, Store: store, Config: &cfg}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewAdminService(tc.opts); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestAdminServiceChatDetailsAndRejectsUnknown(t *testing.T) {
	admin, _, _, _, _, _ := newAdminHarness(t)
	chat, err := admin.Chat(context.Background(), "conv-ops-7")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Task != "7" || chat.TaskText != "fix web" || chat.Kind != "ops" || len(chat.Messages) != 3 {
		t.Fatalf("chat = %+v", chat)
	}
	if chat.Messages[1].Role != "assistant" || len(chat.Messages[1].Parts) != 2 ||
		chat.Messages[1].Parts[1].ToolName != "bash" ||
		chat.Messages[1].Parts[1].Arguments != `{"command":"uptime"}` {
		t.Fatalf("assistant message = %+v", chat.Messages[1])
	}
	if chat.Messages[2].Role != "tool" || chat.Messages[2].Parts[0].Output != `{"ok":true}` {
		t.Fatalf("tool message = %+v", chat.Messages[2])
	}
	if _, err := admin.Chat(context.Background(), "conv-missing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown chat err = %v", err)
	}
	if _, err := admin.Chat(context.Background(), " "); err == nil {
		t.Fatal("empty chat id accepted")
	}
}

func TestAdminServiceWatcherRunHistory(t *testing.T) {
	admin, _, _, _, _, _ := newAdminHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	ok := true
	record := watcher.RunRecord{
		ID: "run-1", Kind: "check", Trigger: "tick",
		StartedAt: now, FinishedAt: now.Add(2 * time.Second),
		Status: "succeeded", VerdictOK: &ok, VerdictSummary: "healthy",
		ConversationID: "conv-1", SessionID: "sess-1",
		Turns: 2, ToolCalls: 1, NotesWritten: 1,
		SystemPrompt: "system prompt",
		Prompt:       "check now",
		Messages: []watcher.RunMessage{
			{Role: "user", Parts: []watcher.RunPart{{Kind: "text", Text: "check now"}}},
			{Role: "assistant", Parts: []watcher.RunPart{{Kind: "tool_call", ToolName: "bash", ToolCallID: "call-1", Arguments: `{"command":"uptime"}`}}},
			{Role: "tool", Parts: []watcher.RunPart{{Kind: "tool_result", ToolName: "bash", ToolCallID: "call-1", Output: `{"exit_code":0}`}}},
		},
	}
	if err := admin.watcherRuns.Record(record); err != nil {
		t.Fatal(err)
	}
	state, err := admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Watcher.Runs) != 1 || state.Watcher.Runs[0].ID != "run-1" ||
		state.Watcher.Runs[0].Kind != "check" || state.Watcher.Runs[0].VerdictSummary != "healthy" ||
		state.Watcher.RunsError != "" {
		t.Fatalf("runs = %+v", state.Watcher)
	}
	detail, err := admin.WatcherRun(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.ID != "run-1" || detail.SystemPrompt != "system prompt" || len(detail.Messages) != 3 ||
		detail.Messages[1].Parts[0].Arguments != `{"command":"uptime"}` {
		t.Fatalf("detail = %+v", detail)
	}
	if _, err := admin.WatcherRun(ctx, "missing"); !errors.Is(err, ErrWatcherRunNotFound) {
		t.Fatalf("missing run err = %v", err)
	}
	if _, err := admin.WatcherRun(ctx, ""); err == nil {
		t.Fatal("empty run id accepted")
	}
}
