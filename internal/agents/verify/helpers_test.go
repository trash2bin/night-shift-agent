// helpers_test.go: тестовая обвязка verify-тулов и хранилища истории ops.
package verify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type defaultClassifier struct{}

func (defaultClassifier) Classify(command string) gate.Result { return gate.Classify(command) }
func (defaultClassifier) AnalyzeShellReads(command, cwd string) gate.ReadAnalysis {
	return gate.AnalyzeShellReads(command, cwd)
}
func (defaultClassifier) SensitiveReadPath(raw string) gate.Result {
	return gate.SensitiveReadPath(raw)
}

type testCoordinator struct {
	mu   sync.Mutex
	task domain.Task
}

func (c *testCoordinator) Snapshot(context.Context) (domain.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.task, nil
}

type memRepo struct {
	mu    sync.Mutex
	tasks map[domain.TaskID]domain.Task
}

func newMemRepo(task domain.Task) *memRepo {
	return &memRepo{tasks: map[domain.TaskID]domain.Task{task.ID: task}}
}

func (r *memRepo) Get(id domain.TaskID) (domain.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	task, ok := r.tasks[id]
	if !ok {
		return domain.Task{}, os.ErrNotExist
	}
	return task, nil
}

func (r *memRepo) SaveVerifySessionIDs(
	ctx context.Context,
	taskID domain.TaskID,
	sessionID, conversationID string,
) (domain.Task, error) {
	task, err := r.Get(taskID)
	if err != nil {
		return domain.Task{}, err
	}
	task.VerifySessionID = sessionID
	task.VerifyConversationID = conversationID
	if err := r.Save(task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

func (r *memRepo) Save(task domain.Task) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks[task.ID] = task
	return nil
}

func (r *memRepo) List() ([]domain.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.Task, 0, len(r.tasks))
	for _, task := range r.tasks {
		out = append(out, task)
	}
	return out, nil
}

type testSessionStore struct {
	mu      sync.Mutex
	history map[string][]core.Message
}

func (s *testSessionStore) CommitTurn(context.Context, core.SessionState, []core.Message) error {
	return nil
}

func (s *testSessionStore) LoadState(context.Context, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}

func (s *testSessionStore) LoadHistory(_ context.Context, conversationID string) ([]core.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.Message(nil), s.history[conversationID]...), nil
}

func (s *testSessionStore) LoadContext(ctx context.Context, id string) ([]core.Message, error) {
	return s.LoadHistory(ctx, id)
}

type fakeSandbox struct {
	mu   sync.Mutex
	reqs []sandbox.Request
	run  func(context.Context, sandbox.Request) (sandbox.Result, error)
}

func (f *fakeSandbox) Run(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	fn := f.run
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return sandbox.Result{}, nil
}

func (f *fakeSandbox) requests() []sandbox.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sandbox.Request(nil), f.reqs...)
}

type verifyHarness struct {
	dir         string
	repo        *memRepo
	coord       *testCoordinator
	journalPath string
	outputs     *journal.Outputs
	writer      *journal.Writer
	sessions    *testSessionStore
	sandbox     *fakeSandbox
	scripted    *target.Scripted
	toolbox     *Toolbox
}

func newVerifyHarness(t *testing.T, task domain.Task, entries ...target.ScriptedEntry) *verifyHarness {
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
	if task.ID == "" {
		task.ID = "7"
	}
	if task.State == "" {
		task.State = domain.StateVerifying
	}
	repo := newMemRepo(task)
	coord := &testCoordinator{task: task}
	sessions := &testSessionStore{history: map[string][]core.Message{}}
	sb := &fakeSandbox{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, logger)
	if err != nil {
		t.Fatal(err)
	}
	scripted := target.NewScripted(entries).SetFallback(target.DefaultResolutionFallback())
	toolbox, err := NewToolbox(Options{
		TaskID: task.ID, Host: "target", Coordinator: coord,
		OpsConversationID: "ops-conv",
		Classifier:        defaultClassifier{}, Reader: scripted,
		Journal: writer, Outputs: outputs, SessionStore: sessions, Sandbox: sb,
		Memory: mem,
		Limits: Limits{
			ScriptMaxLines: 20, ReadOutputCap: 4096, ScriptOutputCap: 4096,
			CommandTimeout: 5 * time.Second, CommandTimeoutMax: 10 * time.Second,
		},
		Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &verifyHarness{
		dir: dir, repo: repo, coord: coord, journalPath: journalPath,
		outputs: outputs, writer: writer, sessions: sessions, sandbox: sb,
		scripted: scripted, toolbox: toolbox,
	}
}

func (h *verifyHarness) provider(t *testing.T) tools.ToolProvider {
	t.Helper()
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func (h *verifyHarness) call(t *testing.T, name, args string) (json.RawMessage, error) {
	t.Helper()
	return h.provider(t).Execute(context.Background(), name, json.RawMessage(args))
}

func (h *verifyHarness) journalEvents(t *testing.T) []journal.Event {
	t.Helper()
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func shellEntry(command string, result target.Result) target.ScriptedEntry {
	return target.ScriptedEntry{Argv: target.ShellCommand(command).Argv, Result: result}
}

type startCaptureAgent struct {
	requests []core.StartRequest
}

func (a *startCaptureAgent) RegisterFront(string) error { return nil }

func (a *startCaptureAgent) Start(_ context.Context, req core.StartRequest) (core.Session, error) {
	a.requests = append(a.requests, req)
	conv := req.ConversationID
	if conv == "" {
		conv = "new-converse"
	}
	events := make(chan core.Event)
	close(events)
	return core.Session{ID: "sess-" + req.Text, ConversationID: conv, Events: events}, nil
}

func (a *startCaptureAgent) Attach(context.Context, string, string) (core.Session, error) {
	return core.Session{}, nil
}
func (a *startCaptureAgent) Reply(context.Context, string, string, core.Reply) error {
	return nil
}
func (a *startCaptureAgent) Stop(context.Context, string, string) error { return nil }
func (a *startCaptureAgent) State(context.Context, string, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}
func (a *startCaptureAgent) Active(string, string) bool { return false }

var _ agent.Agent = (*startCaptureAgent)(nil)

// writeForbidSensitivePolicy пишет внешнюю политику с forbid-правилами sensitive_reads.
func writeForbidSensitivePolicy(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile("../../gate/default_policy.jsonc")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	key := `"sensitive_reads"`
	start := strings.Index(text, key)
	if start < 0 {
		t.Fatal("default policy missing sensitive_reads")
	}
	open := strings.Index(text[start:], "{")
	if open < 0 {
		t.Fatal("sensitive_reads has no object")
	}
	open += start
	depth := 0
	end := -1
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		t.Fatal("cannot locate sensitive_reads block")
	}
	rules := `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", ".env.*", "*.env"], "mode": "forbid"},
		{"rule": "sensitive-read-system-forbid", "exact": ["/etc/shadow"], "mode": "forbid"}
	]`
	policy := text[:start] + key + ": {" + rules + "}" + text[end:]
	path := filepath.Join(dir, "gate-policy-forbid.jsonc")
	if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
