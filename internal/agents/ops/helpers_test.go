// helpers_test.go: тестовая обвязка ops-тулов: журнал, задачи, память, planner, executor, sandbox.
package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// testRepo — файловый репозиторий задач для тестов без импорта internal/store.
type testRepo struct {
	mu  sync.Mutex
	dir string
}

func newTestRepo(t *testing.T, dir string) *testRepo {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &testRepo{dir: dir}
}

func (r *testRepo) path(id domain.TaskID) string {
	return filepath.Join(r.dir, string(id)+".json")
}

func (r *testRepo) Get(id domain.TaskID) (domain.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := os.ReadFile(r.path(id))
	if err != nil {
		return domain.Task{}, err
	}
	var task domain.Task
	if err := json.Unmarshal(data, &task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

func (r *testRepo) SaveOpsSessionIDs(
	ctx context.Context,
	taskID domain.TaskID,
	sessionID, conversationID string,
) (domain.Task, error) {
	task, err := r.Get(taskID)
	if err != nil {
		return domain.Task{}, err
	}
	task.OpsSessionID = sessionID
	task.OpsConversationID = conversationID
	if err := r.Save(task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

func (r *testRepo) Save(task domain.Task) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.path(task.ID), data, 0o644)
}

type defaultClassifier struct{}

func (defaultClassifier) Classify(command string) gate.Result { return gate.Classify(command) }
func (defaultClassifier) ClassifyFileWritePath(raw string) gate.Result {
	return gate.ClassifyFileWritePath(raw)
}
func (defaultClassifier) EffectiveArgv(argv []string) ([]string, bool) {
	return gate.ClassifyEffectiveArgv(argv)
}
func (defaultClassifier) IsScriptCommand(argv []string) bool {
	return gate.IsScriptCommand(argv)
}
func (defaultClassifier) AnalyzeCommand(argv []string, stdin, cwd string) gate.CommandAnalysis {
	return gate.AnalyzeCommand(argv, stdin, cwd)
}
func (defaultClassifier) ExecDirs() []string {
	return gate.ExecDirs()
}
func (defaultClassifier) SensitiveReadPath(raw string) gate.Result {
	return gate.SensitiveReadPath(raw)
}
func (defaultClassifier) AnalyzeShellReads(command, cwd string) gate.ReadAnalysis {
	return gate.AnalyzeShellReads(command, cwd)
}

type fakeSandbox struct {
	mu     sync.Mutex
	reqs   []sandbox.Request
	run    func(context.Context, sandbox.Request) (sandbox.Result, error)
	result sandbox.Result
	err    error
}

func (f *fakeSandbox) Run(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	run := f.run
	f.mu.Unlock()
	if run != nil {
		return run(ctx, req)
	}
	return f.result, f.err
}

func (f *fakeSandbox) requests() []sandbox.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sandbox.Request(nil), f.reqs...)
}

// testCoordinator — тестовая реализация владельца состояния задачи поверх файлового repo.
type testCoordinator struct {
	mu           sync.Mutex
	repo         planner.TaskRepository
	writer       *journal.Writer
	taskID       domain.TaskID
	activeCtx    context.Context
	activeCancel context.CancelFunc
}

func (c *testCoordinator) id() domain.TaskID {
	if c.taskID == "" {
		return "7"
	}
	return c.taskID
}

func (c *testCoordinator) Snapshot(ctx context.Context) (domain.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.repo.Get(c.id())
}

func (c *testCoordinator) Mutate(ctx context.Context, event domain.Event, fn func(*domain.Task) error) (domain.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current, err := c.repo.Get(c.id())
	if err != nil {
		return domain.Task{}, err
	}
	task := current
	if err := fn(&task); err != nil {
		return domain.Task{}, err
	}
	if task.State != current.State {
		return domain.Task{}, errors.New("task mutate must not change state directly")
	}
	if event != "" {
		to, ok := domain.NextState(current.State, event)
		if !ok {
			return domain.Task{}, fmt.Errorf("transition from %s by event %s is not allowed", current.State, event)
		}
		task.State = to
	}
	if err := c.repo.Save(task); err != nil {
		return domain.Task{}, err
	}
	c.syncActiveLocked(task.State)
	return task, nil
}

func (c *testCoordinator) ExecutionContext(ctx context.Context) (context.Context, func()) {
	c.mu.Lock()
	task, err := c.repo.Get(c.id())
	if err == nil && task.State.Active() {
		if c.activeCtx == nil {
			c.activeCtx, c.activeCancel = context.WithCancel(context.Background())
		}
		active := c.activeCtx
		c.mu.Unlock()
		return active, func() {}
	}
	c.mu.Unlock()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	return canceled, func() {}
}

func (c *testCoordinator) syncActiveLocked(state domain.State) {
	if state.Active() {
		if c.activeCtx == nil {
			c.activeCtx, c.activeCancel = context.WithCancel(context.Background())
		}
		return
	}
	if c.activeCancel != nil {
		c.activeCancel()
		c.activeCancel = nil
	}
	c.activeCtx = nil
}

func (c *testCoordinator) Fail(ctx context.Context, reason domain.FailureReason) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	task, err := c.repo.Get(c.id())
	if err != nil {
		return err
	}
	task.State = domain.StateFailed
	task.Failed = reason
	task.Message = "Failed: " + string(reason)
	task.Draft = nil
	if err := c.repo.Save(task); err != nil {
		return err
	}
	if c.writer != nil {
		_ = c.writer.Append(journal.NewTaskEvent(task.ID, task.State))
		_ = c.writer.Append(journal.NewResultFailedEvent(task.ID, reason))
	}
	c.syncActiveLocked(task.State)
	return nil
}

type eventCapture struct {
	mu     sync.Mutex
	events []Event
}

func (c *eventCapture) Emit(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
}

func (c *eventCapture) snapshot() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events...)
}

// lockedBuffer — потокобезопасный буфер логов для тестов с горутинами.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testHarness struct {
	dir         string
	repo        *testRepo
	journalPath string
	outputs     *journal.Outputs
	writer      *journal.Writer
	scripted    *target.Scripted
	executor    *executor.Executor
	lock        *executor.ChangeLock
	mem         *memory.Store
	sandbox     *fakeSandbox
	toolbox     *Toolbox
	coord       *testCoordinator
	events      *eventCapture
	logBuf      *lockedBuffer
}

type harnessOptions struct {
	taskID        domain.TaskID
	limits        *Limits
	entries       []target.ScriptedEntry
	memory        *memory.Store
	observer      EventSink
	exec          target.Executor
	prepTask      func(*domain.Task)
	sandboxRunner sandbox.Runner
	dbReader      db.Reader
	dbWriter      db.Writer
	dbConfig      db.Config
}

func defaultLimits() Limits {
	return Limits{
		PlansPerTask:        10,
		PlanMaxActions:      20,
		PlanAddBatchMax:     20,
		PlanAddCallsMax:     10,
		PlanActionRepeatMax: 5,
		ScriptMaxLines:      120,
		ReadOutputCap:       262144,
		ScriptOutputCap:     262144,
		CommandTimeout:      30 * time.Second,
		CommandTimeoutMax:   300 * time.Second,
	}
}

func newHarnessWith(t *testing.T, opts harnessOptions) *testHarness {
	t.Helper()
	dir := t.TempDir()
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	repo := newTestRepo(t, filepath.Join(dir, "tasks"))
	taskID := opts.taskID
	if taskID == "" {
		taskID = "7"
	}
	task := domain.Task{
		ID:      taskID,
		Text:    "restart nginx",
		State:   domain.StateInvestigating,
		Message: "Investigating: task " + string(taskID) + " is in progress",
	}
	if opts.prepTask != nil {
		opts.prepTask(&task)
	}
	if err := repo.Save(task); err != nil {
		t.Fatal(err)
	}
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
	mem := opts.memory
	if mem == nil {
		mem, err = memory.NewStore(filepath.Join(dir, "memory"), 4096, logger)
		if err != nil {
			t.Fatal(err)
		}
	}
	scripted := target.NewScripted(target.WithResolvedAliases(opts.entries)).SetFallback(target.DefaultResolutionFallback())
	limits := defaultLimits()
	if opts.limits != nil {
		limits = *opts.limits
	}
	classifier := defaultClassifier{}
	plannerInst, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions:   limits.PlanMaxActions,
			AddBatchMax:  limits.PlanAddBatchMax,
			AddCallsMax:  limits.PlanAddCallsMax,
			ActionRepeat: limits.PlanActionRepeatMax,
		},
		Classifier:     classifier,
		Reader:         scripted,
		Journal:        writer,
		Outputs:        outputs,
		BackupsRoot:    filepath.Join(dir, "backups"),
		BackupMaxBytes: 16 * 1024 * 1024,
		DBReader:       opts.dbReader,
		DBConfig:       opts.dbConfig,
	})
	if err != nil {
		t.Fatal(err)
	}
	lock := executor.NewChangeLock()
	execTarget := opts.exec
	if execTarget == nil {
		execTarget = scripted
	}
	exec, err := executor.New(executor.Options{
		Host:           "target",
		Reader:         scripted,
		Executor:       execTarget,
		Journal:        writer,
		Outputs:        outputs,
		Lock:           lock,
		CommandTimeout: limits.CommandTimeoutMax,
		DBWriter:       opts.dbWriter,
		Logger:         logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := &eventCapture{}
	observer := opts.observer
	if observer == nil {
		observer = SinkFunc(events.Emit)
	}
	sb := &fakeSandbox{}
	runner := sandbox.Runner(sb)
	if opts.sandboxRunner != nil {
		runner = opts.sandboxRunner
	}
	coord := &testCoordinator{repo: repo, writer: writer, taskID: taskID}
	toolbox, err := NewToolbox(Options{
		TaskID:      taskID,
		Host:        "target",
		Planner:     plannerInst,
		Executor:    exec,
		Coordinator: coord,
		Classifier:  classifier,
		Reader:      scripted,
		Journal:     writer,
		Outputs:     outputs,
		Memory:      mem,
		Sandbox:     runner,
		DBReader:    opts.dbReader,
		DBConfig:    opts.dbConfig,
		Limits:      limits,
		Logger:      logger,
		Observer:    observer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testHarness{
		dir: dir, repo: repo, journalPath: journalPath, outputs: outputs, writer: writer,
		scripted: scripted, executor: exec, lock: lock, mem: mem, sandbox: sb,
		toolbox: toolbox, coord: coord, events: events, logBuf: logBuf,
	}
}

func newHarness(t *testing.T, entries ...target.ScriptedEntry) *testHarness {
	t.Helper()
	return newHarnessWith(t, harnessOptions{entries: entries})
}

func shellEntry(command string, result target.Result) target.ScriptedEntry {
	return target.ScriptedEntry{Argv: target.ShellCommand(command).Argv, Result: result}
}

func (h *testHarness) journalEvents(t *testing.T) []journal.Event {
	t.Helper()
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// isPlannerReadContent отличает служебные чтения планировщика и предусловий от исполнения действия.
func isPlannerReadContent(content string) bool {
	for _, prefix := range []string{
		"readlink -f -- ", "stat -c ", "stat -L -c ", "head -c ", "sha256sum -- ", "command -v ", "pwd",
		"systemctl cat ", "cat -- ",
	} {
		if content == strings.TrimSpace(prefix) || strings.HasPrefix(content, prefix) {
			return true
		}
	}
	return strings.Contains(content, "for dir in $PATH") ||
		strings.Contains(content, "not-writable") ||
		strings.Contains(content, "write_identity")
}

func (h *testHarness) executedCommandEvents(t *testing.T) []journal.Event {
	t.Helper()
	var out []journal.Event
	for _, ev := range h.journalEvents(t) {
		if ev.Type == journal.TypeCommand && !isPlannerReadContent(ev.Content) {
			out = append(out, ev)
		}
	}
	return out
}

func (h *testHarness) executedCommandContents(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, ev := range h.executedCommandEvents(t) {
		out = append(out, ev.Content)
	}
	return out
}

func (h *testHarness) countEvents(t *testing.T, typ journal.EventType) int {
	t.Helper()
	n := 0
	for _, ev := range h.journalEvents(t) {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func (h *testHarness) provider(t *testing.T) tools.ToolProvider {
	t.Helper()
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func (h *testHarness) call(t *testing.T, name, args string) (json.RawMessage, error) {
	t.Helper()
	return h.provider(t).Execute(context.Background(), name, json.RawMessage(args))
}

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
