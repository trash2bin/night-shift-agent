// admin_test.go: тесты HTML-каркаса /admin, JSON state и безопасных действий админки.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
)

type fakeAdmin struct {
	mu           sync.Mutex
	state        orchestrator.AdminState
	stateErr     error
	metricsObs   orchestrator.AdminObservation
	metricsErr   error
	runDetail    orchestrator.AdminWatcherRunDetail
	runDetailErr error
	runDetailID  string
	pauseErr     error
	resetErr     error
	gateCheck    orchestrator.AdminGateCheck
	gateCheckErr error
	reloadState  orchestrator.AdminGateState
	reloadErr    error
	chat         orchestrator.AdminChat
	chatErr      error
	chatID       string
	calls        []string
	paused       bool
	gateCommand  string
	interval     string
	intervalErr  error
	runResult    orchestrator.AdminWatcherRunResult
	runErr       error
	deleteRef    orchestrator.AdminNoteRef
	deleteErr    error
}

func (a *fakeAdmin) State(context.Context) (orchestrator.AdminState, error) {
	return a.state, a.stateErr
}
func (a *fakeAdmin) CollectMetricsNow(context.Context) (orchestrator.AdminObservation, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "metrics")
	a.mu.Unlock()
	return a.metricsObs, a.metricsErr
}
func (a *fakeAdmin) SetWatcherPaused(_ context.Context, paused bool) error {
	a.mu.Lock()
	a.calls = append(a.calls, "paused")
	a.paused = paused
	a.mu.Unlock()
	return a.pauseErr
}
func (a *fakeAdmin) ResetCooldown(context.Context) error {
	a.mu.Lock()
	a.calls = append(a.calls, "reset")
	a.mu.Unlock()
	return a.resetErr
}

func (a *fakeAdmin) WatcherRun(_ context.Context, id string) (orchestrator.AdminWatcherRunDetail, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "watcher-run")
	a.runDetailID = id
	a.mu.Unlock()
	return a.runDetail, a.runDetailErr
}
func (a *fakeAdmin) CheckGate(_ context.Context, command string) (orchestrator.AdminGateCheck, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "gate-check")
	a.gateCommand = command
	a.mu.Unlock()
	return a.gateCheck, a.gateCheckErr
}
func (a *fakeAdmin) ReloadGate(context.Context) (orchestrator.AdminGateState, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "gate-reload")
	a.mu.Unlock()
	return a.reloadState, a.reloadErr
}

func (a *fakeAdmin) Chat(_ context.Context, id string) (orchestrator.AdminChat, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "chat")
	a.chatID = id
	a.mu.Unlock()
	return a.chat, a.chatErr
}

func (a *fakeAdmin) SetWatcherInterval(_ context.Context, interval string) error {
	a.mu.Lock()
	a.calls = append(a.calls, "interval")
	a.interval = interval
	a.mu.Unlock()
	return a.intervalErr
}

func (a *fakeAdmin) RunWatcherNow(context.Context) (orchestrator.AdminWatcherRunResult, error) {
	a.mu.Lock()
	a.calls = append(a.calls, "run")
	a.mu.Unlock()
	return a.runResult, a.runErr
}

func (a *fakeAdmin) DeleteNote(_ context.Context, ref orchestrator.AdminNoteRef) error {
	a.mu.Lock()
	a.calls = append(a.calls, "notes-delete")
	a.deleteRef = ref
	a.mu.Unlock()
	return a.deleteErr
}

func TestAdminPageRendersShellAndNavigation(t *testing.T) {
	admin := &fakeAdmin{}
	handler := NewHandler(newFakeService(), nil, admin)
	code, body, header := func() (int, string, http.Header) {
		req := httptest.NewRequest(http.MethodGet, "/admin", nil)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code, resp.Body.String(), resp.Header()
	}()
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if !strings.Contains(header.Get("Content-Type"), "text/html") {
		t.Fatalf("content-type = %q", header.Get("Content-Type"))
	}
	for _, want := range []string{
		`id="admin-app"`, `data-tab="overview"`, `data-tab="watcher"`,
		`data-tab="journal"`, `data-tab="agent"`, `data-tab="data"`, `/static/admin.js`,
		`/static/admin.css`, `action="/ui/tasks"`, `id="admin-watcher-runs"`,
		`id="admin-watcher-run-view"`, `id="admin-metrics-collect"`, `id="admin-target-hint"`, `id="admin-chats"`,
		`id="admin-chat-filter"`, `id="admin-memory"`, `id="admin-memory-filter"`,
		`id="admin-gate-check"`, `href="/admin"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
}

func TestAdminStateReturnsJSON(t *testing.T) {
	admin := &fakeAdmin{state: orchestrator.AdminState{
		TargetHost: "target",
		Now:        time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
		Tasks: orchestrator.AdminTasks{
			Counts: orchestrator.AdminTaskCounts{Total: 2, AwaitingApproval: 1, Done: 1},
		},
		Watcher: orchestrator.AdminWatcher{Enabled: true, Interval: "1m0s", Cooldown: "15m0s"},
		Chats: orchestrator.AdminChats{Total: 1, Items: []orchestrator.AdminChatSummary{{
			Task: "7", TaskText: "fix web", Kind: "ops", ConversationID: "conv-7",
		}}},
		Config:   json.RawMessage(`{"model":"deepseek-chat"}`),
		Gate:     orchestrator.AdminGateState{Warnings: []string{}},
		Settings: orchestrator.AdminSettings{WatcherPaused: true},
	}}
	handler := NewHandler(newFakeService(), nil, admin)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/state", nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("content-type = %q", resp.Header().Get("Content-Type"))
	}
	var got map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["target_host"] != "target" || got["config"] == nil {
		t.Fatalf("state = %v", got)
	}
	watcher, ok := got["watcher"].(map[string]any)
	if !ok || watcher["enabled"] != true || watcher["interval"] != "1m0s" {
		t.Fatalf("watcher = %v", got["watcher"])
	}
	chats, ok := got["chats"].(map[string]any)
	if !ok {
		t.Fatalf("chats = %v", got["chats"])
	}
	if items, ok := chats["items"].([]any); !ok || len(items) != 1 {
		t.Fatalf("chats items = %v", chats["items"])
	}
}

func TestAdminChatEndpoint(t *testing.T) {
	admin := &fakeAdmin{chat: orchestrator.AdminChat{
		ConversationID: "conv-7", Task: "7", Kind: "ops",
		Messages: []orchestrator.AdminChatMessage{{
			Role: "assistant",
			Parts: []orchestrator.AdminChatPart{{
				Kind: "tool_call", ToolName: "bash", Arguments: `{"command":"uptime"}`,
			}},
		}},
	}}
	handler := NewHandler(newFakeService(), nil, admin)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/chats/conv-7", nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || admin.chatID != "conv-7" {
		t.Fatalf("chat = %d %s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), `"conversation_id":"conv-7"`) ||
		!strings.Contains(resp.Body.String(), `"tool_name":"bash"`) {
		t.Fatalf("chat body = %s", resp.Body.String())
	}
	admin.chatErr = errors.New("not found")
	resp = httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/admin/chats/missing", nil))
	if resp.Code != http.StatusNotFound || !strings.Contains(resp.Body.String(), `"error"`) {
		t.Fatalf("missing chat = %d %s", resp.Code, resp.Body.String())
	}
}

func TestAdminWatcherRunEndpoint(t *testing.T) {
	admin := &fakeAdmin{runDetail: orchestrator.AdminWatcherRunDetail{
		AdminWatcherRun: orchestrator.AdminWatcherRun{
			ID: "run-1", Kind: "check", Trigger: "tick", Status: "succeeded",
		},
		SystemPrompt: "system",
		Messages: []orchestrator.AdminChatMessage{{
			Role: "assistant",
			Parts: []orchestrator.AdminChatPart{{
				Kind: "tool_call", ToolName: "bash", Arguments: `{"command":"cat /proc/loadavg"}`,
			}},
		}},
	}}
	handler := NewHandler(newFakeService(), nil, admin)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/watcher/runs/run-1", nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || admin.runDetailID != "run-1" {
		t.Fatalf("watcher run = %d %s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), `"system_prompt":"system"`) ||
		!strings.Contains(resp.Body.String(), `"tool_name":"bash"`) {
		t.Fatalf("watcher run body = %s", resp.Body.String())
	}
	admin.runDetailErr = orchestrator.ErrWatcherRunNotFound
	resp = httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/admin/watcher/runs/missing", nil))
	if resp.Code != http.StatusNotFound || !strings.Contains(resp.Body.String(), `"error"`) {
		t.Fatalf("missing watcher run = %d %s", resp.Code, resp.Body.String())
	}
}

func TestAdminActionsSuccess(t *testing.T) {
	admin := &fakeAdmin{
		metricsObs:  orchestrator.AdminObservation{Load1: 0.5},
		gateCheck:   orchestrator.AdminGateCheck{Class: "mutate", Rule: "unknown-command", Cause: "unknown"},
		reloadState: orchestrator.AdminGateState{Warnings: []string{"warn"}},
		runResult:   orchestrator.AdminWatcherRunResult{OK: true, Created: true, TaskID: "42"},
	}
	handler := NewHandler(newFakeService(), nil, admin)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	if resp := do(http.MethodPost, "/api/admin/metrics/collect", ""); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"load1":0.5`) {
		t.Fatalf("metrics = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodPost, "/api/admin/watcher/paused", `{"paused":true}`); resp.Code != http.StatusOK {
		t.Fatalf("pause = %d %s", resp.Code, resp.Body.String())
	}
	if !admin.paused {
		t.Fatal("pause did not reach admin service")
	}
	if resp := do(http.MethodPost, "/api/admin/watcher/cooldown/reset", ``); resp.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodPost, "/api/admin/gate/check", `{"command":"rm -rf /"}`); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"class":"mutate"`) {
		t.Fatalf("gate check = %d %s", resp.Code, resp.Body.String())
	}
	if admin.gateCommand != "rm -rf /" {
		t.Fatalf("gate command = %q", admin.gateCommand)
	}
	if resp := do(http.MethodPost, "/api/admin/gate/reload", ""); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"warn"`) {
		t.Fatalf("gate reload = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodPost, "/api/admin/watcher/interval", `{"interval":"30s"}`); resp.Code != http.StatusOK {
		t.Fatalf("interval = %d %s", resp.Code, resp.Body.String())
	}
	if admin.interval != "30s" {
		t.Fatalf("interval = %q", admin.interval)
	}
	if resp := do(http.MethodPost, "/api/admin/watcher/run", `{}`); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"created":true`) || !strings.Contains(resp.Body.String(), `"task_id":"42"`) {
		t.Fatalf("run = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodPost, "/api/admin/notes/delete", `{"scope":"server","host":"target","name":"profile"}`); resp.Code != http.StatusOK {
		t.Fatalf("note delete = %d %s", resp.Code, resp.Body.String())
	}
	if admin.deleteRef.Name != "profile" || admin.deleteRef.Scope != "server" || admin.deleteRef.Host != "target" {
		t.Fatalf("delete ref = %+v", admin.deleteRef)
	}
	want := []string{"metrics", "paused", "reset", "gate-check", "gate-reload", "interval", "run", "notes-delete"}
	if strings.Join(admin.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", admin.calls, want)
	}
}

func TestAdminActionsErrorsAndBadJSON(t *testing.T) {
	admin := &fakeAdmin{
		stateErr: errors.New("state failed"), metricsErr: errors.New("ssh failed"),
		pauseErr: errors.New("pause failed"), resetErr: errors.New("reset failed"),
		gateCheckErr: errors.New("gate failed"), reloadErr: errors.New("reload failed"),
		intervalErr: orchestrator.ErrInvalidWatcherInterval, runErr: orchestrator.ErrWatcherDisabled,
		deleteErr: orchestrator.ErrNoteNotFound,
	}
	handler := NewHandler(newFakeService(), nil, admin)
	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code, resp.Body.String()
	}
	cases := []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/api/admin/state", "", http.StatusInternalServerError},
		{http.MethodPost, "/api/admin/metrics/collect", "", http.StatusBadGateway},
		{http.MethodPost, "/api/admin/watcher/paused", `{"paused":true}`, http.StatusConflict},
		{http.MethodPost, "/api/admin/watcher/paused", `{bad`, http.StatusBadRequest},
		{http.MethodPost, "/api/admin/watcher/paused", `{"paused":true,"extra":1}`, http.StatusBadRequest},
		{http.MethodPost, "/api/admin/watcher/cooldown/reset", ``, http.StatusConflict},
		{http.MethodPost, "/api/admin/gate/check", `{"command":"ls"}`, http.StatusConflict},
		{http.MethodPost, "/api/admin/gate/reload", "", http.StatusConflict},
		{http.MethodPost, "/api/admin/watcher/interval", `{"interval":"0s"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/admin/watcher/interval", `{"interval":"30s","extra":1}`, http.StatusBadRequest},
		{http.MethodPost, "/api/admin/watcher/run", `{}`, http.StatusConflict},
		{http.MethodPost, "/api/admin/notes/delete", `{"key":"anon:missing"}`, http.StatusNotFound},
		{http.MethodPost, "/api/admin/notes/delete", `{bad`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		code, body := do(tc.method, tc.path, tc.body)
		if code != tc.status {
			t.Errorf("%s %s status = %d, want %d body=%s", tc.method, tc.path, code, tc.status, body)
		}
		if code != http.StatusOK {
			var payload map[string]string
			if err := json.Unmarshal([]byte(body), &payload); err != nil || payload["error"] == "" {
				t.Errorf("%s %s error JSON = %q", tc.method, tc.path, body)
			}
		}
	}
}

func TestAdminRoutesAbsentWithoutAdmin(t *testing.T) {
	handler := NewHandler(newFakeService(), nil)
	for _, path := range []string{"/admin", "/api/admin/state"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusNotFound {
			t.Fatalf("%s without admin status = %d", path, resp.Code)
		}
	}
}
