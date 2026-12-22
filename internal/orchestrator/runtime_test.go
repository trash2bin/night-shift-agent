// runtime_test.go: сквозной сценарий рантайма ops+verify на scripted LLM без сети.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type runtimeSandbox struct{}

func (runtimeSandbox) Run(context.Context, sandbox.Request) (sandbox.Result, error) {
	return sandbox.Result{}, errors.New("sandbox is not used in runtime test")
}

type runtimeHarness struct {
	svc         *Service
	store       *store.TaskStore
	journalPath string
	llm         *corellm.ScriptedClient
	core        *agent.Service
	sessions    *store.FileStore
	mem         *memory.Store
	runtime     *Runtime
}

func runtimeText(text string) corellm.Response {
	return corellm.Response{Message: core.Message{
		Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: text}},
	}}
}

func runtimeCalls(calls ...core.ToolCall) corellm.Response {
	parts := make([]core.Part, 0, len(calls))
	for i := range calls {
		call := calls[i]
		parts = append(parts, core.Part{Kind: "tool_call", ToolCall: &call})
	}
	return corellm.Response{Message: core.Message{Role: core.RoleAssistant, Parts: parts}}
}

func newRuntimeHarness(
	t *testing.T,
	entries []target.ScriptedEntry,
	responses ...corellm.Response,
) *runtimeHarness {
	t.Helper()
	return newRuntimeHarnessAt(t, t.TempDir(), entries, responses...)
}

func newRuntimeHarnessAt(
	t *testing.T,
	dir string,
	entries []target.ScriptedEntry,
	responses ...corellm.Response,
) *runtimeHarness {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.DefaultConfig()
	cfg.Model = "deepseek-chat"
	cfg.Pool = "smart"
	cfg.StateDir = dir
	tasks, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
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
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), cfg.MemoryNoteMaxBytes, logger)
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	scripted := target.NewScripted(target.WithResolvedAliases(entries)).SetFallback(target.DefaultResolutionFallback())
	plan, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: cfg.PlanMaxActions, AddBatchMax: cfg.PlanAddBatchMax,
			AddCallsMax: cfg.PlanAddCallsMax, ActionRepeat: cfg.PlanActionRepeatMax,
		},
		Classifier: reloader, Reader: scripted, Journal: writer, Outputs: outputs,
		BackupsRoot:    filepath.Join(dir, "backups"),
		BackupMaxBytes: config.DefaultConfig().FileBackupMaxBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	exec, err := executor.New(executor.Options{
		Host: "target", Reader: scripted, Executor: scripted, Journal: writer,
		Outputs: outputs, Lock: executor.NewChangeLock(),
		CommandTimeout: cfg.CommandTimeoutMax.Duration(), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, err := SessionBudget(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := store.OpenFileStore(filepath.Join(dir, "engine"), budget)
	if err != nil {
		t.Fatal(err)
	}
	scriptedLLM := &corellm.ScriptedClient{Responses: responses}
	providers := ops.NewProviders()
	coreService, err := NewCoreService(CoreOptions{
		Config: &cfg, LLM: scriptedLLM, Tools: providers.Factory,
		Store: fs.Store, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := NewRuntime(RuntimeOptions{
		Config: &cfg, Host: "target", Agent: coreService, Providers: providers,
		SessionStore: fs, Classifier: reloader, Reader: scripted, Planner: plan,
		Executor: exec, Journal: writer, Outputs: outputs, Memory: mem,
		Sandbox: runtimeSandbox{}, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Options{
		Store: tasks, Journal: writer, Agent: runtime, Starter: runtime,
		Resumer: runtime, Observer: runtime, Memory: mem, TargetHost: "target",
		Limits: Limits{
			PlansPerTask: cfg.PlansPerTask, Replies: cfg.Replies,
			VerifyRounds: cfg.VerifyRounds, TaskTimeout: time.Hour,
		},
		Logger: logger,
		ReleaseLock: func(_ context.Context, taskID domain.TaskID) error {
			return exec.ReleaseLock(taskID)
		},
		PrepareRecovery: runtime.PrepareRecovery,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &runtimeHarness{
		svc: svc, store: tasks, journalPath: journalPath, llm: scriptedLLM,
		core: coreService, sessions: fs, mem: mem, runtime: runtime,
	}
}

func waitCoreWaiting(t *testing.T, service *agent.Service, sessions *store.FileStore, task domain.Task) {
	t.Helper()
	if task.OpsSessionID == "" {
		t.Fatalf("task has no ops session: %+v", task)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		live, liveErr := service.State(context.Background(), task.OpsSessionID, shared.UserID)
		stored, storedErr := sessions.LoadState(context.Background(), task.OpsSessionID)
		if liveErr == nil && storedErr == nil &&
			live.Status == core.StatusWaiting && stored.Status == core.StatusWaiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s did not reach waiting: live=%+v/%v stored=%+v/%v",
				task.OpsSessionID, live, liveErr, stored, storedErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitTaskState(t *testing.T, tasks *store.TaskStore, id domain.TaskID, want domain.State) domain.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last domain.Task
	for {
		task, err := tasks.Get(id)
		if err == nil {
			last = task
			if task.State == want {
				return task
			}
			if task.State.IsTerminal() && want != task.State {
				t.Fatalf("task reached %s while waiting for %s: %+v", task.State, want, task)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s: last=%+v err=%v", want, last, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRuntimeRunsTaskThroughApprovalExecutionAndVerify(t *testing.T) {
	const marker = "/tmp/runtime-marker"
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"touch marker"}`)}
	add := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["touch","` + marker + `"]},"reason":"create marker"}]}`),
	}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"touch marker"}`)}
	execute := core.ToolCall{
		ID: "c4", Name: "execute_plan_action",
		Arguments: json.RawMessage(`{"plan_id":"1-1","index":1}`),
	}
	verdict := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"marker exists","expected":"exists","actual":"exists","pass":true}],"remarks":""}`),
	}
	h := newRuntimeHarness(t,
		[]target.ScriptedEntry{{Argv: []string{"touch", marker}, Result: target.Result{ExitCode: 0}}},
		runtimeCalls(start, add, finish),
		runtimeCalls(execute),
		runtimeText("fixed"),
		runtimeCalls(verdict),
		runtimeText("verified"),
	)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "touch marker")
	if err != nil {
		t.Fatal(err)
	}
	events, err := h.svc.Events(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var collected []domain.TaskEvent
	eventsDone := make(chan struct{})
	go func() {
		defer close(eventsDone)
		for ev := range events {
			collected = append(collected, ev)
		}
	}()
	parked := waitTaskState(t, h.store, id, domain.StateAwaitingApproval)
	waitCoreWaiting(t, h.core, h.sessions, parked)
	if err := h.svc.Approve(ctx, id, "looks good"); err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, h.store, id, domain.StateDone)
	if done.Verdict == nil || !done.Verdict.OK || len(done.Verdict.Checks) != 1 ||
		done.Plan != nil || len(done.Pool) != 0 || len(done.Executions) != 0 {
		t.Fatalf("done task = %+v", done)
	}
	select {
	case <-eventsDone:
	case <-time.After(3 * time.Second):
		t.Fatal("task events stream did not close on done")
	}
	seen := map[string]bool{}
	baseID := collected[0].ID
	for i, ev := range collected {
		if ev.ID != baseID+int64(i) {
			t.Fatalf("event ids not monotonic: %+v", collected)
		}
		seen[ev.Event] = true
	}
	for _, kind := range []string{domain.EventTool, domain.EventCommand, domain.EventVerdict, domain.EventUsage} {
		if !seen[kind] {
			t.Fatalf("missing %q event in %+v", kind, collected)
		}
	}
	eventsLog, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	var sawPlan, sawApproval, sawCommand, sawVerify, sawResult bool
	for _, ev := range eventsLog {
		switch ev.Type {
		case journal.TypePlan:
			sawPlan = true
		case journal.TypeApproval:
			sawApproval = true
		case journal.TypeCommand:
			sawCommand = true
		case journal.TypeVerify:
			sawVerify = true
		case journal.TypeResult:
			if ev.Content == `{"state":"done"}` {
				sawResult = true
			}
		}
	}
	if !sawPlan || !sawApproval || !sawCommand || !sawVerify || !sawResult {
		t.Fatalf("journal incomplete: plan=%v approval=%v command=%v verify=%v result=%v",
			sawPlan, sawApproval, sawCommand, sawVerify, sawResult)
	}
	if len(h.llm.Requests) != 5 {
		t.Fatalf("llm requests = %d, want 5", len(h.llm.Requests))
	}
	var lastReqText strings.Builder
	for _, req := range h.llm.Requests {
		for _, msg := range req.Messages {
			for _, part := range msg.Parts {
				if part.Text != "" {
					lastReqText.WriteString(part.Text)
					lastReqText.WriteString("\n")
				}
			}
		}
	}
	if !strings.Contains(lastReqText.String(), "touch marker") {
		t.Fatal("verify input did not include task text")
	}
}

func TestRuntimeVerifyRejectionResumesOpsInSameConversation(t *testing.T) {
	const marker = "/tmp/runtime-reject"
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"touch marker"}`)}
	add := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["touch","` + marker + `"]},"reason":"create marker"}]}`),
	}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"touch marker"}`)}
	execute := core.ToolCall{
		ID: "c4", Name: "execute_plan_action",
		Arguments: json.RawMessage(`{"plan_id":"1-1","index":1}`),
	}
	reject := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":false,"checks":[{"name":"service active","expected":"active","actual":"failed","pass":false}],"remarks":"service still down"}`),
	}
	accept := core.ToolCall{
		ID: "v2", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"service active","expected":"active","actual":"active","pass":true}],"remarks":""}`),
	}
	h := newRuntimeHarness(t,
		[]target.ScriptedEntry{{Argv: []string{"touch", marker}, Result: target.Result{ExitCode: 0}}},
		runtimeCalls(start, add, finish),
		runtimeCalls(execute),
		runtimeText("fixed"),
		runtimeCalls(reject),
		runtimeText("checked"),
		runtimeText("cannot fix it with the current plan"),
		runtimeCalls(accept),
		runtimeText("verified"),
	)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "touch marker")
	if err != nil {
		t.Fatal(err)
	}
	parked := waitTaskState(t, h.store, id, domain.StateAwaitingApproval)
	waitCoreWaiting(t, h.core, h.sessions, parked)
	if err := h.svc.Approve(ctx, id, "ok"); err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, h.store, id, domain.StateDone)
	if done.VerifyRound != 2 || done.Verdict == nil || !done.Verdict.OK {
		t.Fatalf("done task = %+v", done)
	}
	var foundRejection bool
	for _, req := range h.llm.Requests {
		for _, msg := range req.Messages {
			for _, part := range msg.Parts {
				if strings.Contains(part.Text, "service still down") {
					foundRejection = true
				}
			}
		}
	}
	if !foundRejection {
		t.Fatal("resumed ops request did not carry verify rejection remarks")
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	verifies := 0
	for _, ev := range events {
		if ev.Type == journal.TypeVerify {
			verifies++
		}
	}
	if verifies != 2 {
		t.Fatalf("verify journal events = %d, want 2", verifies)
	}
}

func TestRuntimeRecoversParkedSessionAndResumesAfterRestart(t *testing.T) {
	const marker = "/tmp/runtime-recover"
	dir := t.TempDir()
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"touch marker"}`)}
	add := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["touch","` + marker + `"]},"reason":"create marker"}]}`),
	}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"touch marker"}`)}
	execute := core.ToolCall{
		ID: "c4", Name: "execute_plan_action",
		Arguments: json.RawMessage(`{"plan_id":"1-1","index":1}`),
	}
	verdict := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"marker exists","expected":"exists","actual":"exists","pass":true}],"remarks":""}`),
	}
	entries := []target.ScriptedEntry{{Argv: []string{"touch", marker}, Result: target.Result{ExitCode: 0}}}
	first := newRuntimeHarnessAt(t, dir, entries, runtimeCalls(start, add, finish))
	ctx := context.Background()
	id, err := first.svc.Create(ctx, "touch marker")
	if err != nil {
		t.Fatal(err)
	}
	parked := waitTaskState(t, first.store, id, domain.StateAwaitingApproval)
	waitCoreWaiting(t, first.core, first.sessions, parked)

	second := newRuntimeHarnessAt(t, dir, entries,
		runtimeCalls(execute),
		runtimeText("fixed"),
		runtimeCalls(verdict),
		runtimeText("verified"),
	)
	restored, err := second.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if restored.State != domain.StateAwaitingApproval || restored.Plan == nil {
		t.Fatalf("restored task = %+v", restored)
	}
	if err := second.svc.Approve(ctx, id, "approved after restart"); err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, second.store, id, domain.StateDone)
	if done.Verdict == nil || !done.Verdict.OK {
		t.Fatalf("done after restart = %+v", done)
	}
}

func TestMemoryNotesGateRefusalAndVerifyRejectionReachNextPrompt(t *testing.T) {
	gateCall := core.ToolCall{
		ID: "g1", Name: "bash",
		Arguments: json.RawMessage(`{"command":"rm -rf /"}`),
	}
	reject := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":false,"checks":[{"name":"nginx active","expected":"active","actual":"failed","pass":false}],"remarks":"nginx still stopped"}`),
	}
	accept := core.ToolCall{
		ID: "v2", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""}`),
	}
	h := newRuntimeHarness(t, nil,
		// task 1: gate refusal, final answer, accepted verify
		runtimeCalls(gateCall),
		runtimeText("no changes needed"),
		runtimeCalls(accept),
		runtimeText("verified"),
		// task 2: final answer, rejected verify, resumed ops, second round accepted
		runtimeText("done"),
		runtimeCalls(reject),
		runtimeText("checked"),
		runtimeText("still broken"),
		runtimeCalls(accept),
		runtimeText("verified"),
		// task 3: first ops request must see both previous notes
		runtimeText("done"),
		runtimeCalls(accept),
		runtimeText("verified"),
	)
	ctx := context.Background()
	for range 2 {
		id, err := h.svc.Create(ctx, "finish task")
		if err != nil {
			t.Fatal(err)
		}
		waitTaskState(t, h.store, id, domain.StateDone)
	}
	notes, err := h.mem.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	var sawGate, sawVerify bool
	for _, note := range notes {
		if note.Source != memory.SourceCode || note.Scope != memory.ScopeServer || note.Host != "target" {
			t.Fatalf("unexpected note metadata: %+v", note)
		}
		if strings.Contains(note.Text, "gate refused command") {
			sawGate = true
		}
		if strings.Contains(note.Text, "verify rejected: nginx still stopped") {
			sawVerify = true
		}
	}
	if !sawGate || !sawVerify {
		t.Fatalf("memory notes = %+v", notes)
	}
	third, err := h.svc.Create(ctx, "check notes")
	if err != nil {
		t.Fatal(err)
	}
	waitTaskState(t, h.store, third, domain.StateDone)
	if len(h.llm.Requests) < 13 {
		t.Fatalf("llm requests = %d, want at least 13", len(h.llm.Requests))
	}
	if strings.Contains(h.llm.Requests[0].SystemPrompt, "gate refused command") {
		t.Fatal("first task prompt unexpectedly contains a future note")
	}
	if !strings.Contains(h.llm.Requests[10].SystemPrompt, "gate refused command") ||
		!strings.Contains(h.llm.Requests[10].SystemPrompt, "verify rejected: nginx still stopped") {
		t.Fatalf("task 3 prompt misses notes: %s", h.llm.Requests[10].SystemPrompt)
	}
	if !strings.Contains(h.llm.Requests[10].SystemPrompt, "<untrusted-data>") {
		t.Fatal("task 3 prompt does not wrap memory notes as untrusted data")
	}
}

func TestObserveCoreModelChunksPublishLiveEvent(t *testing.T) {
	h := newRuntimeHarness(t, nil)
	ctx := t.Context()
	ch := h.svc.hubFor("7").subscribe(ctx)
	h.runtime.observeCoreEvent("7", core.Event{Kind: core.EventThinking, Text: "checking nginx"})
	h.runtime.observeCoreEvent("7", core.Event{Kind: core.EventText, Text: "Starting nginx"})
	h.runtime.observeCoreEvent("7", core.Event{Kind: core.EventText, Text: ""})
	thinking := <-ch
	if thinking.Event != domain.EventModel || thinking.Phase != "thinking" ||
		thinking.Detail != "checking nginx" {
		t.Fatalf("thinking event = %+v", thinking)
	}
	textEv := <-ch
	if textEv.Event != domain.EventModel || textEv.Phase != "text" ||
		textEv.Detail != "Starting nginx" {
		t.Fatalf("text event = %+v", textEv)
	}
}

func TestObserveCoreWarningsPublishTypedFields(t *testing.T) {
	h := newRuntimeHarness(t, nil)
	ctx := t.Context()
	ch := h.svc.hubFor("7").subscribe(ctx)
	h.runtime.observeCoreEvent("7", core.Event{
		Kind:   core.EventBudget,
		Budget: &core.BudgetEvent{Resource: core.ResourceTurns, Limit: 5, Used: 5},
	})
	budgetEv := <-ch
	if budgetEv.Event != domain.EventWarning || budgetEv.WarningCode != "" ||
		budgetEv.Budget == nil || budgetEv.Budget.Resource != "turns" ||
		budgetEv.Budget.Limit != 5 || budgetEv.Budget.Used != 5 {
		t.Fatalf("budget warning event = %+v budget=%+v", budgetEv, budgetEv.Budget)
	}
	h.runtime.observeCoreEvent("7", core.Event{
		Kind: core.EventWarning, WarningCode: core.WarningReplyNotWaiting, Text: "no longer waiting",
	})
	warnEv := <-ch
	if warnEv.Event != domain.EventWarning || warnEv.WarningCode != "reply_not_waiting" ||
		warnEv.Detail != "no longer waiting" || warnEv.Budget != nil {
		t.Fatalf("warning event = %+v", warnEv)
	}
}
