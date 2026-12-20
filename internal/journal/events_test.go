// events_test.go: проверка точных actor, type и content всех девяти типов событий.
package journal

import (
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestTaskEvent(t *testing.T) {
	ev := NewTaskEvent("7", domain.StateAwaitingApproval)
	assertEvent(t, ev, ActorSystem, TypeTask, "state=awaiting_approval")
	if ev.Task != "7" {
		t.Errorf("task = %q, want 7", ev.Task)
	}
}

func TestPlanEvent(t *testing.T) {
	plan := domain.Plan{
		ID:       "7-1",
		Task:     "7",
		Summary:  "Fix nginx",
		Risk:     domain.RiskMedium,
		Actions:  []domain.Action{{Index: 1}, {Index: 2}},
		PlanHash: "abc123",
	}
	ev := NewPlanEvent("7", plan)
	assertEvent(t, ev, ActorOps, TypePlan,
		`{"plan_id":"7-1","plan_hash":"abc123","risk":"medium","actions":2}`)
}

func TestDecisionEvents(t *testing.T) {
	approval := NewApprovalEvent("7", domain.Decision{
		PlanID:   "7-1",
		PlanHash: "abc123",
		Decision: domain.DecisionReject,
		Note:     "restart after\nconfig",
	})
	assertEvent(t, approval, ActorHuman, TypeApproval,
		`{"plan_id":"7-1","plan_hash":"abc123","decision":"approve","note":"restart after config"}`)

	rejection := NewRejectionEvent("7", domain.Decision{
		PlanID:   "7-1",
		PlanHash: "abc123",
		Note:     "too risky",
	})
	assertEvent(t, rejection, ActorHuman, TypeRejection,
		`{"plan_id":"7-1","plan_hash":"abc123","decision":"reject","note":"too risky"}`)
}

func TestQuestionAndReplyEvents(t *testing.T) {
	q := NewQuestionEvent("7", "Which unit?\nnginx or php?")
	assertEvent(t, q, ActorOps, TypeQuestion, "Which unit? nginx or php?")

	r := NewReplyEvent("7", "nginx\nservice")
	assertEvent(t, r, ActorHuman, TypeReply, "nginx service")
}

func TestCommandEvents(t *testing.T) {
	cmd := NewCommandEvent("7", ActorVerify, "systemctl status\nnginx", 3, "digest", "/var/lib/agent/outputs/7/1.out")
	assertEvent(t, cmd, ActorVerify, TypeCommand, "systemctl status nginx")
	if cmd.ExitCode == nil || *cmd.ExitCode != 3 {
		t.Fatalf("exit_code = %v, want 3", cmd.ExitCode)
	}
	if cmd.Output != "digest" || cmd.OutputFile != "/var/lib/agent/outputs/7/1.out" {
		t.Fatalf("output fields = %q, %q", cmd.Output, cmd.OutputFile)
	}

	fw := NewFileWriteEvent("7", "/etc/nginx/nginx.conf", 0, "/var/lib/agent/outputs/7/2.out")
	assertEvent(t, fw, ActorOps, TypeCommand, "file_write /etc/nginx/nginx.conf")
	if fw.ExitCode == nil || *fw.ExitCode != 0 || fw.OutputFile != "/var/lib/agent/outputs/7/2.out" {
		t.Fatalf("file_write fields = %+v", fw)
	}

	backup := NewBackupEvent("7", "/var/lib/agent/backups/7/1/1/original", 42, "deadbeef", 0)
	assertEvent(t, backup, ActorOps, TypeCommand, "backup /var/lib/agent/backups/7/1/1/original")
	if backup.Output != "size=42 sha256=deadbeef" {
		t.Fatalf("backup output = %q", backup.Output)
	}
}

func TestVerifyEvent(t *testing.T) {
	ev := NewVerifyEvent("7", domain.Verdict{
		Round: 2,
		OK:    false,
		Checks: []domain.Check{
			{Name: "nginx active", Pass: true},
			{Name: "https answers", Pass: false},
			{Name: "port listens", Pass: false},
		},
		Remarks: "nginx is\ndown",
	})
	assertEvent(t, ev, ActorVerify, TypeVerify,
		`{"round":2,"ok":false,"failed_checks":2,"remarks":"nginx is down","outcome":"failed"}`)

	unachievable := NewVerifyEvent("7", domain.Verdict{
		Round: 1, OK: false, Outcome: domain.VerdictOutcomeUnachievable, Remarks: "requires root",
	})
	assertEvent(t, unachievable, ActorVerify, TypeVerify,
		`{"round":1,"ok":false,"failed_checks":0,"remarks":"requires root","outcome":"unachievable"}`)

	passed := NewVerifyEvent("7", domain.Verdict{Round: 3, OK: true})
	assertEvent(t, passed, ActorVerify, TypeVerify,
		`{"round":3,"ok":true,"failed_checks":0,"remarks":"","outcome":"passed"}`)
}

func TestResultEvents(t *testing.T) {
	done := NewResultDoneEvent("7")
	assertEvent(t, done, ActorSystem, TypeResult, `{"state":"done"}`)

	failed := NewResultFailedEvent("7", domain.FailureInterrupted)
	assertEvent(t, failed, ActorSystem, TypeResult, `{"state":"failed","reason":"interrupted"}`)
}

func assertEvent(t *testing.T, ev Event, actor Actor, typ EventType, content string) {
	t.Helper()
	if err := ev.Validate(); err != nil {
		t.Fatalf("event invalid: %v", err)
	}
	if ev.Actor != actor || ev.Type != typ || ev.Content != content {
		t.Errorf("event = {%q, %q, %q}, want {%q, %q, %q}",
			ev.Actor, ev.Type, ev.Content, actor, typ, content)
	}
	if ev.Ts.IsZero() || ev.Ts.Location() != time.UTC {
		t.Errorf("ts = %v, want non-zero UTC", ev.Ts)
	}
}
