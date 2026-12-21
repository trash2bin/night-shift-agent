// watcher_test.go: тесты LLM-проверки, заметок, диалога, сжатия, cooldown, архива прогонов и метрик.
package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type gateClassifier struct{}

func (gateClassifier) Classify(command string) gate.Result { return gate.Classify(command) }

type fakeReader struct {
	mu        sync.Mutex
	entries   []target.ScriptedEntry
	calls     []string
	fallback  func(command string) target.Result
	callError error
}

func (f *fakeReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	if err := ctx.Err(); err != nil {
		return target.Result{}, err
	}
	command := ""
	if len(cmd.Argv) == 3 && cmd.Argv[0] == "/bin/bash" && cmd.Argv[1] == "-c" {
		command = cmd.Argv[2]
	} else {
		command = target.CommandLine(cmd.Argv)
	}
	f.mu.Lock()
	f.calls = append(f.calls, command)
	entries := append([]target.ScriptedEntry(nil), f.entries...)
	fallback := f.fallback
	callError := f.callError
	f.mu.Unlock()
	for _, entry := range entries {
		key := target.CommandLine(entry.Argv)
		if len(entry.Argv) == 3 && entry.Argv[0] == "/bin/bash" && entry.Argv[1] == "-c" {
			key = entry.Argv[2]
		}
		if key == command {
			return entry.Result, entry.Err
		}
	}
	if fallback != nil {
		return fallback(command), nil
	}
	if callError != nil {
		return target.Result{}, callError
	}
	return healthyResult(command), nil
}

func (f *fakeReader) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func healthyResult(command string) target.Result {
	switch {
	case command == "pwd":
		return target.Result{Stdout: []byte("/\n")}
	case strings.HasPrefix(command, "readlink -f -- "):
		path := strings.TrimPrefix(command, "readlink -f -- ")
		return target.Result{Stdout: []byte(path + "\n")}
	case strings.HasPrefix(command, "stat -L -c "):
		return target.Result{Stdout: []byte("regular file 1 1 2\n")}
	case strings.HasPrefix(command, "systemctl list-units"):
		return target.Result{}
	case strings.HasPrefix(command, "ss -ltnH"):
		return target.Result{Stdout: []byte("LISTEN 0 128 127.0.0.1:22 0.0.0.0:*\n")}
	case strings.HasPrefix(command, "df -P -k"):
		return target.Result{Stdout: []byte("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000 1000 99000 1% /\n")}
	case strings.HasPrefix(command, "journalctl"):
		return target.Result{}
	case strings.HasPrefix(command, "cat /proc/loadavg"):
		return target.Result{Stdout: []byte("0.10 0.20 0.30 1/100 1234\n")}
	case strings.HasPrefix(command, "cat /proc/uptime"):
		return target.Result{Stdout: []byte("12345.67 100.00\n")}
	case strings.HasPrefix(command, "cat /proc/meminfo"):
		return target.Result{Stdout: []byte("MemTotal:        1000 kB\nMemAvailable:     250 kB\n")}
	default:
		return target.Result{}
	}
}

type fakeCreator struct {
	mu    sync.Mutex
	texts []string
	err   error
}

func (c *fakeCreator) Create(_ context.Context, text string) (domain.TaskID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return "", c.err
	}
	c.texts = append(c.texts, text)
	return domain.TaskID(strconv.Itoa(len(c.texts))), nil
}

func (c *fakeCreator) Texts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

type fakeConversations struct {
	mu      sync.Mutex
	history map[string][]core.Message
	err     error
	loads   []string
}

func (f *fakeConversations) LoadHistory(_ context.Context, conversationID string) ([]core.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads = append(f.loads, conversationID)
	if f.err != nil {
		return nil, f.err
	}
	return append([]core.Message(nil), f.history[conversationID]...), nil
}

func (f *fakeConversations) setHistory(id string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.history == nil {
		f.history = map[string][]core.Message{}
	}
	msgs := make([]core.Message, 0, count)
	for i := range count {
		msgs = append(msgs, core.Message{
			Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: fmt.Sprintf("m%d", i)}},
		})
	}
	f.history[id] = msgs
}

func (f *fakeConversations) Loads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.loads...)
}

type fakeAgent struct {
	mu       sync.Mutex
	requests []core.StartRequest
	starts   int
	run      func(context.Context, core.StartRequest) (core.SessionResult, error)
	startErr error
}

func (a *fakeAgent) RegisterFront(string) error { return nil }

func (a *fakeAgent) Start(ctx context.Context, req core.StartRequest) (core.Session, error) {
	a.mu.Lock()
	a.starts++
	a.requests = append(a.requests, req)
	run := a.run
	startErr := a.startErr
	id := a.starts
	a.mu.Unlock()
	if startErr != nil {
		return core.Session{}, startErr
	}
	convID := req.ConversationID
	if convID == "" {
		convID = fmt.Sprintf("watcher-conv-%d", id)
	}
	events := make(chan core.Event, 4)
	go func() {
		defer close(events)
		result := core.SessionResult{Status: core.StatusSucceeded, Turns: 1, ToolCalls: 1}
		if run != nil {
			got, err := run(ctx, req)
			if err != nil {
				events <- core.Event{
					Kind:  core.EventFailed,
					Error: err.Error(),
					Result: &core.SessionResult{
						Status: core.StatusFailed, Error: err.Error(),
					},
				}
				return
			}
			result = got
		}
		events <- core.Event{Kind: core.EventCompleted, Result: &result}
	}()
	return core.Session{ID: fmt.Sprintf("watcher-%d", id), ConversationID: convID, Events: events}, nil
}

func (a *fakeAgent) Attach(context.Context, string, string) (core.Session, error) {
	return core.Session{}, nil
}
func (a *fakeAgent) Reply(context.Context, string, string, core.Reply) error { return nil }
func (a *fakeAgent) Stop(context.Context, string, string) error              { return nil }
func (a *fakeAgent) State(context.Context, string, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}
func (a *fakeAgent) Active(string, string) bool { return false }

var _ agent.Agent = (*fakeAgent)(nil)

func (a *fakeAgent) startCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.starts
}

func (a *fakeAgent) lastRequest() core.StartRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.requests) == 0 {
		return core.StartRequest{}
	}
	return a.requests[len(a.requests)-1]
}

func testBudget() core.Budget {
	return core.Budget{
		Model: "test/model", Pool: "smart", MaxTurns: 8, MaxToolCalls: 20,
		MaxDurationMillis: int64(2 * time.Minute / time.Millisecond),
	}
}

func callTool(req core.StartRequest, name string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = req.Tools.Execute(context.Background(), name, raw)
	return err
}

func verdictRun(ok bool, summary, task string) func(context.Context, core.StartRequest) (core.SessionResult, error) {
	return func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		payload := map[string]any{"ok": ok, "summary": summary}
		if task != "" {
			payload["task"] = task
		}
		if err := callTool(req, "submit_verdict", payload); err != nil {
			return core.SessionResult{}, err
		}
		return core.SessionResult{Status: core.StatusSucceeded, Turns: 2, ToolCalls: 2}, nil
	}
}

func testRecorder(t *testing.T) (*journal.Recorder, *journal.Writer, string) {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	recorder, err := journal.NewRecorder(writer, outputs)
	if err != nil {
		t.Fatal(err)
	}
	return recorder, writer, journalPath
}

func testMemory(t *testing.T) *memory.Store {
	t.Helper()
	mem, err := memory.NewStore(filepath.Join(t.TempDir(), "memory"), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return mem
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func baseOptions(
	t *testing.T,
	reader target.Reader,
	creator TaskCreator,
	a agent.Agent,
	mem NoteStore,
	statePath string,
	now func() time.Time,
) Options {
	t.Helper()
	if reader == nil {
		reader = &fakeReader{}
	}
	if creator == nil {
		creator = &fakeCreator{}
	}
	if a == nil {
		a = &fakeAgent{}
	}
	if mem == nil {
		mem = testMemory(t)
	}
	if statePath == "" {
		statePath = filepath.Join(t.TempDir(), "watcher-state.json")
	}
	if now == nil {
		fixed := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		now = func() time.Time { return fixed }
	}
	recorder, _, _ := testRecorder(t)
	return Options{
		Creator: creator, Agent: a, Providers: shared.NewProviders(),
		Classifier: gateClassifier{}, Reader: reader, Recorder: recorder,
		Memory: mem, Host: "target", MemoryNotes: 40, Language: "ru",
		Limits: Limits{
			ReadOutputCap: 4096, CommandTimeout: time.Second,
			CommandTimeoutMax: 5 * time.Second,
		},
		Budget: testBudget(), StatePath: statePath,
		Cooldown: 10 * time.Minute, Interval: time.Minute,
		ContextMaxMessages: 40, Now: now, Logger: discardLogger(),
	}
}

func newTestWatcher(t *testing.T, opts Options) *Watcher {
	t.Helper()
	w, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWatcherHealthyTickWritesNoteAndNoTask(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	reader := &fakeReader{}
	creator := &fakeCreator{}
	mem := testMemory(t)
	journalPath := ""
	opts := baseOptions(t, reader, creator, nil, mem, "", func() time.Time { return now })
	recorder, _, path := testRecorder(t)
	opts.Recorder = recorder
	journalPath = path
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		if err := callTool(req, "bash", map[string]any{"command": "cat /proc/loadavg"}); err != nil {
			return core.SessionResult{}, err
		}
		if err := callTool(req, "note_write", map[string]any{
			"name": "server-profile", "description": "lab storefront", "text": "nginx+443, api, postgres",
		}); err != nil {
			return core.SessionResult{}, err
		}
		return verdictRun(true, "server is healthy", "")(context.Background(), req)
	}}
	opts.Agent = a
	w := newTestWatcher(t, opts)
	id, created, err := w.RunOnce(context.Background())
	if err != nil || created || id != "" {
		t.Fatalf("RunOnce = %q %v %v, want healthy", id, created, err)
	}
	if len(creator.Texts()) != 0 || a.startCount() != 1 {
		t.Fatalf("creator=%v starts=%d", creator.Texts(), a.startCount())
	}
	snap := w.Snapshot()
	if snap.Stats.Ticks != 1 || snap.Stats.Checks != 1 || snap.Stats.Notes != 1 ||
		snap.Stats.OKChecks != 1 || snap.Stats.TasksCreated != 0 || snap.Stats.Errors != 0 {
		t.Fatalf("stats = %+v", snap.Stats)
	}
	if snap.LastVerdict == nil || !snap.LastVerdict.OK || snap.LastCheckAt.IsZero() {
		t.Fatalf("snapshot verdict/check = %+v %v", snap.LastVerdict, snap.LastCheckAt)
	}
	note, ok, err := mem.ReadNote("target", "server-profile", "")
	if err != nil || !ok || note.Scope != memory.ScopeServer || note.Host != "target" ||
		note.Source != memory.SourceTool || note.Task != BackgroundTaskID || note.Text != "nginx+443, api, postgres" {
		t.Fatalf("note = %+v ok=%v err=%v", note, ok, err)
	}
	req := a.lastRequest()
	if !req.Ephemeral || req.ConversationID != "" || req.Options == nil || !req.Options.DisableAskUser {
		t.Fatalf("request flags = ephemeral:%v conv:%q opts:%+v", req.Ephemeral, req.ConversationID, req.Options)
	}
	if req.Budget == nil || req.Budget.MaxTurns != 8 || req.Budget.MaxToolCalls != 20 {
		t.Fatalf("watcher budget = %+v", req.Budget)
	}
	if !strings.Contains(req.SystemPrompt, "background watcher agent") ||
		!strings.Contains(req.SystemPrompt, "(none)") {
		t.Fatalf("system prompt = %q", req.SystemPrompt)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Actor == journal.ActorWatcher && ev.Task == "0" && ev.Type == journal.TypeCommand &&
			ev.Content == "cat /proc/loadavg" {
			found = true
		}
	}
	if !found {
		t.Fatalf("journal missing watcher read command: %+v", events)
	}
	info, err := os.Stat(opts.StatePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file = %v mode=%v", err, info)
	}
}

func TestWatcherProblemVerdictCreatesTaskCooldownAndManualRun(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := now
	creator := &fakeCreator{}
	calls := 0
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		calls++
		if calls == 1 {
			return verdictRun(false, "web.service is failed", "Check and fix failed unit web.service")(context.Background(), req)
		}
		return verdictRun(true, "healthy now", "")(context.Background(), req)
	}}
	opts := baseOptions(t, nil, creator, a, nil, "", func() time.Time { return clock })
	w := newTestWatcher(t, opts)
	id, created, err := w.RunOnce(context.Background())
	if err != nil || !created || id == "" {
		t.Fatalf("RunOnce = %q %v %v, want created", id, created, err)
	}
	texts := creator.Texts()
	if len(texts) != 1 || !strings.Contains(texts[0], "web.service") {
		t.Fatalf("creator texts = %v", texts)
	}
	snap := w.Snapshot()
	if snap.Stats.TasksCreated != 1 || snap.LastVerdict == nil || snap.LastVerdict.OK ||
		!snap.CooldownUntil.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("snapshot = %+v verdict=%+v", snap, snap.LastVerdict)
	}
	// В пределах cooldown фоновый тик не зовёт модель и не создаёт задачу.
	if id, created, err := w.RunOnce(context.Background()); err != nil || created || id != "" {
		t.Fatalf("cooldown RunOnce = %q %v %v", id, created, err)
	}
	if a.startCount() != 1 || len(creator.Texts()) != 1 || w.Snapshot().Stats.Ticks != 2 {
		t.Fatalf("cooldown tick did work: starts=%d texts=%v ticks=%d",
			a.startCount(), creator.Texts(), w.Snapshot().Stats.Ticks)
	}
	// Ручной запуск идёт вне cooldown.
	if _, created, err := w.RunNow(context.Background()); err != nil || created {
		t.Fatalf("RunNow created=%v err=%v", created, err)
	}
	if a.startCount() != 2 || len(creator.Texts()) != 1 {
		t.Fatalf("manual run starts=%d texts=%v", a.startCount(), creator.Texts())
	}
	// После сброса cooldown и истечения окна фоновый тик снова работает.
	clock = now.Add(11 * time.Minute)
	if _, _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.startCount() != 3 {
		t.Fatalf("post cooldown starts = %d", a.startCount())
	}
	if err := w.ResetCooldown(); err != nil {
		t.Fatal(err)
	}
	if until := w.Snapshot().CooldownUntil; !until.IsZero() {
		t.Fatalf("cooldown after reset = %v", until)
	}
}

func TestWatcherCooldownAndDialogSurviveRestart(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	creator := &fakeCreator{}
	agent := &fakeAgent{run: verdictRun(false, "disk full", "Free disk space on /")}
	convs := &fakeConversations{}
	opts := baseOptions(t, nil, creator, agent, nil, statePath, func() time.Time { return now })
	opts.KeepConversation = true
	opts.Conversations = convs
	first := newTestWatcher(t, opts)
	if _, created, err := first.RunOnce(context.Background()); err != nil || !created {
		t.Fatalf("first RunOnce created=%v err=%v", created, err)
	}
	convID := first.Snapshot().ConversationID
	if convID == "" {
		t.Fatal("conversation id not saved")
	}
	// Старый формат watcher-state.json читается без ошибок.
	legacyPath := filepath.Join(t.TempDir(), "legacy-state.json")
	if err := os.WriteFile(legacyPath, []byte(`{"fingerprints":{"failed-unit:web.service":"2026-12-21T11:00:00Z"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if legacy, err := New(baseOptions(t, nil, nil, nil, nil, legacyPath, func() time.Time { return now })); err != nil {
		t.Fatal(err)
	} else if snap := legacy.Snapshot(); !snap.CooldownUntil.IsZero() || snap.ConversationID != "" {
		t.Fatalf("legacy state = %+v", snap)
	}
	restartedAgent := &fakeAgent{run: verdictRun(true, "healthy after restart", "")}
	opts2 := baseOptions(t, nil, creator, restartedAgent, nil, statePath, func() time.Time { return now })
	opts2.KeepConversation = true
	opts2.Conversations = convs
	restarted := newTestWatcher(t, opts2)
	snap := restarted.Snapshot()
	if !snap.CooldownUntil.Equal(now.Add(10*time.Minute)) || snap.ConversationID != convID {
		t.Fatalf("restored snapshot = %+v", snap)
	}
	if _, created, err := restarted.RunOnce(context.Background()); err != nil || created || restartedAgent.startCount() != 0 {
		t.Fatalf("restored cooldown did work: created=%v err=%v starts=%d", created, err, restartedAgent.startCount())
	}
	if err := restarted.ResetCooldown(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := restarted.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if restartedAgent.startCount() != 1 {
		t.Fatalf("after reset starts=%d", restartedAgent.startCount())
	}
}

func TestWatcherPauseSkipsTickWithoutStateChanges(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	a := &fakeAgent{}
	reader := &fakeReader{}
	creator := &fakeCreator{}
	opts := baseOptions(t, reader, creator, a, nil, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	w.SetPaused(true)
	if !w.Paused() {
		t.Fatal("watcher not paused")
	}
	id, created, err := w.RunOnce(context.Background())
	if err != nil || created || id != "" {
		t.Fatalf("paused RunOnce = %q %v %v", id, created, err)
	}
	if a.startCount() != 0 || len(reader.Calls()) != 0 || len(creator.Texts()) != 0 {
		t.Fatalf("paused watcher did work: starts=%d calls=%v texts=%v", a.startCount(), reader.Calls(), creator.Texts())
	}
	if _, err := os.Stat(opts.StatePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file created while paused: %v", err)
	}
	if snap := w.Snapshot(); !snap.Paused || snap.Stats.Ticks != 0 || snap.Stats.Checks != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestWatcherToolsNotesAndReadOnlyBash(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	mem := testMemory(t)
	creator := &fakeCreator{}
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		defs, err := req.Tools.Discover(context.Background(), nil)
		if err != nil {
			return core.SessionResult{}, err
		}
		offered := map[string]bool{}
		for _, def := range defs {
			offered[def.Name] = true
			if def.Control {
				return core.SessionResult{}, fmt.Errorf("watcher tool %q must not be control", def.Name)
			}
		}
		for _, want := range []string{"bash", "note_list", "note_read", "note_write", "submit_verdict"} {
			if !offered[want] {
				return core.SessionResult{}, fmt.Errorf("missing watcher tool %q in %v", want, offered)
			}
		}
		if len(offered) != 5 {
			return core.SessionResult{}, fmt.Errorf("unexpected tools: %v", offered)
		}
		if _, err := req.Tools.Execute(context.Background(), "bash", json.RawMessage(`{"command":"rm -rf /tmp/x"}`)); err == nil {
			return core.SessionResult{}, errors.New("mutating bash was not refused")
		}
		if _, err := req.Tools.Execute(context.Background(), "note_write", json.RawMessage(`{"name":"Bad Name","description":"d","text":"x"}`)); err == nil {
			return core.SessionResult{}, errors.New("invalid slug accepted")
		}
		if _, err := req.Tools.Execute(context.Background(), "note_write", json.RawMessage(`{"name":"empty","description":"d","text":"  "}`)); err == nil {
			return core.SessionResult{}, errors.New("empty note text accepted")
		}
		if err := callTool(req, "note_write", map[string]any{
			"name": "shared", "description": "server desc", "text": "server body",
		}); err != nil {
			return core.SessionResult{}, err
		}
		if err := callTool(req, "note_write", map[string]any{
			"name": "shared", "description": "global desc", "text": "global body", "scope": "global",
		}); err != nil {
			return core.SessionResult{}, err
		}
		if err := callTool(req, "note_write", map[string]any{
			"name": "shared", "description": "server desc v2", "text": "server body v2",
		}); err != nil {
			return core.SessionResult{}, err
		}
		readRaw, err := req.Tools.Execute(context.Background(), "note_read", json.RawMessage(`{"name":"shared"}`))
		if err != nil {
			return core.SessionResult{}, err
		}
		var read NoteReadOutput
		if err := json.Unmarshal(readRaw, &read); err != nil {
			return core.SessionResult{}, err
		}
		if read.Scope != memory.ScopeServer || read.Text != "server body v2" || read.Host != "target" || read.Updated.IsZero() {
			return core.SessionResult{}, fmt.Errorf("note_read = %+v", read)
		}
		if _, err := req.Tools.Execute(context.Background(), "note_read", json.RawMessage(`{"name":"shared","scope":"global"}`)); err != nil {
			return core.SessionResult{}, err
		}
		if _, err := req.Tools.Execute(context.Background(), "note_read", json.RawMessage(`{"name":"missing"}`)); err == nil ||
			!strings.Contains(err.Error(), "shared") {
			return core.SessionResult{}, fmt.Errorf("missing note error = %v", err)
		}
		listRaw, err := req.Tools.Execute(context.Background(), "note_list", json.RawMessage(`{}`))
		if err != nil {
			return core.SessionResult{}, err
		}
		var list NoteListOutput
		if err := json.Unmarshal(listRaw, &list); err != nil {
			return core.SessionResult{}, err
		}
		if len(list.Notes) != 2 || list.Notes[0].Scope != memory.ScopeServer || list.Notes[1].Scope != memory.ScopeGlobal {
			return core.SessionResult{}, fmt.Errorf("note_list = %+v", list)
		}
		return verdictRun(true, "checked", "")(context.Background(), req)
	}}
	opts := baseOptions(t, nil, creator, a, mem, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	if _, created, err := w.RunOnce(context.Background()); err != nil || created {
		t.Fatalf("RunOnce created=%v err=%v", created, err)
	}
	note, ok, err := mem.ReadNote("target", "shared", "")
	if err != nil || !ok || note.Text != "server body v2" || note.Description != "server desc v2" {
		t.Fatalf("server note = %+v ok=%v err=%v", note, ok, err)
	}
	global, ok, err := mem.ReadNote("other", "shared", "")
	if err != nil || !ok || global.Text != "global body" || global.Scope != memory.ScopeGlobal {
		t.Fatalf("global note = %+v ok=%v err=%v", global, ok, err)
	}
	if snap := w.Snapshot(); snap.Stats.Notes != 3 {
		t.Fatalf("notes written = %d, want 3", snap.Stats.Notes)
	}
	index, err := mem.NoteIndex("target", "", 40)
	if err != nil || len(index) != 2 {
		t.Fatalf("index = %+v err=%v", index, err)
	}
}

func TestWatcherIndexPromptNoFullTextAndNoteReadInNewDialog(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	mem := testMemory(t)
	if err := mem.Add(memory.Note{Ts: now, Source: memory.SourceTool, Scope: memory.ScopeServer,
		Host: "target", Name: "server-profile", Description: "lab storefront", Text: "SECRET_FULL_BODY"}); err != nil {
		t.Fatal(err)
	}
	if err := mem.Add(memory.Note{Ts: now, Source: memory.SourceTool, Scope: memory.ScopeGlobal,
		Name: "global-note", Description: "shared knowledge", Text: "GLOBAL_BODY"}); err != nil {
		t.Fatal(err)
	}
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		readRaw, err := req.Tools.Execute(context.Background(), "note_read", json.RawMessage(`{"name":"server-profile"}`))
		if err != nil {
			return core.SessionResult{}, err
		}
		var read NoteReadOutput
		if err := json.Unmarshal(readRaw, &read); err != nil {
			return core.SessionResult{}, err
		}
		if read.Text != "SECRET_FULL_BODY" || read.Description != "lab storefront" {
			return core.SessionResult{}, fmt.Errorf("note_read = %+v", read)
		}
		return verdictRun(true, "ok", "")(context.Background(), req)
	}}
	opts := baseOptions(t, nil, nil, a, mem, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	if _, _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := a.lastRequest()
	if !strings.Contains(req.SystemPrompt, "server-profile") || !strings.Contains(req.SystemPrompt, "lab storefront") ||
		!strings.Contains(req.SystemPrompt, "global-note") || !strings.Contains(req.SystemPrompt, "updated ") {
		t.Fatalf("index missing in system prompt: %s", req.SystemPrompt)
	}
	if strings.Contains(req.SystemPrompt, "SECRET_FULL_BODY") || strings.Contains(req.SystemPrompt, "GLOBAL_BODY") {
		t.Fatalf("full note text leaked into watcher index: %s", req.SystemPrompt)
	}
	if strings.Index(req.SystemPrompt, "server-profile") > strings.Index(req.SystemPrompt, "global-note") {
		t.Fatalf("index order must be server then global: %s", req.SystemPrompt)
	}
	if !strings.Contains(req.SystemPrompt, "<untrusted-data>") {
		t.Fatalf("index is not wrapped as untrusted: %s", req.SystemPrompt)
	}
	if !req.Ephemeral || req.ConversationID != "" {
		t.Fatalf("default tick must be ephemeral new dialog: ephemeral=%v conv=%q", req.Ephemeral, req.ConversationID)
	}
}

func TestWatcherKeepConversationReusesDialogAndCompacts(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	mem := testMemory(t)
	convs := &fakeConversations{}
	convs.setHistory("watcher-conv-1", 3)
	var mu sync.Mutex
	var compactionReq, checkReq core.StartRequest
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		defs, err := req.Tools.Discover(context.Background(), nil)
		if err != nil {
			return core.SessionResult{}, err
		}
		names := map[string]bool{}
		for _, def := range defs {
			names[def.Name] = true
		}
		if len(names) == 3 && names["note_write"] && !names["bash"] && !names["submit_verdict"] {
			mu.Lock()
			compactionReq = req
			mu.Unlock()
			if !strings.Contains(req.SystemPrompt, "compacting") ||
				!strings.Contains(req.SystemPrompt, "server-profile") ||
				strings.Contains(req.SystemPrompt, "SECRET_NOTE_BODY") {
				return core.SessionResult{}, fmt.Errorf("compaction prompt = %s", req.SystemPrompt)
			}
			if err := callTool(req, "note_write", map[string]any{
				"name": "server-profile", "description": "updated by compaction", "text": "layout and checks",
			}); err != nil {
				return core.SessionResult{}, err
			}
			return core.SessionResult{Status: core.StatusSucceeded, Turns: 1}, nil
		}
		mu.Lock()
		checkReq = req
		mu.Unlock()
		return verdictRun(true, "healthy", "")(context.Background(), req)
	}}
	opts := baseOptions(t, nil, nil, a, mem, "", func() time.Time { return now })
	opts.KeepConversation = true
	opts.Conversations = convs
	opts.ContextMaxMessages = 3
	// Первый тик создаёт диалог watcher-conv-1 и сохраняет его.
	opts.Agent = &fakeAgent{run: verdictRun(true, "first healthy", "")}
	first := newTestWatcher(t, opts)
	if _, _, err := first.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if first.Snapshot().ConversationID != "watcher-conv-1" {
		t.Fatalf("conversation id = %q", first.Snapshot().ConversationID)
	}
	if err := mem.Add(memory.Note{Ts: now, Source: memory.SourceTool, Scope: memory.ScopeServer,
		Host: "target", Name: "server-profile", Description: "existing", Text: "SECRET_NOTE_BODY"}); err != nil {
		t.Fatal(err)
	}
	// Второй тик: история достигла порога — сначала сжатие в том же диалоге, затем проверка в новом.
	opts.Agent = a
	opts.StatePath = filepath.Join(t.TempDir(), "watcher-state.json")
	if err := saveState(opts.StatePath, watcherState{
		ConversationID: "watcher-conv-1",
		LastCheckAt:    now,
		LastVerdict:    &StoredVerdict{OK: true, Summary: "first healthy", At: now},
	}); err != nil {
		t.Fatal(err)
	}
	w := newTestWatcher(t, opts)
	if _, created, err := w.RunOnce(context.Background()); err != nil || created {
		t.Fatalf("RunOnce created=%v err=%v", created, err)
	}
	mu.Lock()
	compReq, chkReq := compactionReq, checkReq
	mu.Unlock()
	if compReq.ConversationID != "watcher-conv-1" || compReq.Ephemeral {
		t.Fatalf("compaction request = conv:%q ephemeral:%v", compReq.ConversationID, compReq.Ephemeral)
	}
	if chkReq.ConversationID != "" || chkReq.Ephemeral {
		t.Fatalf("check after compaction must use new dialog: conv:%q ephemeral:%v", chkReq.ConversationID, chkReq.Ephemeral)
	}
	if len(convs.Loads()) == 0 || convs.Loads()[0] != "watcher-conv-1" {
		t.Fatalf("history loads = %v", convs.Loads())
	}
	snap := w.Snapshot()
	if snap.Stats.Compactions != 1 || snap.Stats.Checks != 1 || snap.Stats.Notes != 1 {
		t.Fatalf("stats = %+v", snap.Stats)
	}
	if snap.ConversationID == "watcher-conv-1" || snap.ConversationID == "" {
		t.Fatalf("conversation id after compact+check = %q", snap.ConversationID)
	}
	note, ok, err := mem.ReadNote("target", "server-profile", "")
	if err != nil || !ok || note.Text != "layout and checks" {
		t.Fatalf("compaction note = %+v ok=%v err=%v", note, ok, err)
	}
}

func TestWatcherCompactionErrorSkipsTickAndKeepsConversation(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	convs := &fakeConversations{}
	convs.setHistory("conv-old", 5)
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	if err := saveState(statePath, watcherState{ConversationID: "conv-old", LastCheckAt: now}); err != nil {
		t.Fatal(err)
	}
	a := &fakeAgent{run: func(context.Context, core.StartRequest) (core.SessionResult, error) {
		return core.SessionResult{}, errors.New("llm down")
	}}
	opts := baseOptions(t, nil, nil, a, nil, statePath, func() time.Time { return now })
	opts.KeepConversation = true
	opts.Conversations = convs
	opts.ContextMaxMessages = 3
	w := newTestWatcher(t, opts)
	if _, _, err := w.RunOnce(context.Background()); err == nil {
		t.Fatal("compaction error was not returned")
	}
	if a.startCount() != 1 {
		t.Fatalf("check must be skipped after compaction error, starts=%d", a.startCount())
	}
	snap := w.Snapshot()
	if snap.ConversationID != "conv-old" || snap.Stats.Compactions != 0 || snap.Stats.Errors != 1 || snap.Stats.Checks != 0 {
		t.Fatalf("snapshot after compaction error = %+v stats=%+v", snap, snap.Stats)
	}
	// Порог не достигнут — тот же диалог переиспользуется для проверки.
	convs.err = nil
	convs.setHistory("conv-old", 2)
	a.run = verdictRun(true, "ok", "")
	if _, _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if req := a.lastRequest(); req.ConversationID != "conv-old" || req.Ephemeral {
		t.Fatalf("dialog reuse request = conv:%q ephemeral:%v", req.ConversationID, req.Ephemeral)
	}
	if a.startCount() != 2 {
		t.Fatalf("starts=%d", a.startCount())
	}
	// Ошибка чтения истории — ошибка тика без модели.
	convs.err = errors.New("history broken")
	if _, _, err := w.RunOnce(context.Background()); err == nil {
		t.Fatal("history load error was not returned")
	}
	if a.startCount() != 2 || w.Snapshot().Stats.Errors != 2 {
		t.Fatalf("history error starts=%d errors=%d", a.startCount(), w.Snapshot().Stats.Errors)
	}
}

func TestWatcherSessionFailureNoVerdictAndBudget(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	creator := &fakeCreator{}
	startErrAgent := &fakeAgent{startErr: errors.New("llm down")}
	opts := baseOptions(t, nil, creator, startErrAgent, nil, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	if _, created, err := w.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("start error RunOnce err=%v created=%v", err, created)
	}
	if snap := w.Snapshot(); snap.Stats.Errors != 1 || snap.Stats.TasksCreated != 0 || !snap.CooldownUntil.IsZero() {
		t.Fatalf("start error snapshot = %+v", snap)
	}
	noVerdict := &fakeAgent{run: func(context.Context, core.StartRequest) (core.SessionResult, error) {
		return core.SessionResult{Status: core.StatusSucceeded, Turns: 1}, nil
	}}
	opts2 := baseOptions(t, nil, creator, noVerdict, nil, "", func() time.Time { return now })
	w2 := newTestWatcher(t, opts2)
	if _, created, err := w2.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("no verdict RunOnce err=%v created=%v", err, created)
	}
	if snap := w2.Snapshot(); snap.Stats.Errors != 1 || snap.Stats.TasksCreated != 0 {
		t.Fatalf("no verdict snapshot = %+v", snap)
	}
	budgetAgent := &fakeAgent{run: func(context.Context, core.StartRequest) (core.SessionResult, error) {
		return core.SessionResult{
			Status: core.StatusFailed, Reason: core.StopReasonBudget,
			BudgetResource: core.ResourceToolCalls, Error: "tool call budget exhausted",
		}, nil
	}}
	opts3 := baseOptions(t, nil, creator, budgetAgent, nil, "", func() time.Time { return now })
	w3 := newTestWatcher(t, opts3)
	if _, created, err := w3.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("budget RunOnce err=%v created=%v", err, created)
	}
	if snap := w3.Snapshot(); snap.Stats.Errors != 1 || snap.Stats.TasksCreated != 0 {
		t.Fatalf("budget snapshot = %+v", snap)
	}
	creatorErr := &fakeCreator{err: errors.New("create boom")}
	agent := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		if err := callTool(req, "submit_verdict", map[string]any{
			"ok": false, "summary": "problem", "task": "Fix it",
		}); err == nil {
			return core.SessionResult{}, errors.New("creator error was not propagated")
		}
		return core.SessionResult{Status: core.StatusSucceeded}, nil
	}}
	opts4 := baseOptions(t, nil, creatorErr, agent, nil, "", func() time.Time { return now })
	w4 := newTestWatcher(t, opts4)
	if _, created, err := w4.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("creator error RunOnce err=%v created=%v", err, created)
	}
	if snap := w4.Snapshot(); !snap.CooldownUntil.IsZero() || snap.Stats.TasksCreated != 0 {
		t.Fatalf("creator error snapshot = %+v", snap)
	}
}

func TestWatcherSetIntervalValidationAndSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	opts := baseOptions(t, nil, nil, nil, nil, "", func() time.Time { return now })
	opts.Interval = 15 * time.Minute
	w := newTestWatcher(t, opts)
	if err := w.SetInterval(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	snap := w.Snapshot()
	if snap.Interval != 30*time.Second || snap.DefaultInterval != 15*time.Minute {
		t.Fatalf("snapshot interval = %v default=%v", snap.Interval, snap.DefaultInterval)
	}
	for _, bad := range []time.Duration{0, 500 * time.Millisecond, 24*time.Hour + time.Second} {
		if err := w.SetInterval(bad); err == nil {
			t.Fatalf("invalid interval %v accepted", bad)
		}
	}
	if err := w.SetInterval(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := w.SetInterval(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestWatcherEphemeralCoreSessionWithScriptedLLM(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	model := &corellm.ScriptedClient{Responses: []corellm.Response{
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{
			Kind: "tool_call",
			ToolCall: &core.ToolCall{
				ID: "call-1", Name: "note_write",
				Arguments: json.RawMessage(`{"name":"server-profile","description":"lab server","text":"nginx on 443"}`),
			},
		}}}},
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{
			Kind: "tool_call",
			ToolCall: &core.ToolCall{
				ID: "call-2", Name: "submit_verdict",
				Arguments: json.RawMessage(`{"ok":false,"summary":"nginx is stopped","task":"Check and start nginx"}`),
			},
		}}}},
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: "done"}}}},
	}}
	engineStore, err := filestore.Open(filestore.Config{Root: t.TempDir(), DefaultBudget: testBudget()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agent.NewService(agent.Dependencies{
		LLM: model, Tools: func(core.SessionRef) tools.ToolProvider { return nil },
		Sessions: engineStore, Plans: engineStore, SessionSink: engineStore, UsageSink: engineStore,
		Conversations: engineStore, Index: engineStore, Guard: agent.NilGuard{},
		Meter: meter.Noop{}, Logger: discardLogger(),
		Loop: core.LoopConfig{
			ExtraTurns: 2, MaxToolParallelism: 2, ToolRatePerSecond: 50,
			ToolRateBurst: 10, ParkingTTLMillis: 60000, WrapUpPrompt: "stop and summarize",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterFront(shared.FrontID); err != nil {
		t.Fatal(err)
	}
	mem := testMemory(t)
	creator := &fakeCreator{}
	opts := baseOptions(t, nil, creator, svc, mem, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	id, created, err := w.RunOnce(context.Background())
	if err != nil || !created || id == "" {
		t.Fatalf("RunOnce = %q %v %v", id, created, err)
	}
	if len(creator.Texts()) != 1 || !strings.Contains(creator.Texts()[0], "nginx") {
		t.Fatalf("creator texts = %v", creator.Texts())
	}
	if len(model.Requests) == 0 {
		t.Fatal("model was not called")
	}
	req := model.Requests[0]
	if !strings.Contains(req.SystemPrompt, "background watcher agent") {
		t.Fatalf("system prompt = %q", req.SystemPrompt)
	}
	offered := map[string]bool{}
	for _, def := range req.Tools {
		offered[def.Name] = true
		if def.Control {
			t.Fatalf("watcher tool %q must not be control", def.Name)
		}
	}
	if len(offered) != 5 || !offered["bash"] || !offered["note_write"] || !offered["submit_verdict"] {
		t.Fatalf("watcher tools = %v", offered)
	}
	note, ok, err := mem.ReadNote("target", "server-profile", "")
	if err != nil || !ok || note.Text != "nginx on 443" {
		t.Fatalf("note = %+v ok=%v err=%v", note, ok, err)
	}
}

func TestMetricsCommandsAreReadByGate(t *testing.T) {
	commands := []string{
		failedUnitsCommand, listenPortsCommand, diskUsageCommand, oomCommand,
		loadAvgCommand, uptimeCommand, memInfoCommand,
		"curl -skv --max-time 5 https://127.0.0.1:443/",
		target.CommandLine([]string{"find", "/var/backups", "-maxdepth", "2", "-type", "f", "-printf", "%T@ %p\\n"}),
	}
	for _, command := range commands {
		result := gate.Classify(command)
		if result.Class != gate.Read {
			t.Errorf("metrics command %q class = %s rule=%s cause=%s, want read",
				command, result.Class, result.Rule, result.Cause)
		}
	}
}

func TestMetricsParsers(t *testing.T) {
	units := parseFailedUnitNames("● web.service loaded failed failed Web\n* api.timer loaded failed failed Timer\nweb.service loaded failed failed Web\n")
	if len(units) != 2 || units[0] != "api.timer" || units[1] != "web.service" {
		t.Fatalf("failed units = %v", units)
	}
	ports := parseListeningPorts("LISTEN 0 128 0.0.0.0:443 0.0.0.0:*\nLISTEN 0 128 [::]:80 [::]:*\n")
	if !ports[443] || !ports[80] {
		t.Fatalf("ports = %v", ports)
	}
	disks := parseDiskMetrics("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100 95 5 95% /\n/dev/sdb1 100 2 98 2% /data\n")
	if len(disks) != 2 || disks[0].Mount != "/" || disks[0].UsedPercent != 95 {
		t.Fatalf("disks = %+v", disks)
	}
	if expiry, ok := parseCertExpiry("*  expire date: Dec 21 12:00:00 2026 GMT\n"); !ok || expiry.Year() != 2026 {
		t.Fatalf("cert expiry = %v ok=%v", expiry, ok)
	}
	if oom := parseOOMCount("some line\nOut of memory: Killed process 123 (python3)\n"); oom != 1 {
		t.Fatalf("oom count = %d", oom)
	}
	latest, ok := parseBackupLatest("1700000000.5 /var/backups/a.dump\n1800000000.25 /var/backups/b.dump\n")
	if !ok || latest.Unix() != 1800000000 {
		t.Fatalf("backup latest = %v ok=%v", latest, ok)
	}
}

func TestMetricsCollectorFromReadCommands(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	reader := &fakeReader{fallback: func(command string) target.Result {
		switch {
		case command == failedUnitsCommand:
			return target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
		case command == listenPortsCommand:
			return target.Result{Stdout: []byte("LISTEN 0 128 0.0.0.0:443 0.0.0.0:*\nLISTEN 0 128 0.0.0.0:80 0.0.0.0:*\n")}
		case strings.HasPrefix(command, "find /var/backups"):
			ts := strconv.FormatFloat(float64(now.Unix()), 'f', 0, 64)
			return target.Result{Stdout: []byte(ts + " /var/backups/db.dump\n")}
		case strings.HasPrefix(command, "curl -skv"):
			return target.Result{Stderr: []byte("*  expire date: Dec 25 12:00:00 2026 GMT\n")}
		default:
			return healthyResult(command)
		}
	}}
	collector, err := NewMetricsCollector(MetricsOptions{
		Reader: reader, Classifier: gateClassifier{}, Recorder: mustRecorder(t),
		Timeout: time.Second, OutputCap: 4096, Now: func() time.Time { return now },
		HTTPSPort: 443, BackupDirs: []string{"/var/backups"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := collector.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Load1 != 0.10 || m.Load5 != 0.20 || m.Load15 != 0.30 {
		t.Fatalf("load = %v/%v/%v", m.Load1, m.Load5, m.Load15)
	}
	if m.UptimeSeconds != 12345.67 || m.MemoryTotalBytes != 1024000 || m.MemoryAvailableBytes != 256000 {
		t.Fatalf("uptime/mem = %v %d/%d", m.UptimeSeconds, m.MemoryTotalBytes, m.MemoryAvailableBytes)
	}
	if len(m.Disks) != 1 || m.Disks[0].Mount != "/" || m.Disks[0].UsedPercent != 1 {
		t.Fatalf("disks = %+v", m.Disks)
	}
	if len(m.FailedUnits) != 1 || m.FailedUnits[0] != "web.service" {
		t.Fatalf("failed units = %v", m.FailedUnits)
	}
	if len(m.ListeningPorts) != 2 || m.ListeningPorts[0] != 80 || m.ListeningPorts[1] != 443 {
		t.Fatalf("ports = %v", m.ListeningPorts)
	}
	if m.HTTPS == nil || !m.HTTPS.Reachable || m.HTTPS.CertDaysLeft == nil || m.HTTPS.CertExpiresAt == nil {
		t.Fatalf("https = %+v", m.HTTPS)
	}
	if len(m.Backups) != 1 || m.Backups[0].LatestAt == nil || !m.Backups[0].Checked {
		t.Fatalf("backups = %+v", m.Backups)
	}
	if len(reader.Calls()) == 0 {
		t.Fatal("metrics collector did not perform read commands")
	}
}

func mustRecorder(t *testing.T) *journal.Recorder {
	t.Helper()
	recorder, _, _ := testRecorder(t)
	return recorder
}

func TestWatcherSnapshotDoesNotBlockOnLLMSession(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	a := &fakeAgent{run: func(ctx context.Context, req core.StartRequest) (core.SessionResult, error) {
		close(started)
		<-release
		return verdictRun(true, "ok", "")(ctx, req)
	}}
	opts := baseOptions(t, nil, nil, a, nil, "", func() time.Time { return now })
	w := newTestWatcher(t, opts)
	done := make(chan error, 1)
	go func() {
		_, _, err := w.RunOnce(context.Background())
		done <- err
	}()
	<-started
	snapCh := make(chan Snapshot, 1)
	go func() { snapCh <- w.Snapshot() }()
	select {
	case snap := <-snapCh:
		if snap.Stats.Checks != 1 || snap.Stats.Ticks != 1 {
			t.Fatalf("snapshot during session = %+v", snap.Stats)
		}
	case <-time.After(time.Second):
		t.Fatal("Snapshot blocked on running LLM session")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("RunOnce err = %v", err)
	}
}

type fakeRunStore struct {
	mu      sync.Mutex
	records []RunRecord
	err     error
}

func (s *fakeRunStore) Record(record RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.records = append(s.records, record)
	return nil
}

func (s *fakeRunStore) List() ([]RunSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	out := make([]RunSummary, 0, len(s.records))
	for _, record := range slices.Backward(s.records) {
		out = append(out, record.RunSummary)
	}
	return out, nil
}

func (s *fakeRunStore) Load(id string) (RunRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return RunRecord{}, s.err
	}
	for _, record := range s.records {
		if record.ID == id {
			return record, nil
		}
	}
	return RunRecord{}, ErrRunNotFound
}

func TestWatcherArchivesRunTranscriptAndVerdict(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	creator := &fakeCreator{}
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		if err := callTool(req, "bash", map[string]any{"command": "cat /proc/loadavg"}); err != nil {
			return core.SessionResult{}, err
		}
		if err := callTool(req, "note_write", map[string]any{
			"name": "server-profile", "description": "profile", "text": "healthy",
		}); err != nil {
			return core.SessionResult{}, err
		}
		return verdictRun(true, "server healthy", "")(context.Background(), req)
	}}
	store := &fakeRunStore{}
	opts := baseOptions(t, nil, creator, a, nil, "", func() time.Time { return now })
	opts.Runs = store
	w := newTestWatcher(t, opts)
	if _, created, err := w.RunOnce(context.Background()); err != nil || created {
		t.Fatalf("RunOnce created=%v err=%v", created, err)
	}
	if len(store.records) != 1 {
		t.Fatalf("runs = %d, want 1", len(store.records))
	}
	record := store.records[0]
	if record.Kind != "check" || record.Trigger != "tick" || record.Status != "succeeded" ||
		record.VerdictOK == nil || !*record.VerdictOK || record.VerdictSummary != "server healthy" ||
		record.NotesWritten != 1 || record.SystemPrompt == "" || record.Prompt == "" {
		t.Fatalf("run = %+v", record)
	}
	if len(record.Messages) < 3 || record.Messages[0].Role != "user" {
		t.Fatalf("messages = %+v", record.Messages)
	}
	var bashArgs, noteArgs string
	foundResult := false
	for _, message := range record.Messages {
		for _, part := range message.Parts {
			if part.Kind == "tool_call" && part.ToolName == "bash" {
				bashArgs = part.Arguments
			}
			if part.Kind == "tool_call" && part.ToolName == "note_write" {
				noteArgs = part.Arguments
			}
			if part.Kind == "tool_result" && part.ToolName == "bash" && part.Output != "" {
				foundResult = true
			}
		}
	}
	if !strings.Contains(bashArgs, "cat /proc/loadavg") || !strings.Contains(noteArgs, "server-profile") || !foundResult {
		t.Fatalf("transcript = %+v", record.Messages)
	}
	// Ручной проблемный прогон сохраняет trigger manual, задачу и вердикт.
	a2 := &fakeAgent{run: verdictRun(false, "disk full", "Free disk space")}
	opts2 := baseOptions(t, nil, creator, a2, nil, "", func() time.Time { return now })
	opts2.Runs = store
	w2 := newTestWatcher(t, opts2)
	if id, created, err := w2.RunNow(context.Background()); err != nil || !created || id == "" {
		t.Fatalf("RunNow id=%q created=%v err=%v", id, created, err)
	}
	last := store.records[len(store.records)-1]
	if last.Trigger != "manual" || last.VerdictOK == nil || *last.VerdictOK ||
		last.TaskID != "1" || last.VerdictTask != "Free disk space" {
		t.Fatalf("manual run = %+v", last)
	}
}

func TestWatcherArchivesCompactionAndFailedSessions(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store := &fakeRunStore{}
	convs := &fakeConversations{}
	convs.setHistory("conv-1", 40)
	compileCount := 0
	a := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		if strings.Contains(req.Text, "Compact") {
			compileCount++
			if err := callTool(req, "note_write", map[string]any{
				"name": "state", "description": "compacted", "text": "facts",
			}); err != nil {
				return core.SessionResult{}, err
			}
			return core.SessionResult{Status: core.StatusSucceeded, Turns: 1, ToolCalls: 1}, nil
		}
		return verdictRun(true, "healthy", "")(context.Background(), req)
	}}
	opts := baseOptions(t, nil, nil, a, nil, "", func() time.Time { return now })
	opts.KeepConversation = true
	opts.Conversations = convs
	opts.ContextMaxMessages = 5
	opts.Runs = store
	w := newTestWatcher(t, opts)
	// Подставляем сохранённый conversation id через state файл.
	w.mu.Lock()
	w.state.ConversationID = "conv-1"
	w.mu.Unlock()
	if _, _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if compileCount != 1 || len(store.records) != 2 {
		t.Fatalf("compaction runs=%d compile=%d", len(store.records), compileCount)
	}
	if store.records[0].Kind != "compaction" || store.records[0].Trigger != "auto" ||
		store.records[0].VerdictOK != nil || store.records[0].NotesWritten != 1 {
		t.Fatalf("compaction run = %+v", store.records[0])
	}
	if store.records[1].Kind != "check" || store.records[1].Status != "succeeded" {
		t.Fatalf("check run = %+v", store.records[1])
	}
	failed := &fakeAgent{startErr: errors.New("llm unavailable")}
	optsFail := baseOptions(t, nil, nil, failed, nil, "", func() time.Time { return now })
	optsFail.Runs = store
	wFail := newTestWatcher(t, optsFail)
	if _, _, err := wFail.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "llm unavailable") {
		t.Fatalf("failed tick err = %v", err)
	}
	last := store.records[len(store.records)-1]
	if last.Kind != "check" || last.Status != "failed" || !strings.Contains(last.Error, "llm unavailable") {
		t.Fatalf("failed run = %+v", last)
	}
	errStore := &fakeRunStore{err: errors.New("disk full")}
	optsErr := baseOptions(t, nil, nil, &fakeAgent{run: verdictRun(true, "healthy", "")}, nil, "", func() time.Time { return now })
	optsErr.Runs = errStore
	if _, _, err := newTestWatcher(t, optsErr).RunOnce(context.Background()); err != nil {
		t.Fatalf("archive error broke tick: %v", err)
	}
}

func TestFileRunStorePersistsPrunesAndLoads(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "watcher-runs")
	store, err := NewFileRunStore(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for i, id := range []string{"run-1", "run-2", "run-3"} {
		ok := i != 1
		record := RunRecord{
			ID: id, Kind: "check", Trigger: "tick",
			StartedAt:  now.Add(time.Duration(i) * time.Minute),
			FinishedAt: now.Add(time.Duration(i+1) * time.Minute),
			Status:     "succeeded", VerdictOK: &ok,
			SystemPrompt: "system", Prompt: "prompt",
			Messages: []RunMessage{{Role: "user", Parts: []RunPart{{Kind: "text", Text: "check"}}}},
		}
		if err := store.Record(record); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "run-3" || list[1].ID != "run-2" {
		t.Fatalf("list = %+v", list)
	}
	if _, err := store.Load("run-1"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("pruned load err = %v", err)
	}
	if _, err := store.Load("../index"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("unsafe load err = %v", err)
	}
	loaded, err := store.Load("run-3")
	if err != nil || loaded.SystemPrompt != "system" || len(loaded.Messages) != 1 || loaded.VerdictOK == nil || !*loaded.VerdictOK {
		t.Fatalf("loaded = %+v err=%v", loaded, err)
	}
	reopened, err := NewFileRunStore(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	list, err = reopened.List()
	if err != nil || len(list) != 2 || list[0].ID != "run-3" {
		t.Fatalf("reopened list = %+v err=%v", list, err)
	}
	info, err := os.Stat(filepath.Join(dir, "index.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("index mode = %v err=%v", info, err)
	}
	detail, err := os.Stat(filepath.Join(dir, "runs", "run-3.json"))
	if err != nil || detail.Mode().Perm() != 0o600 {
		t.Fatalf("detail mode = %v err=%v", detail, err)
	}
	if dirInfo, err := os.Stat(dir); err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v err=%v", dirInfo, err)
	}
	if err := store.Record(RunRecord{ID: "bad/id", Kind: "check", StartedAt: now}); err == nil {
		t.Fatal("invalid id accepted")
	}
}
