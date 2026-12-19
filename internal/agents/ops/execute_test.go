// execute_test.go: execute_plan_action: одобрение, хэш, пул, счётчик, эхо и журнал.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func preparePlan(t *testing.T, h *testHarness, actions string) domain.Task {
	t.Helper()
	if _, err := h.call(t, "start_plan", `{"title":"change"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":`+actions+`}`); err != nil {
		t.Fatal(err)
	}
	_, err := h.call(t, "finish_plan", `{"summary":"change"}`)
	if err == nil {
		t.Fatal("finish_plan did not park")
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Plan == nil {
		t.Fatalf("finish_plan did not save plan: %v", err)
	}
	return task
}

func approveTask(t *testing.T, h *testHarness, task domain.Task, reset bool) domain.Task {
	t.Helper()
	task.Decision = &domain.Decision{
		PlanID:   task.Plan.ID,
		PlanHash: task.Plan.PlanHash,
		Decision: domain.DecisionApprove,
		Note:     "approved",
	}
	if err := executor.ApprovePlan(&task, reset); err != nil {
		t.Fatal(err)
	}
	next, ok := domain.NextState(task.State, domain.EventApprove)
	if !ok {
		t.Fatalf("cannot approve from state %s", task.State)
	}
	task.State = next
	if err := h.repo.Save(task); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestExecutePlanActionSuccessEchoAndCounters(t *testing.T) {
	entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{Stdout: []byte("done\n")}}
	h := newHarness(t, entry)
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]},"reason":"make marker"}]`)
	approveTask(t, h, task, false)
	out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err != nil {
		t.Fatal(err)
	}
	var res executor.ExecutionResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.PlanID != "7-1" || res.Index != 1 || res.Kind != "command" ||
		res.Action.Command == nil || strings.Join(res.Action.Command.Argv, " ") != "touch /tmp/x" ||
		res.Action.Reason != "make marker" || res.Action.Repeat != 1 {
		t.Fatalf("result echo = %+v", res)
	}
	if res.ExitCode != 0 || res.Stdout != "done\n" || res.Truncated || res.TimedOut ||
		res.ExecutionsUsed != 1 || res.ExecutionsLimit != 1 {
		t.Fatalf("result = %+v", res)
	}
	task, err = h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.State != domain.StateExecuting || len(task.Pool) != 1 || task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("task after execution = %+v", task)
	}
	events := h.journalEvents(t)
	commandEvents := 0
	for _, ev := range events {
		if ev.Type == "command" {
			commandEvents++
			if ev.Content != "touch /tmp/x" || ev.ExitCode == nil || *ev.ExitCode != 0 || ev.Actor != "ops" {
				t.Fatalf("command event = %+v", ev)
			}
		}
	}
	if commandEvents != 1 {
		t.Fatalf("journal command events = %d, want 1; events=%+v", commandEvents, events)
	}
	_, err = h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err == nil || !strings.HasPrefix(err.Error(), "action_exhausted:") {
		t.Fatalf("second execution = %v", err)
	}
	if got := len(h.scripted.Calls()); got != 1 {
		t.Fatalf("target calls = %d, want 1", got)
	}
}

func TestExecutePlanActionRefusals(t *testing.T) {
	t.Run("not approved", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
		h := newHarness(t, entry)
		preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_not_approved:") {
			t.Fatalf("not approved error = %v", err)
		}
		if len(h.scripted.Calls()) != 0 || h.countEvents(t, "command") != 0 {
			t.Fatal("unapproved action executed or journaled")
		}
	})
	t.Run("foreign task plan", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
		approveTask(t, h, task, false)
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"8-1","index":1}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_not_approved:") {
			t.Fatalf("foreign plan error = %v", err)
		}
		if len(h.scripted.Calls()) != 0 || h.countEvents(t, "command") != 0 {
			t.Fatal("foreign plan executed")
		}
	})
	t.Run("unknown action", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
		approveTask(t, h, task, false)
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":2}`)
		if err == nil || !strings.HasPrefix(err.Error(), "unknown_action:") {
			t.Fatalf("unknown action error = %v", err)
		}
		if len(h.scripted.Calls()) != 0 || h.countEvents(t, "command") != 0 {
			t.Fatal("unknown action executed")
		}
	})
	t.Run("plan stale hash", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
		task = approveTask(t, h, task, false)
		task.Plan.Actions[0].Command.Argv[1] = "/tmp/changed"
		if err := h.repo.Save(task); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_stale:") {
			t.Fatalf("stale error = %v", err)
		}
		if len(h.scripted.Calls()) != 0 || h.countEvents(t, "command") != 0 {
			t.Fatal("stale plan executed")
		}
	})
	t.Run("schema rejects extra field", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1,"command":"id"}`); err == nil {
			t.Fatal("extra command field accepted")
		}
	})
}

func TestMultipleExecuteCallsInOneTurnRunInOrder(t *testing.T) {
	entries := []target.ScriptedEntry{
		{Argv: []string{"touch", "/tmp/a"}, Result: target.Result{}},
		{Argv: []string{"touch", "/tmp/b"}, Result: target.Result{}},
	}
	h := newHarness(t, entries...)
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/a"]}},{"kind":"command","command":{"argv":["touch","/tmp/b"]}}]`)
	approveTask(t, h, task, false)
	first := core.ToolCall{ID: "c1", Name: "execute_plan_action", Arguments: json.RawMessage(`{"plan_id":"7-1","index":1}`)}
	second := core.ToolCall{ID: "c2", Name: "execute_plan_action", Arguments: json.RawMessage(`{"plan_id":"7-1","index":2}`)}
	eh := newEngineHarness(t, h, callsResponse(first, second), textResponse("all done"))
	request, err := BuildStartRequest(SessionConfig{
		Text: "upgrade", SystemPrompt: "ops", Tools: h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := eh.service.Start(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, session.Events)
	if len(events) == 0 || events[len(events)-1].Kind != core.EventCompleted {
		t.Fatalf("session events = %+v", events)
	}
	var commands []string
	for _, ev := range h.journalEvents(t) {
		if ev.Type == "command" {
			commands = append(commands, ev.Content)
		}
	}
	if len(commands) != 2 || commands[0] != "touch /tmp/a" || commands[1] != "touch /tmp/b" {
		t.Fatalf("command order = %v, want [touch /tmp/a touch /tmp/b]", commands)
	}
	task, err = h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Pool) != 2 || task.Pool[0].ExecutionsUsed != 1 || task.Pool[1].ExecutionsUsed != 1 {
		t.Fatalf("pool after two calls = %+v", task.Pool)
	}
}

type failOnceRepo struct {
	inner    *testRepo
	failNext bool
	skips    int
	mu       sync.Mutex
}

func (r *failOnceRepo) Get(id domain.TaskID) (domain.Task, error) { return r.inner.Get(id) }

func (r *failOnceRepo) Save(task domain.Task) error {
	r.mu.Lock()
	if r.skips > 0 {
		r.skips--
		r.mu.Unlock()
		return r.inner.Save(task)
	}
	if r.failNext {
		r.failNext = false
		r.mu.Unlock()
		return errors.New("injected save failure")
	}
	r.mu.Unlock()
	return r.inner.Save(task)
}

func TestExecutePlanActionSaveFailureDoesNotAllowRepeatOverrun(t *testing.T) {
	entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
	h := newHarness(t, entry)
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
	approveTask(t, h, task, false)
	wrapped := &failOnceRepo{inner: h.repo, failNext: true, skips: 1}
	h.coord.mu.Lock()
	h.coord.repo = wrapped
	h.coord.mu.Unlock()
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err == nil || !strings.Contains(err.Error(), "execute_plan_action failed") {
		t.Fatalf("first execute save failure = %v", err)
	}
	_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err == nil || !strings.HasPrefix(err.Error(), "action_exhausted:") {
		t.Fatalf("retry after save failure = %v, want action_exhausted", err)
	}
	if got := len(h.scripted.Calls()); got != 1 {
		t.Fatalf("target calls = %d, want 1", got)
	}
}

// blockingExecutor ждёт отмены контекста исполнения и сообщает о ней тесту.
type blockingExecutor struct {
	started  chan struct{}
	canceled chan error
	once     sync.Once
}

func (b *blockingExecutor) Exec(ctx context.Context, _ target.Command) (target.Result, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	err := ctx.Err()
	select {
	case b.canceled <- err:
	default:
	}
	return target.Result{}, err
}

func TestExecutePlanActionStopsOnTaskCancel(t *testing.T) {
	blocker := &blockingExecutor{started: make(chan struct{}), canceled: make(chan error, 1)}
	entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
	h := newHarnessWith(t, harnessOptions{
		entries: []target.ScriptedEntry{entry},
		exec:    blocker,
	})
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
	approveTask(t, h, task, false)
	done := make(chan error, 1)
	go func() {
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		done <- err
	}()
	select {
	case <-blocker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("action did not start")
	}
	if err := h.coord.Fail(context.Background(), domain.FailureSessionLost); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-blocker.canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("execution context canceled with %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("action context was not canceled on task failure")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("execute_plan_action did not return after cancellation")
	}
}

func TestExecutePlanActionStoresDigestFactInTask(t *testing.T) {
	long := strings.Repeat("line\n", 2000)
	entry := target.ScriptedEntry{
		Argv:   []string{"touch", "/tmp/x"},
		Result: target.Result{Stdout: []byte(long), Stderr: []byte("boom")},
	}
	h := newHarness(t, entry)
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]},"reason":"make marker"}]`)
	approveTask(t, h, task, false)
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err != nil {
		t.Fatal(err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Executions) != 1 {
		t.Fatalf("executions = %d", len(task.Executions))
	}
	fact := task.Executions[0]
	if fact.PlanID != "7-1" || fact.Index != 1 || fact.Kind != domain.ActionKindCommand ||
		fact.Command == nil || strings.Join(fact.Command.Argv, " ") != "touch /tmp/x" ||
		fact.Reason != "make marker" || fact.Repeat != 1 ||
		fact.ExitCode != 0 || fact.Stderr != "boom" || !fact.Truncated ||
		fact.ExecutionsUsed != 1 || fact.ExecutionsLimit != 1 {
		t.Fatalf("fact = %+v", fact)
	}
	if len(fact.Stdout) > 2100 || !strings.HasSuffix(fact.Stdout, "…") ||
		!strings.Contains(fact.Stdout, "line\n") {
		t.Fatalf("fact stdout digest len=%d suffix=%q", len(fact.Stdout), fact.Stdout[len(fact.Stdout)-5:])
	}
}

func TestExecutePlanActionRefusalDoesNotAddFact(t *testing.T) {
	entry := target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}}
	h := newHarness(t, entry)
	preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err == nil {
		t.Fatal("unapproved action executed")
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Executions) != 0 {
		t.Fatalf("executions after refusal = %+v", task.Executions)
	}
}

func TestExecuteFileWriteFailureDoesNotTrackWrittenPath(t *testing.T) {
	const filePath = "/tmp/failed-write"
	h := newHarness(t,
		target.ScriptedEntry{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{ExitCode: 1, Stderr: []byte("stat: cannot stat '" + filePath + "': No such file or directory\n")}},
		target.ScriptedEntry{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
		target.ScriptedEntry{Argv: []string{"readlink", "-f", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte(filePath + "\n")}},
		target.ScriptedEntry{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", filePath}, Result: target.Result{ExitCode: 1, Stderr: []byte("disk full\n")}},
	)
	task := preparePlan(t, h, `[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x=1\n"}}]`)
	approveTask(t, h, task, false)
	out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err != nil {
		t.Fatal(err)
	}
	var res executor.ExecutionResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 1 || res.Kind != domain.ActionKindFileWrite {
		t.Fatalf("failed file_write result = %+v", res)
	}
	task, err = h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.WrittenPaths) != 0 {
		t.Fatalf("written paths after failed file_write = %v, want empty", task.WrittenPaths)
	}
	if len(task.Executions) != 1 || task.Executions[0].ExitCode != 1 || task.Executions[0].File == nil {
		t.Fatalf("executions after failed file_write = %+v", task.Executions)
	}
}

func TestAppendUniquePathDeduplicates(t *testing.T) {
	got := appendUniquePath(nil, "/tmp/a")
	got = appendUniquePath(got, "/tmp/b")
	got = appendUniquePath(got, "/tmp/a")
	if len(got) != 2 || got[0] != "/tmp/a" || got[1] != "/tmp/b" {
		t.Fatalf("paths = %v", got)
	}
}

func TestExecuteScriptActionEchoCountersAndJournal(t *testing.T) {
	const content = "set -eu\necho script-ok\n"
	h := newHarness(t,
		target.ScriptedEntry{Argv: []string{"command", "-v", "bash"}, Result: target.Result{ExitCode: 0, Stdout: []byte("/usr/bin/bash\n")}},
		target.ScriptedEntry{Argv: []string{"bash", "-s"}, Result: target.Result{ExitCode: 0, Stdout: []byte("script-ok\n")}},
	)
	task := preparePlan(t, h, `[{"kind":"script","script":{"interpreter":"bash","content":"set -eu\necho script-ok\n"},"reason":"probe","repeat":2}]`)
	approveTask(t, h, task, false)
	out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err != nil {
		t.Fatal(err)
	}
	var res executor.ExecutionResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.Kind != domain.ActionKindScript || res.Action.Script == nil ||
		res.Action.Script.Interpreter != "bash" || res.Action.Script.Size != len(content) ||
		res.ExitCode != 0 || res.Stdout != "script-ok\n" || res.ExecutionsUsed != 1 || res.ExecutionsLimit != 2 {
		t.Fatalf("script execution result = %+v", res)
	}
	events := h.journalEvents(t)
	var scriptEvent *journal.Event
	for i := range events {
		if events[i].Type == "command" && strings.HasPrefix(events[i].Content, "script bash sha256=") {
			scriptEvent = &events[i]
		}
	}
	if scriptEvent == nil || scriptEvent.Actor != "ops" || scriptEvent.ExitCode == nil || *scriptEvent.ExitCode != 0 ||
		scriptEvent.OutputFile == "" {
		t.Fatalf("script journal event missing: %+v", events)
	}
	var sawStdin bool
	for _, call := range h.scripted.Calls() {
		if call.Argv[0] == "bash" && call.Argv[1] == "-s" {
			sawStdin = string(call.Stdin) == content
		}
	}
	if !sawStdin {
		t.Fatal("script content was not passed via stdin")
	}
}

func TestExecuteFileWriteTracksWrittenPathAndRejectsCommand(t *testing.T) {
	const filePath = "/tmp/created-by-agent"
	h := newHarness(t,
		target.ScriptedEntry{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{ExitCode: 1, Stderr: []byte("stat: cannot stat '/tmp/created-by-agent': No such file or directory\n")}},
		target.ScriptedEntry{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
		target.ScriptedEntry{Argv: []string{"readlink", "-f", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte(filePath + "\n")}},
		target.ScriptedEntry{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", filePath}, Result: target.Result{ExitCode: 0}},
	)
	task := preparePlan(t, h, `[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x=1\n"}}]`)
	approveTask(t, h, task, false)
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err != nil {
		t.Fatal(err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.WrittenPaths) != 1 || task.WrittenPaths[0] != filePath {
		t.Fatalf("written paths = %v, want [%s]", task.WrittenPaths, filePath)
	}
	beforeCalls := len(h.scripted.Calls())
	if _, err := h.call(t, "start_plan", `{"title":"follow-up"}`); err != nil {
		t.Fatal(err)
	}
	_, err = h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["`+filePath+`"]}}]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("command on written path = %v, want script_action_required", err)
	}
	if got := len(h.scripted.Calls()); got != beforeCalls {
		t.Fatalf("written path check touched target: calls %d -> %d", beforeCalls, got)
	}
	task, err = h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
		t.Fatalf("draft after written path refusal = %+v", task.Draft)
	}
}
