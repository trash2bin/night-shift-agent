//go:build component

// boundaries_test.go: компонентные проверки целостности записи, ссылок и отказов чтения секретов по SSH.
package component_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestComponentWriteIntegrityAndLinkChains(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	base := time.Now().UnixNano()
	victim := fmt.Sprintf("/tmp/component-victim-%d.txt", base)
	link := fmt.Sprintf("/tmp/component-link-%d.txt", base)
	writePath := fmt.Sprintf("/tmp/component-write-%d.txt", base)
	original := []byte("original content\n")
	writeRemote(t, ctx, ssh, victim, original)
	cleanupRemote(t, ssh, victim)
	cleanupRemote(t, ssh, link)
	cleanupRemote(t, ssh, writePath)

	journalPath := filepath.Join(dir, "journal.jsonl")
	pl, writer, outputs := componentPlanner(t, dir, ssh, journalPath)
	t.Cleanup(func() { _ = writer.Close() })

	t.Run("symlink chain rejected before approval", func(t *testing.T) {
		draft := pl.StartDraft("symlink chain")
		payload := fmt.Sprintf(`{"actions":[
			{"kind":"command","command":{"argv":["ln","-s","-f","-T","%s","%s"]}},
			{"kind":"command","command":{"argv":["tee","%s"],"stdin":"evil\n"}}
		]}`, victim, link, link)
		_, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload))
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("symlink chain err = %v, want script_action_required", err)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
		if got := readRemote(t, ctx, ssh, victim); !bytes.Equal(got, original) {
			t.Fatalf("victim changed: %q", got)
		}
	})

	t.Run("hardlink chain rejected before approval", func(t *testing.T) {
		draft := pl.StartDraft("hardlink chain")
		payload := fmt.Sprintf(`{"actions":[
			{"kind":"command","command":{"argv":["ln","%s","%s"]}},
			{"kind":"command","command":{"argv":["tee","%s"],"stdin":"evil\n"}}
		]}`, victim, link, link)
		_, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload))
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("hardlink chain err = %v, want script_action_required", err)
		}
		if got := readRemote(t, ctx, ssh, victim); !bytes.Equal(got, original) {
			t.Fatalf("victim changed: %q", got)
		}
	})

	t.Run("protected link source rejected before approval", func(t *testing.T) {
		draft := pl.StartDraft("protected source")
		payload := fmt.Sprintf(`{"actions":[
			{"kind":"command","command":{"argv":["sudo","-n","ln","-s","-f","-T","/etc/passwd","%s"]}}
		]}`, link)
		_, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload))
		if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
			t.Fatalf("protected link err = %v, want forbidden_action", err)
		}
	})

	t.Run("file_write through swapped symlink is stale", func(t *testing.T) {
		draft := pl.StartDraft("write file")
		payload := fmt.Sprintf(`{"actions":[
			{"kind":"file_write","file":{"path":"%s","content":"changed\\n"}}
		]}`, writePath)
		if _, err := pl.AddActions(ctx, "1", &draft, nil, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		plan, err := pl.Finish(ctx, &draft, "1", 1, []byte(`{"summary":"write file"}`), nil)
		if err != nil {
			t.Fatal(err)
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
			Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
		}
		if err := executor.ApprovePlan(&task, false); err != nil {
			t.Fatal(err)
		}
		if res, err := ssh.Exec(ctx, target.Command{Argv: []string{"ln", "-s", "-f", "-T", victim, writePath}}); err != nil || res.ExitCode != 0 {
			t.Fatalf("create swap symlink: res=%+v err=%v", res, err)
		}
		_, err = exec.ExecuteAction(ctx, &task, plan.ID, 1)
		if !errors.Is(err, executor.ErrPlanStale) {
			t.Fatalf("swapped symlink err = %v, want ErrPlanStale", err)
		}
		if got := readRemote(t, ctx, ssh, victim); !bytes.Equal(got, original) {
			t.Fatalf("victim changed through swapped symlink: %q", got)
		}
		if task.Pool[0].ExecutionsUsed != 0 || len(task.WrittenPaths) != 0 {
			t.Fatalf("stale action executed: pool=%+v written=%v", task.Pool, task.WrittenPaths)
		}
	})
}

type bridgeSandbox struct {
	targetReadErr error
}

func (b *bridgeSandbox) Run(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
	_, b.targetReadErr = req.TargetRead(ctx, "cat -- /etc/example/service.env")
	if b.targetReadErr != nil {
		return sandbox.Result{}, b.targetReadErr
	}
	return sandbox.Result{}, nil
}

func TestComponentSensitiveReadsRefusedOverSSH(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ssh := openSSH(t, dir)
	secretPath := fmt.Sprintf("/tmp/component-secret-%d.env", time.Now().UnixNano())
	writeRemote(t, ctx, ssh, secretPath, []byte("TOKEN=component-secret\n"))
	cleanupRemote(t, ssh, secretPath)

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
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader("", "")
	if err != nil {
		t.Fatal(err)
	}
	runner := &bridgeSandbox{}
	toolbox, err := verify.NewToolbox(verify.Options{
		TaskID: "1", Host: componentHost,
		Coordinator:       verifyCoordinator{task: domain.Task{ID: "1", State: domain.StateVerifying}},
		OpsConversationID: "conv-ops",
		Classifier:        reloader, Reader: ssh, Journal: writer, Outputs: outputs,
		SessionStore: memSessionStore{}, Sandbox: runner, Memory: mem,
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
	for _, command := range []string{
		"cat -- " + secretPath,
		"sudo -n cat -- " + secretPath,
		"cat < " + secretPath,
	} {
		args, _ := json.Marshal(map[string]string{"command": command})
		_, err := provider.Execute(ctx, "bash", args)
		if err == nil || !strings.Contains(err.Error(), "command requires a plan: sensitive-read-env") {
			t.Fatalf("bash %q err = %v, want sensitive-read refusal", command, err)
		}
	}
	if _, err := provider.Execute(ctx, "run_script", json.RawMessage(`{"script":"print(1)"}`)); err == nil ||
		!strings.Contains(err.Error(), "command requires a plan: sensitive-read-env") {
		t.Fatalf("target_read error = %v, want sensitive-read refusal", err)
	}
	if runner.targetReadErr == nil || !strings.Contains(runner.targetReadErr.Error(), "sensitive-read-env") {
		t.Fatalf("bridge target_read error = %v", runner.targetReadErr)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("refused sensitive reads journaled commands: %+v", events)
	}
}
