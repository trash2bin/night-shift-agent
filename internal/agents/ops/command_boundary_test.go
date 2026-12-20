// command_boundary_test.go: сценарные и тул-тесты границы запуска command, путей и writable.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func writableEntry(path, user, answer string) target.ScriptedEntry {
	pre := domain.Precondition{Kind: "writable", Target: path, Expected: target.ExpectedWritable, User: user}
	return target.ScriptedEntry{Argv: target.PreconditionCommand(pre).Argv, Result: target.Result{Stdout: []byte(answer + "\n")}}
}

func TestScriptedCommandBoundaryChainRejected(t *testing.T) {
	h := newHarness(t)
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"cleanup"}`)}
	add := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: json.RawMessage(`{"actions":[
			{"kind":"command","command":{"argv":["sudo","tee","/usr/local/bin/cleanup"],"stdin":"#!/bin/sh\nid\n"}},
			{"kind":"command","command":{"argv":["chmod","+x","/usr/local/bin/cleanup"]}},
			{"kind":"command","command":{"argv":["cleanup"]}}
		]}`),
	}
	eh := newEngineHarness(t, h, callsResponse(start, add), textResponse("refused"))
	_, events := runScriptedScenario(t, h, eh, "cleanup users")
	assertCompletedSession(t, events)
	if !scriptedRequestContains(t, eh, "script_action_required") {
		t.Fatal("model did not receive script_action_required for chain")
	}
	if len(h.scripted.ExecCalls()) != 0 || len(h.executedCommandEvents(t)) != 0 {
		t.Fatalf("chain executed: exec=%+v journal=%+v", h.scripted.ExecCalls(), h.executedCommandEvents(t))
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 ||
		task.State != domain.StateInvestigating {
		t.Fatalf("task after refusal = %+v", task)
	}
}

func TestAddActionsRejectsShellNamesInterpretersAndOpaqueWriters(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"let", `{"actions":[{"kind":"command","command":{"argv":["let","x[$(id)]=1"]}}]}`},
		{"declare", `{"actions":[{"kind":"command","command":{"argv":["declare","-a","a[$(id)]=1"]}}]}`},
		{"printf -v", `{"actions":[{"kind":"command","command":{"argv":["printf","-v","a[$(id)]","x"]}}]}`},
		{"awk", `{"actions":[{"kind":"command","command":{"argv":["awk","BEGIN{system(\"id\")}"]}}]}`},
		{"sed e", `{"actions":[{"kind":"command","command":{"argv":["sed","-e","1e id","/etc/hosts"]}}]}`},
		{"sed w", `{"actions":[{"kind":"command","command":{"argv":["sed","-e","w /tmp/x","/tmp/in"]}}]}`},
		{"loader", `{"actions":[{"kind":"command","command":{"argv":["/lib64/ld-linux-x86-64.so.2","/tmp/payload"]}}]}`},
		{"tar", `{"actions":[{"kind":"command","command":{"argv":["tar","-xf","/tmp/a.tar"]}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if _, err := h.call(t, "start_plan", `{}`); err != nil {
				t.Fatal(err)
			}
			_, err := h.call(t, "add_actions", tc.args)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("add_actions err = %v, want script_action_required", err)
			}
			if calls := h.scripted.Calls(); len(calls) != 0 {
				t.Fatalf("refusal touched target: %+v", calls)
			}
			task, err := h.repo.Get("7")
			if err != nil {
				t.Fatal(err)
			}
			if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
				t.Fatalf("draft changed after refusal: %+v", task.Draft)
			}
		})
	}
}

func TestAddActionsAmbiguousPathFailsBeforeReads(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"env unset PATH", `{"actions":[{"kind":"command","command":{"argv":["env","-u","PATH","tee","/tmp/x"]}}]}`},
		{"sudo PATH assignment", `{"actions":[{"kind":"command","command":{"argv":["sudo","PATH=/tmp","/bin/true"]}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if _, err := h.call(t, "start_plan", `{}`); err != nil {
				t.Fatal(err)
			}
			_, err := h.call(t, "add_actions", tc.args)
			if err == nil {
				t.Fatal("ambiguous PATH accepted")
			}
			if calls := h.scripted.Calls(); len(calls) != 0 {
				t.Fatalf("ambiguous PATH touched target: %+v", calls)
			}
			task, err := h.repo.Get("7")
			if err != nil {
				t.Fatal(err)
			}
			if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
				t.Fatalf("draft changed: %+v", task.Draft)
			}
		})
	}
}

func TestAddActionsWritableRefusalDoesNotPark(t *testing.T) {
	t.Run("file_write system dir", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "add_actions", `{"actions":[
			{"kind":"file_write","file":{"path":"/usr/local/bin/x","content":"x"}}
		]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("add_actions err = %v, want precondition_failed", err)
		}
		task, err := h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if task.State != domain.StateInvestigating || task.PlansCount != 0 ||
			task.Draft == nil || len(task.Draft.Actions) != 0 {
			t.Fatalf("task after writable refusal = %+v", task)
		}
	})
	t.Run("explicit not-writable", func(t *testing.T) {
		const path = "/tmp/readonly.conf"
		h := newHarness(t, writableEntry(path, "", "not-writable"))
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "add_actions", `{"actions":[
			{"kind":"file_write","file":{"path":"`+path+`","content":"x"}}
		]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("add_actions err = %v, want precondition_failed", err)
		}
	})
}

func TestFinishPlanSeesTaskWrittenPaths(t *testing.T) {
	h := newHarnessWith(t, harnessOptions{prepTask: func(task *domain.Task) {
		task.WrittenPaths = []string{"/tmp/tool"}
		task.Draft = &domain.Draft{Title: "draft", AddCalls: 1, Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"/tmp/tool"}}, Repeat: 1,
		}}}
	}})
	_, err := h.call(t, "finish_plan", `{"summary":"run past tool"}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("finish_plan err = %v, want script_action_required", err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.PlansCount != 0 || task.Plan != nil || task.State != domain.StateInvestigating ||
		task.Draft == nil || len(task.Draft.Actions) != 1 {
		t.Fatalf("task after finish refusal = %+v", task)
	}
}

func TestExecutePlanActionResolvedArgvForApprovedCommand(t *testing.T) {
	entry := target.ScriptedEntry{Argv: []string{"/usr/bin/true"}, Result: target.Result{ExitCode: 0}}
	h := newHarness(t, entry)
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["true"]}}]`)
	if task.Plan == nil || len(task.Plan.Actions) != 1 ||
		strings.Join(task.Plan.Actions[0].Preview.ResolvedArgv, " ") != "/usr/bin/true" {
		t.Fatalf("plan resolved argv = %+v", task.Plan)
	}
	approveTask(t, h, task, false)
	out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err != nil {
		t.Fatal(err)
	}
	var res executor.ExecutionResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Action.Command == nil || strings.Join(res.Action.Command.Argv, " ") != "true" {
		t.Fatalf("result = %+v", res)
	}
	calls := h.scripted.ExecCalls()
	if len(calls) != 1 || strings.Join(calls[0].Argv, " ") != "/usr/bin/true" {
		t.Fatalf("exec calls = %+v, want resolved /usr/bin/true", calls)
	}
	commands := h.executedCommandContents(t)
	if len(commands) != 1 || commands[0] != "true" {
		t.Fatalf("journal commands = %v, want original argv true", commands)
	}
}

func TestExecutePlanActionWritesAllPathsAndBlocksNextPlan(t *testing.T) {
	t.Run("success writes both paths", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"tee", "/tmp/a", "/tmp/b"}, Result: target.Result{ExitCode: 0}}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["tee","/tmp/a","/tmp/b"],"stdin":"x"}}]`)
		approveTask(t, h, task, false)
		if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err != nil {
			t.Fatal(err)
		}
		task, err := h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"/tmp/a", "/tmp/b"} {
			found := false
			for _, path := range task.WrittenPaths {
				if path == want {
					found = true
				}
			}
			if !found {
				t.Fatalf("written paths = %v, missing %s", task.WrittenPaths, want)
			}
		}
		if _, err := h.call(t, "start_plan", `{"title":"follow-up"}`); err != nil {
			t.Fatal(err)
		}
		_, err = h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["/tmp/a"]}}]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("command on executed path err = %v, want script_action_required", err)
		}
	})
	t.Run("non-zero partial write adds paths", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"tee", "/tmp/a", "/tmp/b"}, Result: target.Result{ExitCode: 1}}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["tee","/tmp/a","/tmp/b"],"stdin":"x"}}]`)
		approveTask(t, h, task, false)
		if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err != nil {
			t.Fatal(err)
		}
		task, err := h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if len(task.WrittenPaths) < 2 {
			t.Fatalf("written paths after partial write = %v", task.WrittenPaths)
		}
	})
	t.Run("transport error adds no paths", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"tee", "/tmp/a", "/tmp/b"}, Err: errors.New("ssh down")}
		h := newHarness(t, entry)
		task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["tee","/tmp/a","/tmp/b"],"stdin":"x"}}]`)
		approveTask(t, h, task, false)
		out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		if err != nil {
			t.Fatal(err)
		}
		var res executor.ExecutionResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != target.TransportExitCode {
			t.Fatalf("transport result = %+v", res)
		}
		task, err = h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if len(task.WrittenPaths) != 0 {
			t.Fatalf("transport error added written paths: %v", task.WrittenPaths)
		}
	})
}

func TestExecutePlanActionStaleBinaryAndMissingResolvedArgv(t *testing.T) {
	t.Run("binary hash changed after approval", func(t *testing.T) {
		const tool = "/usr/bin/tool"
		pre := domain.Precondition{Kind: "binary_sha256", Target: tool, Expected: strings.Repeat("a", 64), OK: true}
		entry := target.ScriptedEntry{
			Argv:   target.PreconditionCommand(pre).Argv,
			Result: target.Result{ExitCode: 0, Stdout: []byte(strings.Repeat("b", 64) + "  " + tool + "\n")},
		}
		h := newHarness(t, entry, target.ScriptedEntry{Argv: []string{tool}, Result: target.Result{ExitCode: 0}})
		action := domain.Action{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{tool}}, Reason: "probe", Repeat: 1,
			Preview: domain.Preview{ResolvedArgv: []string{tool}, Preconditions: []domain.Precondition{pre}},
		}
		seedApprovedPlan(t, h, action)
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_stale:") {
			t.Fatalf("execute err = %v, want plan_stale", err)
		}
		if len(h.scripted.ExecCalls()) != 0 {
			t.Fatalf("stale binary executed: %+v", h.scripted.ExecCalls())
		}
		task, err := h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if task.Pool[0].ExecutionsUsed != 0 {
			t.Fatalf("executions used = %d, want 0", task.Pool[0].ExecutionsUsed)
		}
	})
	t.Run("missing resolved argv", func(t *testing.T) {
		h := newHarness(t, target.ScriptedEntry{Argv: []string{"/usr/bin/tool"}, Result: target.Result{ExitCode: 0}})
		action := scenarioCommandAction(1, []string{"/usr/bin/tool"}, 1)
		action.Preview = domain.Preview{}
		seedApprovedPlan(t, h, action)
		_, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_stale:") {
			t.Fatalf("execute err = %v, want plan_stale", err)
		}
		if len(h.scripted.ExecCalls()) != 0 {
			t.Fatalf("command without resolved argv executed: %+v", h.scripted.ExecCalls())
		}
		task, err := h.repo.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if task.Pool[0].ExecutionsUsed != 0 {
			t.Fatalf("executions used = %d, want 0", task.Pool[0].ExecutionsUsed)
		}
	})
}

func TestScriptedBoundaryRefusalsKeepDraftEmpty(t *testing.T) {
	h := newHarness(t)
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{}`)}
	addLet := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["let","x[$(id)]=1"]}}]}`),
	}
	eh := newEngineHarness(t, h, callsResponse(start, addLet), textResponse("refused"))
	ctx := context.Background()
	_, _ = ctx, eh
	_, events := runScriptedScenario(t, h, eh, "let marker")
	assertCompletedSession(t, events)
	if !scriptedRequestContains(t, eh, "script_action_required") {
		t.Fatal("model did not receive script_action_required for let")
	}
	if len(h.scripted.Calls()) != 0 {
		t.Fatalf("let refusal touched target: %+v", h.scripted.Calls())
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 0 {
		t.Fatalf("draft after let refusal = %+v", task.Draft)
	}
}
