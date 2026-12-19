// plan_test.go: черновик плана, лимиты, парковка finish_plan, рестарт и отказы.
package ops

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestPlanDraftFlowParksWithPayload(t *testing.T) {
	h := newHarness(t)
	out, err := h.call(t, "start_plan", `{"title":"Fix nginx"}`)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"actions":0}` {
		t.Fatalf("start_plan output = %s", out)
	}
	if _, err := h.call(t, "start_plan", `{}`); err == nil || !strings.HasPrefix(err.Error(), "draft_open:") {
		t.Fatalf("second start_plan = %v", err)
	}
	out, err = h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]},"reason":"touch marker"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	var add plannerAddOutput
	if err := json.Unmarshal(out, &add); err != nil {
		t.Fatal(err)
	}
	if add.Added != 1 || add.Actions != 1 || add.Limit != 20 || add.AddCallsLeft != 9 {
		t.Fatalf("add_actions output = %+v", add)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 1 || task.Draft.Actions[0].Index != 1 ||
		task.Draft.Actions[0].Reason != "touch marker" || task.Draft.AddCalls != 1 {
		t.Fatalf("stored draft = %+v", task.Draft)
	}
	_, err = h.call(t, "finish_plan", `{"summary":"fix nginx"}`)
	interaction, ok := tools.ParkOf(err)
	if !ok {
		t.Fatalf("finish_plan error = %v, want park", err)
	}
	if interaction.ID != "" {
		t.Fatalf("interaction id = %q, want empty", interaction.ID)
	}
	if interaction.Kind != "approval" {
		t.Fatalf("interaction kind = %q", interaction.Kind)
	}
	var parked domain.Plan
	if err := json.Unmarshal(interaction.Payload, &parked); err != nil {
		t.Fatal(err)
	}
	if parked.ID != "7-1" || parked.Task != "7" || parked.Summary != "fix nginx" ||
		len(parked.Actions) != 1 || parked.PlanHash == "" {
		t.Fatalf("parked plan = %+v", parked)
	}
	task, err = h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft != nil || task.Plan == nil || task.Plan.ID != "7-1" || task.PlansCount != 1 {
		t.Fatalf("stored task after finish = %+v", task)
	}
}

func TestFinishPlanRejectsMissingEmptyAndExtraRiskWithoutPark(t *testing.T) {
	h := newHarness(t)
	if _, err := h.call(t, "finish_plan", `{}`); err == nil || !strings.HasPrefix(err.Error(), "no_open_draft:") {
		t.Fatalf("finish without draft = %v", err)
	}
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "finish_plan", `{}`); err == nil || !strings.HasPrefix(err.Error(), "draft_empty:") {
		t.Fatalf("finish empty draft = %v", err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]},"risk":"low"}]}`); err == nil {
		t.Fatal("add_actions accepted risk field")
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "finish_plan", `{"summary":"x","risk":"low"}`); err == nil {
		t.Fatal("finish_plan accepted risk field")
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Plan != nil || task.PlansCount != 0 || task.Draft == nil || len(task.Draft.Actions) != 1 {
		t.Fatalf("task after rejects = %+v", task)
	}
}

func TestPlanLimitsKeepDraftIntact(t *testing.T) {
	t.Run("batch limit", func(t *testing.T) {
		limits := defaultLimits()
		limits.PlanAddBatchMax = 1
		h := newHarnessWith(t, harnessOptions{limits: &limits})
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		args := `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/a"]}},{"kind":"command","command":{"argv":["touch","/tmp/b"]}}]}`
		if _, err := h.call(t, "add_actions", args); err == nil || !strings.HasPrefix(err.Error(), "add_limit:") {
			t.Fatalf("batch limit error = %v", err)
		}
		task, _ := h.repo.Get("7")
		if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
			t.Fatalf("draft changed after batch limit: %+v", task.Draft)
		}
	})
	t.Run("plan actions limit", func(t *testing.T) {
		limits := defaultLimits()
		limits.PlanMaxActions = 1
		h := newHarnessWith(t, harnessOptions{limits: &limits})
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/a"]}}]}`); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/b"]}}]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "plan_limit:") || !strings.Contains(err.Error(), "2") || !strings.Contains(err.Error(), "1") {
			t.Fatalf("plan limit error = %v", err)
		}
		task, _ := h.repo.Get("7")
		if task.Draft == nil || len(task.Draft.Actions) != 1 || task.Draft.AddCalls != 1 {
			t.Fatalf("draft = %+v", task.Draft)
		}
	})
	t.Run("add calls limit", func(t *testing.T) {
		limits := defaultLimits()
		limits.PlanAddCallsMax = 1
		h := newHarnessWith(t, harnessOptions{limits: &limits})
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/a"]}}]}`); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/b"]}}]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "add_limit:") {
			t.Fatalf("calls limit error = %v", err)
		}
		task, _ := h.repo.Get("7")
		if task.Draft == nil || len(task.Draft.Actions) != 1 || task.Draft.AddCalls != 1 {
			t.Fatalf("draft = %+v", task.Draft)
		}
	})
	t.Run("forbidden action leaves draft intact", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.call(t, "start_plan", `{}`); err != nil {
			t.Fatal(err)
		}
		_, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["rm","-rf","/var/lib/postgresql"]}}]}`)
		if err == nil || !strings.Contains(err.Error(), "forbidden_action:") || !strings.Contains(err.Error(), "forbidden") {
			t.Fatalf("forbidden add error = %v", err)
		}
		task, _ := h.repo.Get("7")
		if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
			t.Fatalf("draft changed after forbidden action: %+v", task.Draft)
		}
	})
}

func TestPlansPerTaskLimitFailsTaskWithoutPark(t *testing.T) {
	limits := defaultLimits()
	limits.PlansPerTask = 1
	h := newHarnessWith(t, harnessOptions{limits: &limits, prepTask: func(task *domain.Task) {
		task.PlansCount = 1
	}})
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`); err != nil {
		t.Fatal(err)
	}
	_, err := h.call(t, "finish_plan", `{}`)
	if err == nil || !strings.HasPrefix(err.Error(), "plans_limit:") {
		t.Fatalf("plans limit error = %v", err)
	}
	task, _ := h.repo.Get("7")
	if task.State != domain.StateFailed || task.Failed != domain.FailurePlansLimit || task.Draft != nil || task.PlansCount != 1 {
		t.Fatalf("task after plans limit = %+v", task)
	}
}

func TestPlansPerTaskUnlimitedWithMinusOne(t *testing.T) {
	limits := defaultLimits()
	limits.PlansPerTask = -1
	h := newHarnessWith(t, harnessOptions{limits: &limits, prepTask: func(task *domain.Task) {
		task.PlansCount = 50
	}})
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`); err != nil {
		t.Fatal(err)
	}
	_, err := h.call(t, "finish_plan", `{}`)
	if _, ok := tools.ParkOf(err); !ok {
		t.Fatalf("finish_plan with unlimited plans = %v", err)
	}
	task, _ := h.repo.Get("7")
	if task.State != domain.StateAwaitingApproval || task.PlansCount != 51 ||
		task.Plan == nil || task.Plan.ID != "7-51" || task.Failed != "" {
		t.Fatalf("task after unlimited finish = %+v", task)
	}
}

func TestDraftSurvivesToolboxRestart(t *testing.T) {
	h := newHarness(t)
	if _, err := h.call(t, "start_plan", `{"title":"restarted"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewToolbox(Options{
		TaskID:      "7",
		Host:        "target",
		Planner:     h.toolbox.planner,
		Executor:    h.toolbox.executor,
		Coordinator: h.coord,
		Classifier:  h.toolbox.classifier,
		Reader:      h.toolbox.reader,
		Journal:     h.writer,
		Outputs:     h.outputs,
		Memory:      h.mem,
		Sandbox:     h.sandbox,
		Limits:      h.toolbox.limits,
		Observer:    SinkFunc(func(Event) {}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.addActions(context.Background(), "", AddActionsInput{
		Actions: []ActionRequest{{Kind: "command", Command: &CommandRequest{Argv: []string{"touch", "/tmp/y"}}}},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = reopened.finishPlan(context.Background(), "", FinishPlanInput{Summary: "done"})
	interaction, ok := tools.ParkOf(err)
	if !ok {
		t.Fatalf("finish after restart = %v", err)
	}
	var plan domain.Plan
	if err := json.Unmarshal(interaction.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 2 || plan.Actions[1].Command.Argv[1] != "/tmp/y" {
		t.Fatalf("plan after restart = %+v", plan)
	}
}

func TestFinishThenStartInOneTurnAndTitleTruncation(t *testing.T) {
	h := newHarness(t)
	if _, err := h.call(t, "finish_plan", `{}`); err == nil || !strings.HasPrefix(err.Error(), "no_open_draft:") {
		t.Fatalf("finish before start = %v", err)
	}
	longTitle := strings.Repeat("x", 260)
	titleJSON, _ := json.Marshal(map[string]string{"title": longTitle})
	if _, err := h.call(t, "start_plan", string(titleJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`); err != nil {
		t.Fatal(err)
	}
	_, err := h.call(t, "finish_plan", `{}`)
	interaction, ok := tools.ParkOf(err)
	if !ok {
		t.Fatalf("finish_plan = %v", err)
	}
	var plan domain.Plan
	if err := json.Unmarshal(interaction.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(plan.Summary) != 200 {
		t.Fatalf("summary runes = %d, want 200", utf8.RuneCountInString(plan.Summary))
	}
}

type plannerAddOutput struct {
	Added        int `json:"added"`
	Actions      int `json:"actions"`
	Limit        int `json:"limit"`
	AddCallsLeft int `json:"add_calls_left"`
}

func TestTerminalTaskRejectsTools(t *testing.T) {
	h := newHarnessWith(t, harnessOptions{prepTask: func(task *domain.Task) {
		task.State = domain.StateFailed
		task.Message = "Failed: plans_limit"
	}})
	if _, err := h.call(t, "start_plan", `{}`); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("start_plan on terminal task = %v", err)
	}
	if _, err := h.call(t, "bash", `{"command":"systemctl status nginx"}`); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("bash on terminal task = %v", err)
	}
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("execute_plan_action on terminal task = %v", err)
	}
	if len(h.scripted.Calls()) != 0 || h.countEvents(t, "command") != 0 {
		t.Fatal("terminal task performed server work or journal")
	}
}

func TestReadActionAcceptedAndParks(t *testing.T) {
	h := newHarness(t)
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["ls","-la","/var/www"]}}]}`); err != nil {
		t.Fatalf("read action rejected: %v", err)
	}
	_, err := h.call(t, "finish_plan", `{}`)
	if _, ok := tools.ParkOf(err); !ok {
		t.Fatalf("finish_plan with read action = %v, want park", err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.State != domain.StateAwaitingApproval || task.Plan == nil || len(task.Plan.Actions) != 1 {
		t.Fatalf("task after finish with read action = %+v", task)
	}
}

func TestFinishPlanNestedForbiddenDoesNotPark(t *testing.T) {
	h := newHarnessWith(t, harnessOptions{prepTask: func(task *domain.Task) {
		task.Draft = &domain.Draft{Title: "nested", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"sh", "-c", "ls -la /var/www && rm -rf /"}},
			Repeat:  1,
		}}}
	}})
	_, err := h.call(t, "finish_plan", `{}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action:") ||
		!strings.Contains(err.Error(), "forbidden-rm: rm -rf /") {
		t.Fatalf("finish nested forbidden error = %v", err)
	}
	if _, ok := tools.ParkOf(err); ok {
		t.Fatalf("finish nested forbidden parked: %v", err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.State != domain.StateInvestigating || task.Plan != nil || task.PlansCount != 0 ||
		task.Draft == nil || len(task.Draft.Actions) != 1 {
		t.Fatalf("task after nested forbidden finish = %+v", task)
	}
}

func TestPlanScriptActionParksWithContentAndPreview(t *testing.T) {
	h := newHarness(t, target.ScriptedEntry{
		Argv:   []string{"command", "-v", "bash"},
		Result: target.Result{ExitCode: 0, Stdout: []byte("/usr/bin/bash\n")},
	})
	if _, err := h.call(t, "start_plan", `{"title":"script"}`); err != nil {
		t.Fatal(err)
	}
	const content = "set -eu\necho script-body\n"
	args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind":   "script",
		"script": map[string]any{"interpreter": "bash", "content": content},
		"reason": "probe host",
		"repeat": 2,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", string(args)); err != nil {
		t.Fatalf("add script: %v", err)
	}
	_, err = h.call(t, "finish_plan", `{"summary":"run script"}`)
	interaction, ok := tools.ParkOf(err)
	if !ok {
		t.Fatalf("finish script = %v, want park", err)
	}
	var plan domain.Plan
	if err := json.Unmarshal(interaction.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Risk != domain.RiskHigh || len(plan.Actions) != 1 {
		t.Fatalf("script plan = %+v", plan)
	}
	action := plan.Actions[0]
	if action.Kind != domain.ActionKindScript || action.Script == nil ||
		action.Script.Interpreter != "bash" || action.Script.Content != content || action.Repeat != 2 {
		t.Fatalf("script action = %+v", action)
	}
	if strings.Join(action.Preview.RiskTags, ",") != "target_script" ||
		action.Preview.Rollback != "no automatic rollback: script actions are not reversed; propose a new plan" {
		t.Fatalf("script preview = %+v", action.Preview)
	}
	if len(action.Preview.Preconditions) != 1 || action.Preview.Preconditions[0].Kind != "executable" ||
		action.Preview.Preconditions[0].Target != "bash" || !action.Preview.Preconditions[0].OK {
		t.Fatalf("script preconditions = %+v", action.Preview.Preconditions)
	}
	for _, call := range h.scripted.Calls() {
		if call.Argv[0] == "bash" {
			t.Fatalf("script must not execute before approval: %+v", call)
		}
	}
}

func TestPlanRejectsBypassScriptsAndKeepsDraft(t *testing.T) {
	const scriptPath = "/usr/local/bin/lab-cleanup-test-users"
	h := newHarness(t,
		target.ScriptedEntry{Argv: []string{"readlink", "-f", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(scriptPath + "\n")}},
		target.ScriptedEntry{Argv: []string{"stat", "-c", "%F", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		target.ScriptedEntry{Argv: []string{"head", "-c", "4", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
	)
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[{"kind":"file_write","file":{"path":"/tmp/cleanup","content":"#!/bin/sh\nid\n"}}]}`); err == nil ||
		!strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("file_write shebang error = %v", err)
	}
	if calls := h.scripted.Calls(); len(calls) != 0 {
		t.Fatalf("file_write shebang touched target: %+v", calls)
	}
	if commands := h.countEvents(t, "command"); commands != 0 {
		t.Fatalf("file_write shebang journaled %d commands", commands)
	}
	_, err := h.call(t, "add_actions", `{"actions":[{"kind":"command","command":{"argv":["sudo","-n","-u","postgres","`+scriptPath+`"]}}]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("absolute script command error = %v", err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 0 || task.Draft.AddCalls != 0 {
		t.Fatalf("draft changed after bypass refusal: %+v", task.Draft)
	}
	for _, ev := range h.journalEvents(t) {
		if ev.Type == "command" && ev.Content != "readlink -f -- "+scriptPath &&
			ev.Content != "stat -c %F -- "+scriptPath && ev.Content != "head -c 4 -- "+scriptPath {
			t.Fatalf("unexpected journal command: %+v", ev)
		}
	}
}
