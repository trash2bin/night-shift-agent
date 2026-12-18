// input_test.go: вход проверки содержит задачу, планы, факты и неисполненные действия.
package verify

import (
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func sampleVerifyTask() domain.Task {
	cmd := &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}}
	write := &domain.FileAction{Path: "/etc/nginx/site.conf", Content: "server {}"}
	plan := &domain.Plan{
		ID: "7-1", Task: "7", Summary: "restart nginx", Risk: domain.RiskHigh, PlanHash: "hash7",
		Actions: []domain.Action{
			{Index: 1, Kind: domain.ActionKindCommand, Command: cmd, Reason: "restart", Repeat: 2,
				Preview: domain.Preview{RiskTags: []string{"service_restart"}, Rollback: "reverse command: systemctl start nginx"}},
			{Index: 2, Kind: domain.ActionKindFileWrite, File: write, Reason: "update site", Repeat: 1,
				Preview: domain.Preview{Diff: "--- a\n+++ b", Backup: "/var/lib/agent/backups/7/1/2/original"}},
		},
	}
	pool := domain.ApprovedPool{
		{PlanID: "7-1", Index: 1, Action: plan.Actions[0], Preview: plan.Actions[0].Preview, ExecutionsUsed: 1, Repeat: 2},
		{PlanID: "7-1", Index: 2, Action: plan.Actions[1], Preview: plan.Actions[1].Preview, ExecutionsUsed: 0, Repeat: 1},
	}
	return domain.Task{
		ID: "7", Text: "fix nginx", State: domain.StateVerifying, Plan: plan, Pool: pool,
		OpsConversationID: "ops-conv-secret",
		Executions: []domain.ExecutionFact{{
			PlanID: "7-1", Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}},
			Reason:  "restart", Repeat: 2, ExitCode: 0, Stdout: "restarted", Stderr: "",
			Truncated: false, TimedOut: false, DurationMS: 42, ExecutionsUsed: 1, ExecutionsLimit: 2,
		}},
	}
}

func TestBuildInputIncludesTaskPlansFactsAndUnexecuted(t *testing.T) {
	task := sampleVerifyTask()
	text, err := BuildInput(task)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<untrusted-data>", "</untrusted-data>", "fix nginx", "7-1", "restart nginx",
		"systemctl", "restart", "nginx", "/etc/nginx/site.conf",
		"--- a\\n+++ b", "/var/lib/agent/backups/7/1/2/original",
		"service_restart", "reverse command", "restarted", "duration_ms\":42",
		"executions_used\":1", "executions_limit\":2",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("input missing %q: %s", want, text)
		}
	}
	input := InputForTask(task)
	if len(input.Plans) != 1 || len(input.Plans[0].Actions) != 2 ||
		len(input.Executions) != 1 || len(input.Unexecuted) != 1 || input.Unexecuted[0].Index != 2 ||
		len(input.Incomplete) != 1 || input.Incomplete[0].Index != 1 ||
		input.Executions[0].Kind != domain.ActionKindCommand || input.Executions[0].Command == nil {
		t.Fatalf("input structure = %+v", input)
	}
	if strings.Contains(text, "ops-conv-secret") {
		t.Fatal("ops conversation leaked into verify input")
	}
}

func TestRejectionMessageCarriesRemarksAndFailedChecksOnly(t *testing.T) {
	msg := RejectionMessage(domain.Verdict{
		OK: false, Remarks: "service still down",
		Checks: []domain.Check{
			{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false},
			{Name: "config syntax", Expected: "ok", Actual: "ok", Pass: true},
		},
	})
	if !strings.HasPrefix(msg, "<untrusted-data>") ||
		!strings.Contains(msg, "service still down") ||
		!strings.Contains(msg, "nginx active") ||
		strings.Contains(msg, "config syntax") {
		t.Fatalf("rejection message = %s", msg)
	}
}
