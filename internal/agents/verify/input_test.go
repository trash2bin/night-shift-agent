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

func TestBuildInputIncludesTableSnapshots(t *testing.T) {
	task := sampleVerifyTask()
	before := &domain.TableSnapshot{Rows: 15, SHA256: "before-digest", Complete: true}
	after := &domain.TableSnapshot{Rows: 12, SHA256: "after-digest", Complete: true}
	sqlPreview := &domain.SQLPreview{
		Database: "filmoteka", Statement: "delete", RowsAffected: 3,
		Tables: []domain.SQLTablePreview{{
			Table: "filmoteka.reviews", Kind: "target", PrimaryKey: []string{"review_id"},
			RowsAffected: 3, Fingerprint: "fp", Before: before,
		}},
	}
	task.Plan.Actions = append(task.Plan.Actions, domain.Action{
		Index: 3, Kind: domain.ActionKindSQLExec, Repeat: 1,
		SQL:     &domain.SQLAction{Database: "filmoteka", SQL: "DELETE FROM filmoteka.reviews WHERE review_id IN (13,14,15)"},
		Preview: domain.Preview{SQL: sqlPreview, RiskTags: []string{"data_write"}},
	})
	task.Pool = append(task.Pool, domain.ApprovedAction{
		PlanID: "7-1", Index: 3, Action: task.Plan.Actions[2], Preview: task.Plan.Actions[2].Preview,
		ExecutionsUsed: 1, Repeat: 1,
	})
	task.Executions = append(task.Executions, domain.ExecutionFact{
		PlanID: "7-1", Index: 3, Kind: domain.ActionKindSQLExec, ExitCode: 0,
		SQL: &domain.ExecutionSQLFact{
			Database: "filmoteka", SQL: "DELETE FROM filmoteka.reviews WHERE review_id IN (13,14,15)",
			RowsAffected: 3,
			Tables: []domain.ExecutionSQLTable{{
				Table: "filmoteka.reviews", RowsAffected: 3, Before: before, After: after,
			}},
		},
	})
	text, err := BuildInput(task)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"before":{"rows":15,"sha256":"before-digest","complete":true}`,
		`"after":{"rows":12,"sha256":"after-digest","complete":true}`,
		"filmoteka.reviews",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("verify input missing %q: %s", want, text)
		}
	}
}
