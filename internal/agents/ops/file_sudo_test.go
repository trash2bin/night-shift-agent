// file_sudo_test.go: схема add_actions для file_write.sudo и неизменность набора тулов.
package ops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestAddActionsFileWriteSudoSchema(t *testing.T) {
	h := newHarness(t)
	if _, err := h.call(t, "start_plan", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "add_actions", `{"actions":[
		{"kind":"file_write","file":{"path":"/tmp/root.conf","content":"x=1\n","sudo":true}}
	]}`); err != nil {
		t.Fatalf("valid sudo file_write rejected: %v", err)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft == nil || len(task.Draft.Actions) != 1 || task.Draft.Actions[0].File == nil || !task.Draft.Actions[0].File.Sudo {
		t.Fatalf("stored draft = %+v", task.Draft)
	}
	before := len(task.Draft.Actions)
	for _, tc := range []struct {
		name string
		args string
	}{
		{"invalid sudo type", `{"actions":[{"kind":"file_write","file":{"path":"/tmp/x","content":"x","sudo":"yes"}}]}`},
		{"extra file field", `{"actions":[{"kind":"file_write","file":{"path":"/tmp/x","content":"x","root":true}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.call(t, "add_actions", tc.args)
			if err == nil || !strings.HasPrefix(err.Error(), "schema_error:") {
				t.Fatalf("err = %v, want schema_error:", err)
			}
			task, getErr := h.repo.Get("7")
			if getErr != nil {
				t.Fatal(getErr)
			}
			if task.Draft == nil || len(task.Draft.Actions) != before || task.Draft.AddCalls != 1 {
				t.Fatalf("draft changed after invalid schema: %+v", task.Draft)
			}
		})
	}
}

func TestOpsPromptMentionsOptionalFileSudo(t *testing.T) {
	description := prompts.AddActionsDescription(20, 20, 10, 5)
	if !strings.Contains(description, "sudo") {
		t.Fatalf("add_actions description does not mention sudo: %q", description)
	}
}

func TestScriptedPrivilegedFileWritePlanAndExecute(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/new-root.conf"
	dirPre := domain.Precondition{Kind: "dir", Target: "/etc/nginx/conf.d", Expected: target.ExpectedDirectory, User: "root"}
	h := newHarness(t,
		target.ScriptedEntry{Argv: target.PreconditionCommand(dirPre).Argv, Result: target.Result{Stdout: []byte("directory\n")}},
		target.ScriptedEntry{Argv: []string{"sudo", "-n", "-u", "root", "/bin/bash", "-c", `cat > "$1"`, "_", filePath}, Result: target.Result{ExitCode: 0}},
	)
	task := preparePlan(t, h, `[{"kind":"file_write","file":{"path":"`+filePath+`","content":"server {}\n","sudo":true}}]`)
	if task.Plan == nil || len(task.Plan.Actions) != 1 || task.Plan.Actions[0].File == nil || !task.Plan.Actions[0].File.Sudo {
		t.Fatalf("plan = %+v", task.Plan)
	}
	approveTask(t, h, task, false)
	out, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var res executor.ExecutionResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.ExecutionsUsed != 1 {
		t.Fatalf("result = %+v", res)
	}
	execCalls := h.scripted.ExecCalls()
	if len(execCalls) != 1 || len(execCalls[0].Argv) < 5 || execCalls[0].Argv[0] != "sudo" || execCalls[0].Argv[1] != "-n" {
		t.Fatalf("exec calls = %+v", execCalls)
	}
	if string(execCalls[0].Stdin) != "server {}\n" {
		t.Fatalf("stdin = %q", execCalls[0].Stdin)
	}
	stored, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.WrittenPaths) != 1 || stored.WrittenPaths[0] != filePath {
		t.Fatalf("written paths = %v", stored.WrittenPaths)
	}
}
