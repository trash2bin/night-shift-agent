// read_alias_test.go: предпросмотр плана не скрывает алиасы чувствительных чтений.
package planner

import (
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestPlanCommandReadAliasRevealsSensitiveRead(t *testing.T) {
	const alias = "/tmp/alias"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", alias}, Result: target.Result{Stdout: []byte("/etc/shadow\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("alias read")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["cat","`+alias+`"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") ||
		!containsString(preview.SensitiveReads, "/etc/shadow") {
		t.Fatalf("risk=%s tags=%v reads=%v", plan.Risk, preview.RiskTags, preview.SensitiveReads)
	}
	for _, call := range tp.stub.Calls() {
		if len(call.Argv) > 0 && call.Argv[0] == "cat" {
			t.Fatalf("planner executed read command: %+v", call.Argv)
		}
	}
}

func TestPlanCommandReadAliasForbidRejected(t *testing.T) {
	const alias = "/tmp/alias"
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-system-forbid", "exact": ["/etc/shadow"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", alias}, Result: target.Result{Stdout: []byte("/etc/shadow\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("alias forbid")
	_, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["cat","`+alias+`"]}}
	]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") ||
		!strings.Contains(err.Error(), "sensitive-read-system-forbid") {
		t.Fatalf("err = %v", err)
	}
	if len(draft.Actions) != 0 {
		t.Fatalf("draft changed: %+v", draft)
	}
}

func TestPlanCommandReadHardlinkRejected(t *testing.T) {
	const path = "/tmp/hardlink"
	identity := domain.Precondition{Kind: "write_identity", Target: path}
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", path}, Result: target.Result{Stdout: []byte(path + "\n")}},
		{
			Argv:   target.PreconditionCommand(identity).Argv,
			Result: target.Result{Stdout: []byte("present:regular file:1:77:2\n")},
		},
	}, defaultLimits())
	draft := tp.planner.StartDraft("hardlink read")
	_, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["cat","`+path+`"]}}
	]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") ||
		!strings.Contains(err.Error(), "multiple links") {
		t.Fatalf("err = %v", err)
	}
	if len(draft.Actions) != 0 {
		t.Fatalf("draft changed: %+v", draft)
	}
}

func TestPlanCommandReadViaSudoChdirAlias(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv:   []string{"sudo", "-n", "-u", "root", "readlink", "-f", "--", "/tmp/alias"},
			Result: target.Result{Stdout: []byte("/etc/shadow\n")},
		},
	}, defaultLimits())
	draft := tp.planner.StartDraft("sudo chdir alias")
	argv := []string{"sudo", "-n", "-D", "/tmp", "cat", "alias"}
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["sudo","-n","-D","/tmp","cat","alias"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if !containsString(preview.SensitiveReads, "/etc/shadow") ||
		!containsString(preview.RiskTags, "secret_read") {
		t.Fatalf("argv=%v reads=%v tags=%v", argv, preview.SensitiveReads, preview.RiskTags)
	}
}
