// events_test.go: проверка точных actor, type и content всех девяти типов событий.
package journal

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestTaskEvent(t *testing.T) {
	ev := NewTaskEvent("7", domain.StateAwaitingApproval)
	assertEvent(t, ev, ActorSystem, TypeTask, "state=awaiting_approval")
	if ev.Task != "7" || ev.Text != "" {
		t.Errorf("task = %q text=%q", ev.Task, ev.Text)
	}
	created := NewTaskCreatedEvent("7", domain.StateInvestigating, "Удали тестовых пользователей")
	assertEvent(t, created, ActorSystem, TypeTask, "state=investigating")
	if created.Text != "Удали тестовых пользователей" {
		t.Errorf("created text = %q", created.Text)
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
		`{"plan_id":"7-1","plan_hash":"abc123","summary":"Fix nginx","risk":"medium","risk_tags":[],"actions":[{"index":1,"kind":"","repeat":0},{"index":2,"kind":"","repeat":0}]}`)
}

func TestPlanEventCarriesFullActionsAndPreview(t *testing.T) {
	content := "new line\n"
	ev := NewPlanEvent("7", domain.Plan{
		ID: "7-1", Summary: strings.Repeat("s", 496), Risk: domain.RiskHigh, PlanHash: "hash",
		Actions: []domain.Action{
			{Index: 1, Kind: domain.ActionKindCommand, Reason: "reload", Repeat: 1,
				Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}},
				Preview: domain.Preview{ResolvedArgv: []string{"/usr/bin/systemctl", "restart", "nginx"},
					RiskTags: []string{"service_restart"}, Rollback: "reverse command"}},
			{Index: 2, Kind: domain.ActionKindFileWrite, Reason: "config", Repeat: 1,
				File: &domain.FileAction{Path: "/etc/nginx/site.conf", Content: content},
				Preview: domain.Preview{Diff: "--- a/site\n+++ b/site\n", Backup: "/backup/2",
					Rollback: "restore from backup", RiskTags: []string{"config_write"}}},
			{Index: 3, Kind: domain.ActionKindSQLExec, Reason: "delete", Repeat: 1,
				SQL: &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE id = 1"},
				Preview: domain.Preview{Backup: "/backup/app.dump", Rollback: "restore db",
					RiskTags: []string{"data_write"}}},
		},
	})
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"summary":"` + strings.Repeat("s", 496) + `"`,
		`"risk_tags":["service_restart","config_write","data_write"]`,
		`"argv":["/usr/bin/systemctl","restart","nginx"]`,
		`"diff":"--- a/site\n+++ b/site\n"`,
		`"sha256":"`,
		`"path":"/etc/nginx/site.conf"`,
		`"database":"app"`,
		`"sql":"DELETE FROM users WHERE id = 1"`,
		`"backup":"/backup/2"`,
		`"rollback":"restore db"`,
	} {
		if !strings.Contains(ev.Content, want) {
			t.Errorf("plan content missing %q: %s", want, ev.Content)
		}
	}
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

	fw := NewFileWriteEvent("7", "/etc/nginx/nginx.conf", 0, "size=1 sha256_before=a sha256_after=b diff_sha256=c", "/var/lib/agent/outputs/7/2.out")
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

func TestSQLJournalErrorSummaryIsShortAndSuccessUnchanged(t *testing.T) {
	failed := NewSQLExecEvent("7", "app", "DELETE FROM users WHERE id = 1", 3, 0, "", "/tmp/out", "ERROR: constraint\nsecond line")
	if failed.Output != "rows=0 undo= error=ERROR: constraint" {
		t.Fatalf("sql_exec failed output = %q", failed.Output)
	}
	queryFailed := NewDBQueryEvent("7", ActorOps, "app", "SELECT bad FROM t", 3, 0, 0, false, "/tmp/out", "ERROR: column bad does not exist")
	if queryFailed.Output != "rows=0 columns=0 truncated=false error=ERROR: column bad does not exist" {
		t.Fatalf("db_query failed output = %q", queryFailed.Output)
	}
	ok := NewDBQueryEvent("7", ActorOps, "app", "SELECT 1", 0, 1, 1, false, "/tmp/out", "ignored")
	if ok.Output != "rows=1 columns=1 truncated=false" {
		t.Fatalf("db_query success output = %q", ok.Output)
	}
	long := NewDBQueryEvent("7", ActorVerify, "app", "SELECT 1", 255, 0, 0, false, "/tmp/out", strings.Repeat("x", 300))
	if utf8.RuneCountInString(strings.TrimPrefix(long.Output, "rows=0 columns=0 truncated=false error=")) > 200 {
		t.Fatalf("long error summary = %q", long.Output)
	}
}
