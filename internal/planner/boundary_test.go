// boundary_test.go: тесты целостности целей записи, ссылок и sensitive_reads планировщика.
package planner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func identityEntry(t *testing.T, path, value string) target.ScriptedEntry {
	t.Helper()
	cmd := target.PreconditionCommand(domain.Precondition{Kind: "write_identity", Target: path})
	return target.ScriptedEntry{Argv: cmd.Argv, Result: target.Result{ExitCode: 0, Stdout: []byte(value + "\n")}}
}

func TestLinkSourcesRejectedBeforeApproval(t *testing.T) {
	cases := []struct {
		name    string
		argv    string
		wantSub string
	}{
		{"symlink protected", `["sudo","-n","ln","-s","-f","-T","/etc/sudoers","/tmp/link"]`, "forbidden_action"},
		{"hardlink protected", `["sudo","-n","ln","/etc/sudoers","/tmp/link"]`, "forbidden_action"},
		{"cp symlink protected", `["cp","-s","/etc/shadow","/tmp/link"]`, "forbidden_action"},
		{"cp hardlink protected", `["cp","-l","/etc/passwd","/tmp/link"]`, "forbidden_action"},
		{"source exec dir", `["ln","-s","/usr/local/bin/tool","/tmp/link"]`, "script_action_required"},
		{"source sensitive plan", `["ln","-s","/etc/example/service.env","/tmp/link"]`, "script_action_required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("link")
			before, _ := json.Marshal(draft)
			_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":`+tc.argv+`}}]}`)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %s", err, tc.wantSub)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
			if calls := tp.stub.ExecCalls(); len(calls) != 0 {
				t.Fatalf("refused link executed commands: %+v", calls)
			}
		})
	}

	t.Run("source protected via symlink", func(t *testing.T) {
		const link = "/tmp/sneaky"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", link}, Result: target.Result{Stdout: []byte("/etc/sudoers\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("sneaky")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["ln","-s","`+link+`","/tmp/link"]}}]}`)
		if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
			t.Fatalf("err = %v, want forbidden_action", err)
		}
	})
}

func TestLinkSourceFromWrittenPathsRejected(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("alias")
	_, err := addActions(t, tp, &draft, []string{"/tmp/tool"}, `{"actions":[
		{"kind":"command","command":{"argv":["ln","-s","/tmp/tool","/tmp/alias"]}}
	]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("err = %v, want script_action_required", err)
	}
	if len(draft.Actions) != 0 || draft.AddCalls != 0 {
		t.Fatalf("draft changed: %+v", draft)
	}

	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"ln", "-s", "/tmp/tool", "/tmp/alias"}}, Repeat: 1,
	}}}
	if _, err := finishPlan(t, tp, &crafted, []string{"/tmp/tool"}); err == nil ||
		!strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("finish err = %v, want script_action_required", err)
	}
}

func TestOrdinaryLinkPlanPreview(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("link ok")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["ln","-s","/etc/nginx/nginx.conf","/tmp/current.conf"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if !containsString(preview.WritePaths, "/tmp/current.conf") {
		t.Fatalf("write paths = %v", preview.WritePaths)
	}
	for _, path := range preview.WritePaths {
		if strings.HasPrefix(path, "/etc/sudoers") || strings.HasPrefix(path, "/etc/shadow") {
			t.Fatalf("preview exposes forbidden path %q", path)
		}
	}
}

func TestWriteChainRefusedBeforeApproval(t *testing.T) {
	cases := []struct {
		name string
		args string
	}{
		{"repeated file_write", `{"actions":[
			{"kind":"file_write","file":{"path":"/tmp/same.conf","content":"a"}},
			{"kind":"file_write","file":{"path":"/tmp/same.conf","content":"b"}}
		]}`},
		{"file_write then command", `{"actions":[
			{"kind":"file_write","file":{"path":"/tmp/same.conf","content":"a"}},
			{"kind":"command","command":{"argv":["tee","/tmp/same.conf"],"stdin":"b"}}
		]}`},
		{"command then chmod", `{"actions":[
			{"kind":"command","command":{"argv":["tee","/tmp/same.conf"],"stdin":"a"}},
			{"kind":"command","command":{"argv":["chmod","+x","/tmp/same.conf"]}}
		]}`},
		{"symlink chain", `{"actions":[
			{"kind":"command","command":{"argv":["ln","-s","/etc","/tmp/evil"]}},
			{"kind":"command","command":{"argv":["tee","/tmp/evil/shadow"],"stdin":"a"}}
		]}`},
		{"hardlink chain", `{"actions":[
			{"kind":"command","command":{"argv":["ln","/tmp/orig","/tmp/link"]}},
			{"kind":"command","command":{"argv":["tee","/tmp/link"],"stdin":"a"}}
		]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("chain")
			before, _ := json.Marshal(draft)
			_, err := addActions(t, tp, &draft, nil, tc.args)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("err = %v, want script_action_required", err)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
		})
	}
}

func TestMultiLinkTargetRefused(t *testing.T) {
	const path = "/tmp/multi-link"
	t.Run("command", func(t *testing.T) {
		tp := newTestPlanner(t, []target.ScriptedEntry{
			identityEntry(t, path, "present:regular file:1:42:2"),
		}, defaultLimits())
		draft := tp.planner.StartDraft("multi")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["tee","`+path+`"],"stdin":"x"}}]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("file_write", func(t *testing.T) {
		tp := newTestPlanner(t, []target.ScriptedEntry{
			identityEntry(t, path, "present:regular file:1:42:2"),
		}, defaultLimits())
		draft := tp.planner.StartDraft("multi")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+path+`","content":"x"}}]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("err = %v, want precondition_failed", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
}

func TestWritePreconditionsForExistingFile(t *testing.T) {
	const path = "/tmp/existing.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", path}, Result: target.Result{Stdout: []byte(path + "\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", path}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", path}, Result: target.Result{Stdout: []byte("old\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{Stdout: []byte("directory\n")}},
		identityEntry(t, path, "present:regular file:1:77:1"),
	}, defaultLimits())
	draft := tp.planner.StartDraft("existing")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+path+`","content":"new\n"}}]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	pre := plan.Actions[0].Preview.Preconditions
	wp := preconditionsOfKind(pre, "write_path")
	wi := preconditionsOfKind(pre, "write_identity")
	if len(wp) != 1 || wp[0].Target != path || wp[0].Expected != path || !wp[0].OK {
		t.Fatalf("write_path = %+v", wp)
	}
	if len(wi) != 1 || wi[0].Expected != "present:regular file:1:77:1" || !wi[0].OK {
		t.Fatalf("write_identity = %+v", wi)
	}
}

func TestPlanSensitiveReadsPreviewAndRisk(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("read env")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["cat",".env"]}}]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") {
		t.Fatalf("risk = %s tags = %v", plan.Risk, preview.RiskTags)
	}
	if len(preview.SensitiveReads) != 1 || preview.SensitiveReads[0] != ".env" {
		t.Fatalf("sensitive reads = %v", preview.SensitiveReads)
	}
	for _, call := range tp.stub.Calls() {
		for _, arg := range call.Argv {
			if arg == ".env" || strings.HasSuffix(arg, "/.env") {
				t.Fatalf("planner read sensitive path in %+v", call.Argv)
			}
		}
	}
	encoded, _ := json.Marshal(plan)
	if strings.Contains(string(encoded), "SECRET") {
		t.Fatal("plan preview leaked secret content")
	}
}

func TestFileWriteSensitivePlanRedactsOldContent(t *testing.T) {
	const path = "/tmp/.env"
	oldContent := "SECRET_TOKEN=old-secret-value\n"
	newContent := "SECRET_TOKEN=new-value\n"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", path}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", path}, Result: target.Result{ExitCode: 0, Stdout: []byte(oldContent)}},
		{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
		identityEntry(t, path, "present:regular file:1:77:1"),
	}, defaultLimits())
	draft := tp.planner.StartDraft("write env")
	args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind": "file_write", "file": map[string]string{"path": path, "content": newContent},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addActions(t, tp, &draft, nil, string(args)); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") {
		t.Fatalf("risk = %s tags = %v", plan.Risk, preview.RiskTags)
	}
	if len(preview.SensitiveReads) != 1 || preview.SensitiveReads[0] != path {
		t.Fatalf("sensitive reads = %v", preview.SensitiveReads)
	}
	if strings.Contains(preview.Diff, "old-secret-value") || !strings.Contains(preview.Diff, "new-value") {
		t.Fatalf("diff = %q, want redacted old content and visible new content", preview.Diff)
	}
	encodedPlan, _ := json.Marshal(plan)
	if strings.Contains(string(encodedPlan), "old-secret-value") {
		t.Fatal("plan JSON leaked old secret content")
	}
	backup, err := os.ReadFile(preview.Backup)
	if err != nil || string(backup) != oldContent {
		t.Fatalf("backup = %q err=%v, want old content for rollback", backup, err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backup)
	journalData, err := os.ReadFile(tp.journal)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(journalData), "old-secret-value") {
		t.Fatalf("journal leaked old secret content: %s", journalData)
	}
	events, err := journal.Read(tp.journal)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.OutputFile == "" {
			continue
		}
		data, err := os.ReadFile(ev.OutputFile)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "old-secret-value") {
			t.Fatalf("output artifact %s leaked old secret content", ev.OutputFile)
		}
	}
}

func TestFileWriteSensitiveForbidRejectedBeforeReads(t *testing.T) {
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", "*.env"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, nil, defaultLimits())
	draft := tp.planner.StartDraft("forbid file_write")
	before, _ := json.Marshal(draft)
	_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"/tmp/.env","content":"new=1\n"}}]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), "sensitive-read-env-forbid") {
		t.Fatalf("add err = %v", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) || len(draft.Actions) != 0 {
		t.Fatalf("draft changed: %s", after)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("forbid file_write performed target reads: %+v", calls)
	}
	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindFileWrite,
		File: &domain.FileAction{Path: "/tmp/.env", Content: "new=1\n"}, Repeat: 1,
	}}}
	_, err = finishPlan(t, tp, &crafted, nil)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
		t.Fatalf("finish err = %v", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("forbid finish performed target reads: %+v", calls)
	}
}

func TestFileWriteSensitiveForbidCanonicalSymlink(t *testing.T) {
	const link = "/tmp/env-link"
	const targetPath = "/tmp/.env"
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", "*.env"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", link}, Result: target.Result{ExitCode: 0, Stdout: []byte(targetPath + "\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("forbid symlink file_write")
	_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+link+`","content":"new=1\n"}}]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), "sensitive-read-env-forbid") {
		t.Fatalf("add err = %v", err)
	}
	for _, call := range tp.stub.Calls() {
		if len(call.Argv) > 0 && call.Argv[0] == "cat" {
			t.Fatalf("forbid canonical file_write read file content: %+v", call.Argv)
		}
	}
}

func TestOrdinaryReadPlanStaysLowRisk(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("read hosts")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["cat","/etc/hosts"]}}]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if plan.Risk != domain.RiskLow || containsString(preview.RiskTags, "secret_read") || len(preview.SensitiveReads) != 0 {
		t.Fatalf("risk=%s tags=%v reads=%v", plan.Risk, preview.RiskTags, preview.SensitiveReads)
	}
}

func TestSensitiveReadForbidRejectedInAddAndFinish(t *testing.T) {
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", ".env.*"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, nil, defaultLimits())
	draft := tp.planner.StartDraft("forbid")
	before, _ := json.Marshal(draft)
	_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["cat",".env"]}}]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), "sensitive-read-env-forbid") {
		t.Fatalf("add err = %v", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed: %s", after)
	}
	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"cat", ".env"}}, Repeat: 1,
	}}}
	_, err = finishPlan(t, tp, &crafted, nil)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
		t.Fatalf("finish err = %v", err)
	}
}

func TestRelativeTraversalSensitiveReadPlanAndForbid(t *testing.T) {
	const argv = `["sudo","-n","cat","../../etc/shadow"]`
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("relative traversal read")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":`+argv+`}}]}`); err != nil {
		t.Fatalf("add: %v", err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") ||
		!containsString(preview.SensitiveReads, "/etc/shadow") {
		t.Fatalf("risk=%s tags=%v reads=%v, want high secret_read /etc/shadow",
			plan.Risk, preview.RiskTags, preview.SensitiveReads)
	}
	for _, call := range tp.stub.Calls() {
		if len(call.Argv) > 0 && call.Argv[0] == "cat" {
			t.Fatalf("planner executed read command: %+v", call.Argv)
		}
	}

	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-system-forbid", "exact": ["/etc/shadow"], "mode": "forbid"}
	]`)
	forbidPlanner := newTestPlannerPolicy(t, policy, nil, defaultLimits())
	forbidDraft := forbidPlanner.planner.StartDraft("relative traversal forbid")
	_, err = addActions(t, forbidPlanner, &forbidDraft, nil, `{"actions":[{"kind":"command","command":{"argv":`+argv+`}}]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") ||
		!strings.Contains(err.Error(), "sensitive-read-system-forbid") {
		t.Fatalf("forbid add err = %v", err)
	}
	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"sudo", "-n", "cat", "../../etc/shadow"}}, Repeat: 1,
	}}}
	_, err = finishPlan(t, forbidPlanner, &crafted, nil)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
		t.Fatalf("forbid finish err = %v", err)
	}
}

// fullPolicyWithSensitiveReads подставляет раздел в копию встроенной JSONC-политики.
func fullPolicyWithSensitiveReads(t *testing.T, rules string) string {
	t.Helper()
	raw, err := os.ReadFile("../gate/default_policy.jsonc")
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
	return text[:start] + key + ": {" + rules + "}" + text[end:]
}

func TestLinkSourceSensitiveForbidRejected(t *testing.T) {
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", "*.env"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, nil, defaultLimits())
	draft := tp.planner.StartDraft("link forbid")
	_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["ln","-s","/etc/example/service.env","/tmp/link"]}}]}`)
	if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), "sensitive-read-env-forbid") {
		t.Fatalf("err = %v, want forbidden_action sensitive-read-env-forbid", err)
	}
	if len(draft.Actions) != 0 {
		t.Fatalf("draft changed: %+v", draft)
	}
}

func TestPlanSensitiveReadsThroughNonReadCommands(t *testing.T) {
	cases := []struct {
		name string
		argv string
		path string
	}{
		{"cp env", `["cp",".env","/tmp/x"]`, ".env"},
		{"cp shadow", `["cp","/etc/shadow","/tmp/x"]`, "/etc/shadow"},
		{"install shadow", `["install","-m","644","/etc/shadow","/tmp/x"]`, "/etc/shadow"},
		{"base64 shadow", `["base64","/etc/shadow"]`, "/etc/shadow"},
		{"xxd shadow", `["xxd","/etc/shadow"]`, "/etc/shadow"},
		{"systemd-analyze cat-config", `["systemd-analyze","cat-config","/etc/shadow"]`, "/etc/shadow"},
		{"env chdir shadow", `["env","-C","/etc","cat","shadow"]`, "/etc/shadow"},
		{"sudo chdir shadow", `["sudo","-n","-D","/etc","cat","shadow"]`, "/etc/shadow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("sensitive")
			if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":`+tc.argv+`}}]}`); err != nil {
				t.Fatalf("add: %v", err)
			}
			plan, err := finishPlan(t, tp, &draft, nil)
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			preview := plan.Actions[0].Preview
			if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") {
				t.Fatalf("risk=%s tags=%v", plan.Risk, preview.RiskTags)
			}
			if !containsString(preview.SensitiveReads, tc.path) {
				t.Fatalf("sensitive reads = %v, want %s", preview.SensitiveReads, tc.path)
			}
			for _, call := range tp.stub.Calls() {
				for _, arg := range call.Argv {
					if arg == tc.path {
						t.Fatalf("planner read sensitive path %q in %+v", tc.path, call.Argv)
					}
				}
			}
		})
	}
}

func TestPlanSensitiveReadForbidThroughNonReadCommands(t *testing.T) {
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", "*.env"], "mode": "forbid"},
		{"rule": "sensitive-read-system-forbid", "exact": ["/etc/shadow"], "prefixes": ["/root/"], "mode": "forbid"}
	]`)
	cases := []struct {
		name string
		argv string
		rule string
	}{
		{"cp env", `["cp",".env","/tmp/x"]`, "sensitive-read-env-forbid"},
		{"cp shadow", `["cp","/etc/shadow","/tmp/x"]`, "sensitive-read-system-forbid"},
		{"install shadow", `["install","-m","644","/etc/shadow","/tmp/x"]`, "sensitive-read-system-forbid"},
		{"base64 shadow", `["base64","/etc/shadow"]`, "sensitive-read-system-forbid"},
		{"xxd shadow", `["xxd","/etc/shadow"]`, "sensitive-read-system-forbid"},
		{"systemd-analyze cat-config", `["systemd-analyze","cat-config","/etc/shadow"]`, "sensitive-read-system-forbid"},
		{"env chdir", `["env","-C","/etc","cat","shadow"]`, "sensitive-read-system-forbid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlannerPolicy(t, policy, nil, defaultLimits())
			draft := tp.planner.StartDraft("forbid")
			before, _ := json.Marshal(draft)
			_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":`+tc.argv+`}}]}`)
			if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), tc.rule) {
				t.Fatalf("add err = %v, want forbidden_action %s", err, tc.rule)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
			crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
				Index: 1, Kind: domain.ActionKindCommand,
				Command: &domain.CommandAction{Argv: jsonArgv(t, tc.argv)}, Repeat: 1,
			}}}
			_, err = finishPlan(t, tp, &crafted, nil)
			if err == nil || !strings.Contains(err.Error(), "forbidden_action") || !strings.Contains(err.Error(), tc.rule) {
				t.Fatalf("finish err = %v, want forbidden_action %s", err, tc.rule)
			}
		})
	}
}

func jsonArgv(t *testing.T, raw string) []string {
	t.Helper()
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil {
		t.Fatal(err)
	}
	return argv
}

func TestPlanDynamicSensitiveReadRejected(t *testing.T) {
	cases := []string{
		`["cat",".env*"]`,
		`["cat","/etc/shad{w,}"]`,
		`["file","-m.env","/etc/hosts"]`,
	}
	for _, argv := range cases {
		t.Run(argv, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("dynamic")
			before, _ := json.Marshal(draft)
			_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":`+argv+`}}]}`)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") ||
				!strings.Contains(err.Error(), "sensitive-read-dynamic") {
				t.Fatalf("err = %v, want script_action_required sensitive-read-dynamic", err)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
		})
	}
}

func TestSudoWritePreconditionsUseEffectiveUser(t *testing.T) {
	const path = "/etc/ssl/private/site.conf"
	pathPre := domain.Precondition{Kind: "write_path", Target: path, User: "root"}
	identityPre := domain.Precondition{Kind: "write_identity", Target: path, User: "root"}
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: target.PreconditionCommand(pathPre).Argv, Result: target.Result{Stdout: []byte(path + "\n")}},
		{Argv: target.PreconditionCommand(identityPre).Argv, Result: target.Result{Stdout: []byte(target.WriteIdentityMissing + "\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("sudo write")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["sudo","-n","tee","`+path+`"],"stdin":"x\n"}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	pre := plan.Actions[0].Preview.Preconditions
	wp := preconditionsOfKind(pre, "write_path")
	wi := preconditionsOfKind(pre, "write_identity")
	writable := preconditionsOfKind(pre, "writable")
	if len(wp) != 1 || wp[0].User != "root" || wp[0].Target != path || wp[0].Expected != path || !wp[0].OK {
		t.Fatalf("write_path = %+v", wp)
	}
	if len(wi) != 1 || wi[0].User != "root" || wi[0].Target != path || wi[0].Expected != "missing" || !wi[0].OK {
		t.Fatalf("write_identity = %+v", wi)
	}
	if len(writable) != 1 || writable[0].User != "root" || !writable[0].OK {
		t.Fatalf("writable = %+v", writable)
	}
	for _, want := range [][]string{target.PreconditionCommand(pathPre).Argv, target.PreconditionCommand(identityPre).Argv} {
		if !callsContainArgv(tp.stub.ReadCalls(), want) {
			t.Fatalf("target calls missing %v: %+v", want, tp.stub.ReadCalls())
		}
	}
}

func TestSudoSymlinkInRootOnlyDirResolvedAndFailClosed(t *testing.T) {
	t.Run("sudo symlink resolves protected target", func(t *testing.T) {
		const link = "/root/link"
		const real = "/etc/sudoers"
		pathPre := domain.Precondition{Kind: "write_path", Target: link, User: "root"}
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: target.PreconditionCommand(pathPre).Argv, Result: target.Result{Stdout: []byte(real + "\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("root link")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","-n","tee","`+link+`"],"stdin":"x\n"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
			t.Fatalf("err = %v, want forbidden_action", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("unresolved readlink fails closed", func(t *testing.T) {
		const path = "/tmp/unresolved-write"
		pathPre := domain.Precondition{Kind: "write_path", Target: path}
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: target.PreconditionCommand(pathPre).Argv, Result: target.Result{ExitCode: 1, Stderr: []byte("cannot resolve\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("unresolved")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","`+path+`"],"stdin":"x\n"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "resolve write path") {
			t.Fatalf("err = %v, want fail-closed resolve error", err)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
}

func TestWriteChainCanonicalSymlinkRejected(t *testing.T) {
	const link = "/tmp/chain-link"
	const real = "/tmp/chain-real"
	pathPre := domain.Precondition{Kind: "write_path", Target: link}
	entries := []target.ScriptedEntry{
		{Argv: target.PreconditionCommand(pathPre).Argv, Result: target.Result{Stdout: []byte(real + "\n")}},
	}
	payload := `{"actions":[
		{"kind":"command","command":{"argv":["tee","` + real + `"],"stdin":"a"}},
		{"kind":"command","command":{"argv":["tee","` + link + `"],"stdin":"b"}}
	]}`
	tp := newTestPlanner(t, entries, defaultLimits())
	draft := tp.planner.StartDraft("canonical chain")
	before, _ := json.Marshal(draft)
	_, err := addActions(t, tp, &draft, nil, payload)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("add err = %v, want script_action_required", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed: %s", after)
	}
	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{
		{Index: 1, Kind: domain.ActionKindCommand, Command: &domain.CommandAction{Argv: []string{"tee", real}, Stdin: "a"}, Repeat: 1},
		{Index: 2, Kind: domain.ActionKindCommand, Command: &domain.CommandAction{Argv: []string{"tee", link}, Stdin: "b"}, Repeat: 1},
	}}
	_, err = finishPlan(t, tp, &crafted, nil)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("finish err = %v, want script_action_required", err)
	}
}

func TestCommandWritePreconditionsCanonicalParentSymlink(t *testing.T) {
	const targetPath = "/tmp/linkdir/site.conf"
	const canonical = "/opt/real/site.conf"
	pathPre := domain.Precondition{Kind: "write_path", Target: targetPath}
	identityPre := domain.Precondition{Kind: "write_identity", Target: targetPath}
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: target.PreconditionCommand(pathPre).Argv, Result: target.Result{Stdout: []byte(canonical + "\n")}},
		{Argv: target.PreconditionCommand(identityPre).Argv, Result: target.Result{Stdout: []byte(target.WriteIdentityMissing + "\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("parent link")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["tee","`+targetPath+`"],"stdin":"x\n"}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	wp := preconditionsOfKind(preview.Preconditions, "write_path")
	wi := preconditionsOfKind(preview.Preconditions, "write_identity")
	if len(wp) != 1 || wp[0].Target != targetPath || wp[0].Expected != canonical || !wp[0].OK {
		t.Fatalf("write_path = %+v, want canonical %s", wp, canonical)
	}
	if len(wi) != 1 || wi[0].Target != targetPath || wi[0].Expected != "missing" || !wi[0].OK {
		t.Fatalf("write_identity = %+v", wi)
	}
	if !containsString(preview.WritePaths, targetPath) || !containsString(preview.WritePaths, canonical) {
		t.Fatalf("write paths = %v", preview.WritePaths)
	}
}

func TestRepeatGreaterThanOneRejectedForWriteActions(t *testing.T) {
	t.Run("command add and finish", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("repeat write")
		before, _ := json.Marshal(draft)
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","/tmp/repeat-x"],"stdin":"x"},"repeat":2}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("add err = %v, want script_action_required", err)
		}
		after, _ := json.Marshal(draft)
		if string(after) != string(before) {
			t.Fatalf("draft changed: %s", after)
		}
		crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"tee", "/tmp/repeat-x"}, Stdin: "x"}, Repeat: 2,
		}}}
		_, err = finishPlan(t, tp, &crafted, nil)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("finish err = %v, want script_action_required", err)
		}
	})
	t.Run("file_write schema", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("repeat file")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"file_write","file":{"path":"/tmp/repeat-f","content":"x"},"repeat":2}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "schema_error") {
			t.Fatalf("add err = %v, want schema_error", err)
		}
		crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindFileWrite,
			File: &domain.FileAction{Path: "/tmp/repeat-f", Content: "x"}, Repeat: 2,
		}}}
		_, err = finishPlan(t, tp, &crafted, nil)
		if err == nil || !strings.Contains(err.Error(), "schema_error") {
			t.Fatalf("finish err = %v, want schema_error", err)
		}
	})
}

func TestSpeculativeCopyCandidateUnresolvedAllowed(t *testing.T) {
	const dest = "/tmp/wrv-newdest"
	const candidate = "/tmp/wrv-newdest/candidate-src.txt"
	pathPre := domain.Precondition{Kind: "write_path", Target: candidate}
	tp := newTestPlanner(t, []target.ScriptedEntry{{
		Argv:   target.PreconditionCommand(pathPre).Argv,
		Result: target.Result{ExitCode: 1, Stderr: []byte("readlink: missing parent\n")},
	}}, defaultLimits())
	draft := tp.planner.StartDraft("cp new dest")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["cp","/tmp/candidate-src.txt","`+dest+`"]}}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := finishPlan(t, tp, &draft, nil); err != nil {
		t.Fatal(err)
	}
}

func callsContainArgv(calls []target.Command, want []string) bool {
	for _, call := range calls {
		if len(call.Argv) == len(want) {
			match := true
			for i := range want {
				if call.Argv[i] != want[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

func assertPrivateBackup(t *testing.T, backupsRoot, backupPath string) {
	t.Helper()
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup %s: %v", backupPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup %s mode = %o, want 600", backupPath, perm)
	}
	for dir := filepath.Dir(backupPath); ; dir = filepath.Dir(dir) {
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat backup dir %s: %v", dir, err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("backup dir %s mode = %o, want 700", dir, perm)
		}
		if dir == backupsRoot {
			break
		}
		if dir == filepath.Dir(dir) {
			t.Fatalf("backup %s is not under %s", backupPath, backupsRoot)
		}
	}
}
