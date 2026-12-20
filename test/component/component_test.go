//go:build component

// component_test.go: компонентные тесты слоя 2 с настоящим SSH и без модели (сборка с тегом component).
package component_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const componentHost = "component-target"

type noopSandbox struct{}

func (noopSandbox) Run(context.Context, sandbox.Request) (sandbox.Result, error) {
	return sandbox.Result{}, errors.New("sandbox is not used in component tests")
}

type memSessionStore struct{}

func (memSessionStore) CommitTurn(context.Context, core.SessionState, []core.Message) error {
	return nil
}

func (memSessionStore) LoadState(context.Context, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}

func (memSessionStore) LoadHistory(context.Context, string) ([]core.Message, error) {
	return nil, nil
}

func (memSessionStore) LoadContext(context.Context, string) ([]core.Message, error) {
	return nil, nil
}

type verifyCoordinator struct {
	task domain.Task
}

func (c verifyCoordinator) Snapshot(context.Context) (domain.Task, error) {
	return c.task, nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func openSSH(t *testing.T, dir string) *target.SSH {
	t.Helper()
	addr := strings.TrimSpace(os.Getenv("COMPONENT_SSH_ADDR"))
	if addr == "" {
		t.Skip("COMPONENT_SSH_ADDR is not set; use test/component/run.sh")
	}
	user := strings.TrimSpace(os.Getenv("COMPONENT_SSH_USER"))
	if user == "" {
		user = "ops"
	}
	key := strings.TrimSpace(os.Getenv("COMPONENT_SSH_KEY"))
	if key == "" {
		t.Fatal("COMPONENT_SSH_KEY is required")
	}
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := target.NewSSH(target.SSHOptions{
		Host:      componentHost,
		Addr:      addr,
		User:      user,
		KeyPath:   key,
		OutputCap: 262144,
		Pinner:    mem,
		Logger:    discardLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return ssh
}

func writeRemote(t *testing.T, ctx context.Context, ssh *target.SSH, path string, data []byte) {
	t.Helper()
	res, err := ssh.Exec(ctx, target.Command{
		Argv:  []string{"/bin/bash", "-c", `cat > "$1"`, "_", path},
		Stdin: data,
	})
	if err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("write %s exit=%d stderr=%s", path, res.ExitCode, res.Stderr)
	}
}

func readRemote(t *testing.T, ctx context.Context, ssh *target.SSH, path string) []byte {
	t.Helper()
	res, err := ssh.Read(ctx, target.Command{Argv: []string{"cat", "--", path}})
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("read %s exit=%d stderr=%s", path, res.ExitCode, res.Stderr)
	}
	return res.Stdout
}

func cleanupRemote(t *testing.T, ssh *target.SSH, path string) {
	t.Cleanup(func() {
		_, _ = ssh.Exec(context.Background(), target.Command{Argv: []string{"rm", "-f", "--", path}})
	})
}

func TestComponentBackupChangeRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	remotePath := fmt.Sprintf("/tmp/component-backup-%d.txt", time.Now().UnixNano())
	original := []byte("original line 1\noriginal line 2\n")
	updated := []byte("changed line 1\nchanged line 2\n")
	writeRemote(t, ctx, ssh, remotePath, original)
	cleanupRemote(t, ssh, remotePath)

	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	logger := discardLogger()
	pl, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: 10, AddBatchMax: 10, AddCallsMax: 5, ActionRepeat: 3,
		},
		Classifier: reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		BackupsRoot: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := pl.StartDraft("component backup")
	addArgs, err := json.Marshal(map[string]any{
		"actions": []map[string]any{{
			"kind": "file_write",
			"file": map[string]string{
				"path":    remotePath,
				"content": string(updated),
			},
			"reason": "component update",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pl.AddActions(ctx, "1", &draft, nil, addArgs); err != nil {
		t.Fatal(err)
	}
	plan, err := pl.Finish(ctx, &draft, "1", 1, []byte(`{"summary":"component update"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Preview.Backup == "" {
		t.Fatalf("plan has no backup preview: %+v", plan.Actions)
	}
	backupPath := plan.Actions[0].Preview.Backup
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backupBytes, original) {
		t.Fatalf("backup bytes = %q, want %q", backupBytes, original)
	}
	journalEvents, err := journal.Read(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var sawBackup bool
	for _, event := range journalEvents {
		if event.Type == journal.TypeCommand && strings.HasPrefix(event.Content, "backup ") &&
			event.ExitCode != nil && *event.ExitCode == 0 {
			sawBackup = true
		}
	}
	if !sawBackup {
		t.Fatalf("journal has no successful backup event: %+v", journalEvents)
	}

	exec, err := executor.New(executor.Options{
		Host: componentHost, Reader: ssh, Executor: ssh, Journal: writer,
		Outputs: outputs, Lock: executor.NewChangeLock(),
		CommandTimeout: config.DefaultConfig().CommandTimeoutMax.Duration(), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{
		ID: "1", State: domain.StateExecuting, Plan: &plan,
		Decision: &domain.Decision{
			PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove,
		},
	}
	if err := executor.ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	res, err := exec.ExecuteAction(ctx, &task, plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("file_write exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}
	if got := readRemote(t, ctx, ssh, remotePath); !bytes.Equal(got, updated) {
		t.Fatalf("remote after change = %q, want %q", got, updated)
	}

	restored, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	writeRemote(t, ctx, ssh, remotePath, restored)
	if got := readRemote(t, ctx, ssh, remotePath); !bytes.Equal(got, original) {
		t.Fatalf("remote after restore = %q, want %q", got, original)
	}
}

func TestComponentVerifyToolsReadOnly(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	remotePath := fmt.Sprintf("/tmp/component-verify-%d.txt", time.Now().UnixNano())
	original := []byte("verify component fixture\n")
	writeRemote(t, ctx, ssh, remotePath, original)
	cleanupRemote(t, ssh, remotePath)

	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{ID: "1", State: domain.StateVerifying}
	toolbox, err := verify.NewToolbox(verify.Options{
		TaskID: "1", Host: componentHost,
		Coordinator:       verifyCoordinator{task: task},
		OpsConversationID: "conv-ops",
		Classifier:        reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		SessionStore: memSessionStore{}, Sandbox: noopSandbox{}, Memory: mem,
		Limits: verify.Limits{
			ScriptMaxLines: 120, ReadOutputCap: 262144, ScriptOutputCap: 262144,
			CommandTimeout:    config.DefaultConfig().CommandTimeout.Duration(),
			CommandTimeoutMax: config.DefaultConfig().CommandTimeoutMax.Duration(),
		},
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	defs, err := provider.Discover(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
		if def.Control {
			t.Fatalf("verify tool %s must not be control", def.Name)
		}
	}
	sort.Strings(names)
	if got, want := strings.Join(names, ","), "bash,read_ops_session,run_script,submit_verdict"; got != want {
		t.Fatalf("verify tools = %s, want %s", got, want)
	}
	if _, err := provider.Execute(ctx, "start_plan", json.RawMessage(`{}`)); err == nil {
		t.Fatal("ops control tool registered in verify provider")
	}

	raw, err := provider.Execute(ctx, "bash", json.RawMessage(
		fmt.Sprintf(`{"command":"cat -- %s"}`, remotePath)))
	if err != nil {
		t.Fatal(err)
	}
	var out verify.BashOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.Stdout != string(original) {
		t.Fatalf("verify read output = %+v", out)
	}
	events, err := journal.Read(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var executed []journal.Event
	preflights := 0
	for _, ev := range events {
		if ev.Actor != journal.ActorVerify || ev.Type != journal.TypeCommand ||
			ev.ExitCode == nil || *ev.ExitCode != 0 {
			t.Fatalf("verify read journal = %+v", events)
		}
		if isReadGuardPreflight(ev.Content) {
			preflights++
			continue
		}
		executed = append(executed, ev)
	}
	if preflights == 0 || len(executed) != 1 || executed[0].Content != "cat -- "+remotePath {
		t.Fatalf("verify read journal = %+v, want preflights and cat -- %s", events, remotePath)
	}

	mutating := fmt.Sprintf(`{"command":"sed -i 's/verify/changed/' %s"}`, remotePath)
	if _, err := provider.Execute(ctx, "bash", json.RawMessage(mutating)); err == nil {
		t.Fatal("verify bash allowed a mutating command")
	}
	if got := readRemote(t, ctx, ssh, remotePath); !bytes.Equal(got, original) {
		t.Fatalf("target changed by verify mutation: %q", got)
	}
	eventsAfter, err := journal.Read(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(eventsAfter) != len(events) {
		t.Fatalf("refused verify mutation was journaled: %+v", eventsAfter)
	}
}

type componentHarness struct {
	svc         *orchestrator.Service
	store       *store.TaskStore
	journalPath string
	llm         *corellm.ScriptedClient
	core        *agent.Service
	sessions    *store.FileStore
}

func componentText(text string) corellm.Response {
	return corellm.Response{Message: core.Message{
		Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: text}},
	}}
}

func componentCalls(calls ...core.ToolCall) corellm.Response {
	parts := make([]core.Part, 0, len(calls))
	for i := range calls {
		call := calls[i]
		parts = append(parts, core.Part{Kind: "tool_call", ToolCall: &call})
	}
	return corellm.Response{Message: core.Message{Role: core.RoleAssistant, Parts: parts}}
}

func newComponentHarness(
	t *testing.T,
	dir string,
	responses ...corellm.Response,
) *componentHarness {
	t.Helper()
	ssh := openSSH(t, dir)
	logger := discardLogger()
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
	pl, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: cfg.PlanMaxActions, AddBatchMax: cfg.PlanAddBatchMax,
			AddCallsMax: cfg.PlanAddCallsMax, ActionRepeat: cfg.PlanActionRepeatMax,
		},
		Classifier: reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		BackupsRoot: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatal(err)
	}
	lock := executor.NewChangeLock()
	exec, err := executor.New(executor.Options{
		Host: componentHost, Reader: ssh, Executor: ssh, Journal: writer,
		Outputs: outputs, Lock: lock,
		CommandTimeout: cfg.CommandTimeoutMax.Duration(), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, err := orchestrator.SessionBudget(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := store.OpenFileStore(filepath.Join(dir, "engine"), budget)
	if err != nil {
		t.Fatal(err)
	}
	scriptedLLM := &corellm.ScriptedClient{Responses: responses}
	providers := ops.NewProviders()
	coreService, err := orchestrator.NewCoreService(orchestrator.CoreOptions{
		Config: &cfg, LLM: scriptedLLM, Tools: providers.Factory,
		Store: fs.Store, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := orchestrator.NewRuntime(orchestrator.RuntimeOptions{
		Config: &cfg, Host: componentHost, Agent: coreService, Providers: providers,
		SessionStore: fs, Classifier: reloader, Reader: ssh, Planner: pl,
		Executor: exec, Journal: writer, Outputs: outputs, Memory: mem,
		Sandbox: noopSandbox{}, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := orchestrator.NewService(orchestrator.Options{
		Store: tasks, Journal: writer, Agent: runtime, Starter: runtime,
		Resumer: runtime, Observer: runtime, Memory: mem, TargetHost: componentHost,
		Limits: orchestrator.Limits{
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
	return &componentHarness{
		svc: svc, store: tasks, journalPath: journalPath, llm: scriptedLLM,
		core: coreService, sessions: fs,
	}
}

func waitTaskState(t *testing.T, tasks *store.TaskStore, id domain.TaskID, want domain.State) domain.Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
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

func waitCoreWaiting(t *testing.T, service *agent.Service, sessions *store.FileStore, task domain.Task) {
	t.Helper()
	if task.OpsSessionID == "" {
		t.Fatalf("task has no ops session: %+v", task)
	}
	deadline := time.Now().Add(10 * time.Second)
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

func TestComponentRestartAwaitingApproval(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	remotePath := fmt.Sprintf("/tmp/component-restart-%d.txt", time.Now().UnixNano())
	original := []byte("before approval\n")
	updated := []byte("after restart approval\n")
	writeRemote(t, ctx, ssh, remotePath, original)
	cleanupRemote(t, ssh, remotePath)

	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"update file"}`)}
	addArgs, err := json.Marshal(map[string]any{
		"actions": []map[string]any{{
			"kind": "file_write",
			"file": map[string]string{
				"path":    remotePath,
				"content": string(updated),
			},
			"reason": "component restart",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	add := core.ToolCall{ID: "c2", Name: "add_actions", Arguments: addArgs}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"update file"}`)}
	execute := core.ToolCall{
		ID: "c4", Name: "execute_plan_action",
		Arguments: json.RawMessage(`{"plan_id":"1-1","index":1}`),
	}
	verdict := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"file updated","expected":"updated","actual":"updated","pass":true}],"remarks":""}`),
	}

	first := newComponentHarness(t, dir, componentCalls(start, add, finish))
	id, err := first.svc.Create(ctx, "update file after service restart")
	if err != nil {
		t.Fatal(err)
	}
	parked := waitTaskState(t, first.store, id, domain.StateAwaitingApproval)
	waitCoreWaiting(t, first.core, first.sessions, parked)
	if got := readRemote(t, ctx, ssh, remotePath); !bytes.Equal(got, original) {
		t.Fatalf("target changed before approval: %q", got)
	}

	second := newComponentHarness(t, dir,
		componentCalls(execute),
		componentText("updated"),
		componentCalls(verdict),
		componentText("verified"),
	)
	restored, err := second.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if restored.State != domain.StateAwaitingApproval || restored.Plan == nil ||
		restored.Plan.PlanHash != parked.Plan.PlanHash || restored.Decision != nil {
		t.Fatalf("restored task = %+v", restored)
	}
	if err := second.svc.Approve(ctx, id, "approved after restart"); err != nil {
		t.Fatal(err)
	}
	done := waitTaskState(t, second.store, id, domain.StateDone)
	if done.Verdict == nil || !done.Verdict.OK {
		t.Fatalf("done task = %+v", done)
	}
	if got := readRemote(t, ctx, ssh, remotePath); !bytes.Equal(got, updated) {
		t.Fatalf("remote after approval = %q, want %q", got, updated)
	}
	events, err := journal.Read(first.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	var sawApproval, sawWrite, sawVerify, sawDone bool
	for _, event := range events {
		switch {
		case event.Type == journal.TypeApproval &&
			strings.Contains(event.Content, `"decision":"approve"`) &&
			strings.Contains(event.Content, "approved after restart"):
			sawApproval = true
		case event.Type == journal.TypeCommand && event.Actor == journal.ActorOps &&
			strings.HasPrefix(event.Content, "file_write ") &&
			event.ExitCode != nil && *event.ExitCode == 0:
			sawWrite = true
		case event.Type == journal.TypeVerify && event.Actor == journal.ActorVerify:
			sawVerify = true
		case event.Type == journal.TypeResult && event.Content == `{"state":"done"}`:
			sawDone = true
		}
	}
	if !sawApproval || !sawWrite || !sawVerify || !sawDone {
		t.Fatalf("journal missing restart flow events: approval=%v write=%v verify=%v done=%v",
			sawApproval, sawWrite, sawVerify, sawDone)
	}
}

func TestComponentScriptActionBashAndPython(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	logger := discardLogger()
	pl, err := planner.New(planner.Options{
		Limits:     planner.Limits{MaxActions: 10, AddBatchMax: 10, AddCallsMax: 5, ActionRepeat: 3},
		Classifier: reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		BackupsRoot: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := pl.StartDraft("component script")
	addArgs := json.RawMessage(`{"actions":[
		{"kind":"script","script":{"interpreter":"bash","content":"printf 'bash-component\\n'\n"},"reason":"bash probe"},
		{"kind":"script","script":{"interpreter":"python3","content":"print('python-component')\n"},"reason":"python probe"}
	]}`)
	if _, err := pl.AddActions(ctx, "1", &draft, nil, addArgs); err != nil {
		t.Fatal(err)
	}
	plan, err := pl.Finish(ctx, &draft, "1", 1, []byte(`{"summary":"component scripts"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Risk != domain.RiskHigh || len(plan.Actions) != 2 {
		t.Fatalf("script plan = %+v", plan)
	}
	for _, action := range plan.Actions {
		if len(action.Preview.Preconditions) != 1 || action.Preview.Preconditions[0].Kind != "executable" ||
			!action.Preview.Preconditions[0].OK || action.Preview.Rollback == "" {
			t.Fatalf("script preview = %+v", action.Preview)
		}
	}
	exec, err := executor.New(executor.Options{
		Host: componentHost, Reader: ssh, Executor: ssh, Journal: writer,
		Outputs: outputs, Lock: executor.NewChangeLock(),
		CommandTimeout: config.DefaultConfig().CommandTimeoutMax.Duration(), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{
		ID: "1", State: domain.StateExecuting, Plan: &plan,
		Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
	}
	if err := executor.ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	res, err := exec.ExecuteAction(ctx, &task, plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != domain.ActionKindScript || res.ExitCode != 0 || res.Stdout != "bash-component\n" ||
		res.Action.Script == nil || res.Action.Script.Interpreter != "bash" {
		t.Fatalf("bash script result = %+v", res)
	}
	res, err = exec.ExecuteAction(ctx, &task, plan.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != domain.ActionKindScript || res.ExitCode != 0 || res.Stdout != "python-component\n" ||
		res.Action.Script == nil || res.Action.Script.Interpreter != "python3" {
		t.Fatalf("python script result = %+v", res)
	}
	if err := exec.ReleaseLock("1"); err != nil {
		t.Fatal(err)
	}
	events, err := journal.Read(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var scriptEvents []journal.Event
	for _, event := range events {
		if event.Type == journal.TypeCommand && strings.HasPrefix(event.Content, "script ") {
			scriptEvents = append(scriptEvents, event)
		}
	}
	if len(scriptEvents) != 2 || !strings.HasPrefix(scriptEvents[0].Content, "script bash sha256=") ||
		!strings.HasPrefix(scriptEvents[1].Content, "script python3 sha256=") ||
		scriptEvents[0].ExitCode == nil || *scriptEvents[0].ExitCode != 0 ||
		scriptEvents[1].ExitCode == nil || *scriptEvents[1].ExitCode != 0 {
		t.Fatalf("script journal events = %+v", scriptEvents)
	}

	staleDraft := pl.StartDraft("stale interpreter")
	staleArgs := json.RawMessage(`{"actions":[
		{"kind":"script","script":{"interpreter":"python3","content":"print('must-not-run')\n"},"reason":"stale probe"}
	]}`)
	if _, err := pl.AddActions(ctx, "2", &staleDraft, nil, staleArgs); err != nil {
		t.Fatal(err)
	}
	stalePlan, err := pl.Finish(ctx, &staleDraft, "2", 1, []byte(`{"summary":"stale script"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	stalePlan.Actions[0].Preview.Preconditions = []domain.Precondition{{
		Kind: "executable", Target: "missing-interpreter", Expected: "exists", OK: true,
	}}
	stalePlan.PlanHash = domain.HashActions(stalePlan.Actions)
	staleTask := domain.Task{
		ID: "2", State: domain.StateExecuting, Plan: &stalePlan,
		Decision: &domain.Decision{PlanID: stalePlan.ID, PlanHash: stalePlan.PlanHash, Decision: domain.DecisionApprove},
	}
	if err := executor.ApprovePlan(&staleTask, false); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.ExecuteAction(ctx, &staleTask, stalePlan.ID, 1); !errors.Is(err, executor.ErrPlanStale) {
		t.Fatalf("missing interpreter err = %v, want ErrPlanStale", err)
	}
	eventsAfter, err := journal.Read(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range eventsAfter {
		if event.Type == journal.TypeCommand && strings.Contains(event.Content, "missing-interpreter") {
			if *event.ExitCode != 1 {
				t.Fatalf("missing interpreter precondition event = %+v", event)
			}
			continue
		}
		if event.Type == journal.TypeCommand && strings.Contains(event.Content, "must-not-run") {
			t.Fatalf("stale script executed: %+v", event)
		}
	}
}

func componentPlanner(
	t *testing.T,
	dir string,
	ssh *target.SSH,
	journalPath string,
) (*planner.Planner, *journal.Writer, *journal.Outputs) {
	t.Helper()
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := planner.New(planner.Options{
		Limits: planner.Limits{
			MaxActions: 10, AddBatchMax: 10, AddCallsMax: 5, ActionRepeat: 3,
		},
		Classifier: reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		BackupsRoot: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return pl, writer, outputs
}

func TestComponentApprovedCommandUsesResolvedArgv(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	journalPath := filepath.Join(dir, "journal.jsonl")
	pl, writer, outputs := componentPlanner(t, dir, ssh, journalPath)
	t.Cleanup(func() { _ = writer.Close() })

	draft := pl.StartDraft("component true")
	addArgs := json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["true"]},"reason":"probe"}]}`)
	if _, err := pl.AddActions(ctx, "1", &draft, nil, addArgs); err != nil {
		t.Fatal(err)
	}
	plan, err := pl.Finish(ctx, &draft, "1", 1, []byte(`{"summary":"component true"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 1 {
		t.Fatalf("plan actions = %+v", plan.Actions)
	}
	resolved := plan.Actions[0].Preview.ResolvedArgv
	if len(resolved) != 1 || !strings.HasPrefix(resolved[0], "/") || strings.Join(resolved, " ") == "true" {
		t.Fatalf("resolved argv = %v, want absolute resolved true", resolved)
	}
	exec, err := executor.New(executor.Options{
		Host: componentHost, Reader: ssh, Executor: ssh, Journal: writer,
		Outputs: outputs, Lock: executor.NewChangeLock(),
		CommandTimeout: config.DefaultConfig().CommandTimeoutMax.Duration(), Logger: discardLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{
		ID: "1", State: domain.StateExecuting, Plan: &plan,
		Decision: &domain.Decision{
			PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove,
		},
	}
	if err := executor.ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	res, err := exec.ExecuteAction(ctx, &task, plan.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Action.Command == nil ||
		strings.Join(res.Action.Command.Argv, " ") != "true" {
		t.Fatalf("approved command result = %+v", res)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	foundOriginal := false
	for _, event := range events {
		if event.Type == journal.TypeCommand && event.Actor == journal.ActorOps &&
			event.Content == "true" && event.ExitCode != nil && *event.ExitCode == 0 {
			foundOriginal = true
		}
	}
	if !foundOriginal {
		t.Fatalf("journal missing original argv execution event: %+v", events)
	}
}

func TestComponentCommandBuiltinRejectedBeforeSSH(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	marker := fmt.Sprintf("/tmp/component-let-marker-%d", time.Now().UnixNano())
	cleanupRemote(t, ssh, marker)

	pl, writer, _ := componentPlanner(t, dir, ssh, filepath.Join(dir, "journal.jsonl"))
	t.Cleanup(func() { _ = writer.Close() })
	for _, payload := range []string{
		`{"actions":[{"kind":"command","command":{"argv":["let","x[$(touch ` + marker + `)]=1"]}}]}`,
		`{"actions":[{"kind":"command","command":{"argv":["declare","-a","a[$(touch ` + marker + `)]=1"]}}]}`,
		`{"actions":[{"kind":"command","command":{"argv":["printf","-v","a[$(touch ` + marker + `)]","x"]}}]}`,
	} {
		draft := pl.StartDraft("builtin")
		_, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload))
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("payload %s err = %v, want script_action_required", payload, err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed after refusal: %+v", draft)
		}
	}
	if res, err := ssh.Read(ctx, target.Command{Argv: []string{"stat", "-c", "%F", "--", marker}}); err == nil && res.ExitCode == 0 {
		t.Fatalf("shell builtin marker was created on target")
	}
}

func TestComponentBinaryTamperedAfterApprovalIsStale(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	elf := readRemote(t, ctx, ssh, "/usr/bin/true")
	toolPath := fmt.Sprintf("/tmp/component-tool-%d", time.Now().UnixNano())
	writeRemote(t, ctx, ssh, toolPath, elf)
	cleanupRemote(t, ssh, toolPath)
	if _, err := ssh.Exec(ctx, target.Command{Argv: []string{"chmod", "755", toolPath}}); err != nil {
		t.Fatal(err)
	}

	pl, writer, outputs := componentPlanner(t, dir, ssh, filepath.Join(dir, "journal.jsonl"))
	t.Cleanup(func() { _ = writer.Close() })
	exec, err := executor.New(executor.Options{
		Host: componentHost, Reader: ssh, Executor: ssh, Journal: writer,
		Outputs: outputs, Lock: executor.NewChangeLock(),
		CommandTimeout: config.DefaultConfig().CommandTimeoutMax.Duration(), Logger: discardLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	newTask := func(t *testing.T, plan domain.Plan) domain.Task {
		t.Helper()
		task := domain.Task{
			ID: "1", State: domain.StateExecuting, Plan: &plan,
			Decision: &domain.Decision{
				PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove,
			},
		}
		if err := executor.ApprovePlan(&task, false); err != nil {
			t.Fatal(err)
		}
		return task
	}
	buildPlan := func(t *testing.T, reason string) domain.Plan {
		t.Helper()
		draft := pl.StartDraft(reason)
		payload := fmt.Sprintf(`{"actions":[{"kind":"command","command":{"argv":["%s"]},"reason":"%s"}]}`, toolPath, reason)
		if _, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		plan, err := pl.Finish(ctx, &draft, "1", 2, []byte(`{}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}

	t.Run("content replaced", func(t *testing.T) {
		plan := buildPlan(t, "content")
		task := newTask(t, plan)
		falseElf := readRemote(t, ctx, ssh, "/usr/bin/false")
		writeRemote(t, ctx, ssh, toolPath, falseElf)
		if _, err := ssh.Exec(ctx, target.Command{Argv: []string{"chmod", "755", toolPath}}); err != nil {
			t.Fatal(err)
		}
		if _, err := exec.ExecuteAction(ctx, &task, plan.ID, 1); !errors.Is(err, executor.ErrPlanStale) {
			t.Fatalf("tampered binary err = %v, want ErrPlanStale", err)
		}
		if task.Pool[0].ExecutionsUsed != 0 {
			t.Fatalf("stale action marked used: %+v", task.Pool)
		}
		writeRemote(t, ctx, ssh, toolPath, elf)
		if _, err := ssh.Exec(ctx, target.Command{Argv: []string{"chmod", "755", toolPath}}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("mode changed", func(t *testing.T) {
		plan := buildPlan(t, "mode")
		task := newTask(t, plan)
		if _, err := ssh.Exec(ctx, target.Command{Argv: []string{"chmod", "700", toolPath}}); err != nil {
			t.Fatal(err)
		}
		if _, err := exec.ExecuteAction(ctx, &task, plan.ID, 1); !errors.Is(err, executor.ErrPlanStale) {
			t.Fatalf("mode changed err = %v, want ErrPlanStale", err)
		}
	})
}

func isReadGuardPreflight(content string) bool {
	return strings.HasPrefix(content, "readlink -f -- ") ||
		strings.HasPrefix(content, "stat -L -c ") ||
		strings.HasPrefix(content, "sudo -n -u ")
}
