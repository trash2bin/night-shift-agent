// sql_test.go: решение по бэкапу, два чекбокса, журнал approval и очистка после verify.
package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func sqlPlan(id domain.TaskID, seq int, backup, undo, pending string) domain.Plan {
	action := domain.Action{
		Index: 1, Kind: domain.ActionKindSQLExec,
		SQL:    &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE is_test = true"},
		Reason: "delete test users", Repeat: 1,
		Preview: domain.Preview{
			Backup: backup, Rollback: "restore manually", RiskTags: []string{"data_write"},
			SQL: &domain.SQLPreview{
				Database: "app", Statement: "delete", RowsAffected: 2,
				UndoLog: undo, UndoPending: pending,
				Tables: []domain.SQLTablePreview{{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2}},
			},
		},
	}
	planID := ""
	if id != "" {
		planID = domain.PlanID(id, seq)
	}
	return domain.Plan{
		ID: planID, Task: id, Summary: "delete test users", Risk: domain.RiskHigh,
		Actions: []domain.Action{action}, PlanHash: domain.HashActions([]domain.Action{action}),
	}
}

func seedSQLAwaiting(t *testing.T, h *serviceHarness, plan domain.Plan) domain.TaskID {
	t.Helper()
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "delete test users from database")
	if err != nil {
		t.Fatal(err)
	}
	plan.Task = id
	if plan.ID == "" {
		plan.ID = domain.PlanID(id, 1)
	}
	h.seedAwaitingPlan(t, id, plan)
	return id
}

func journalContents(events []journal.Event) []journal.Event {
	out := make([]journal.Event, 0)
	for _, ev := range events {
		if ev.Type == journal.TypeApproval {
			out = append(out, ev)
		}
	}
	return out
}

func TestApproveSQLBackupMandatoryAndDeleteFlag(t *testing.T) {
	dir := t.TempDir()
	backup := filepath.Join(dir, "app.dump")
	undo := filepath.Join(dir, "undo-1.jsonl")
	h := newServiceHarness(t, nil)
	id := seedSQLAwaiting(t, h, sqlPlan("", 1, backup, undo, undo+".pending"))
	if err := h.svc.Approve(context.Background(), id, "approve note"); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.Decision == nil || task.Decision.DeleteBackupAfterVerify {
		t.Fatalf("default decision = %+v", task.Decision)
	}
	if len(task.Pool) != 1 || task.Pool[0].Action.Kind != domain.ActionKindSQLExec {
		t.Fatalf("pool = %+v", task.Pool)
	}
	approvals := journalContents(h.events(t))
	if len(approvals) != 1 {
		t.Fatalf("approval events = %+v", approvals)
	}
	var content map[string]any
	if err := json.Unmarshal([]byte(approvals[0].Content), &content); err != nil {
		t.Fatal(err)
	}
	if content["decision"] != "approve" {
		t.Fatalf("approval content = %s", approvals[0].Content)
	}
	for _, forbidden := range []string{"create_backup", "delete_backup_after_verify"} {
		if _, ok := content[forbidden]; ok {
			t.Fatalf("approval content must not contain %s: %s", forbidden, approvals[0].Content)
		}
	}
	replies := h.agent.replies()
	if len(replies) != 1 {
		t.Fatalf("replies = %+v", replies)
	}
	var payload map[string]any
	if err := json.Unmarshal(replies[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["decision"] != "approve" {
		t.Fatalf("reply payload = %s", replies[0].Payload)
	}
	if _, ok := payload["create_backup"]; ok {
		t.Fatalf("reply payload must not allow disabling backup: %s", replies[0].Payload)
	}

	// explicit delete after verify is preserved; backup cannot be disabled
	h2 := newServiceHarness(t, nil)
	id2 := seedSQLAwaiting(t, h2, sqlPlan("", 1, backup, undo, undo+".pending"))
	if err := h2.svc.ApproveWithOptions(context.Background(), id2, "delete after", ApproveOptions{
		DeleteBackupAfterVerify: true,
	}); err != nil {
		t.Fatal(err)
	}
	task2 := h2.task(t, id2)
	if !task2.Decision.DeleteBackupAfterVerify {
		t.Fatalf("explicit decision = %+v", task2.Decision)
	}
	approvals2 := journalContents(h2.events(t))
	var content2 map[string]any
	_ = json.Unmarshal([]byte(approvals2[0].Content), &content2)
	if _, ok := content2["create_backup"]; ok || content2["delete_backup_after_verify"] != true {
		t.Fatalf("explicit approval content = %s", approvals2[0].Content)
	}
	replies2 := h2.agent.replies()
	var payload2 map[string]any
	_ = json.Unmarshal(replies2[0].Payload, &payload2)
	if _, ok := payload2["create_backup"]; ok || payload2["delete_backup_after_verify"] != true {
		t.Fatalf("explicit reply payload = %s", replies2[0].Payload)
	}

	// non-SQL plan does not record backup flags
	h3 := newServiceHarness(t, nil)
	id3, err := h3.svc.Create(context.Background(), "restart nginx")
	if err != nil {
		t.Fatal(err)
	}
	plan := samplePlan(id3, 1, sampleAction(1))
	h3.seedAwaitingPlan(t, id3, plan)
	if err := h3.svc.ApproveWithOptions(context.Background(), id3, "ok", ApproveOptions{DeleteBackupAfterVerify: true}); err != nil {
		t.Fatal(err)
	}
	task3 := h3.task(t, id3)
	if task3.Decision.DeleteBackupAfterVerify {
		t.Fatalf("flag not ignored for non-SQL plan: %+v", task3.Decision)
	}
	approvals3 := journalContents(h3.events(t))
	if strings.Contains(approvals3[0].Content, "create_backup") || strings.Contains(approvals3[0].Content, "delete_backup") {
		t.Fatalf("non-SQL approval content has backup flags: %s", approvals3[0].Content)
	}
}

func TestOldDecisionReadsAsBackupDefaults(t *testing.T) {
	var decision domain.Decision
	if err := json.Unmarshal([]byte(`{"plan_id":"7-1","plan_hash":"h","decision":"approve","note":"","create_backup":false}`), &decision); err != nil {
		t.Fatal(err)
	}
	if decision.DeleteBackupAfterVerify {
		t.Fatalf("old decision defaults = %+v", decision)
	}
	raw, _ := json.Marshal(decision)
	for _, field := range []string{"create_backup", "delete_backup_after_verify"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("decision serialized %s: %s", field, raw)
		}
	}
}

func TestVerifyPassedDeletesBackupFilesWhenFlagSet(t *testing.T) {
	dir := t.TempDir()
	backup := filepath.Join(dir, "app.dump")
	meta := backup + ".meta.json"
	undo := filepath.Join(dir, "undo-1.jsonl")
	pending := undo + ".pending"
	unrelated := filepath.Join(dir, "keep.txt")
	for _, path := range []string{backup, meta, undo, pending, unrelated} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := newServiceHarness(t, nil)
	id := seedSQLAwaiting(t, h, sqlPlan("", 1, backup, undo, pending))
	if err := h.svc.ApproveWithOptions(context.Background(), id, "delete after", ApproveOptions{DeleteBackupAfterVerify: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyModelAnswered(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(context.Background(), id, domain.Verdict{Round: 1, OK: true, Outcome: domain.VerdictOutcomePassed, Checks: []domain.Check{}}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateDone || task.Plan != nil || task.Pool != nil || task.Decision != nil {
		t.Fatalf("task after passed = %+v", task)
	}
	for _, path := range []string{backup, meta, undo, pending} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("file %s not deleted: %v", path, err)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Errorf("unrelated file deleted: %v", err)
	}
	events := h.events(t)
	var deletes []journal.Event
	for _, ev := range events {
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorSystem && strings.HasPrefix(ev.Content, "backup delete ") {
			deletes = append(deletes, ev)
		}
	}
	if len(deletes) != 4 {
		t.Fatalf("backup delete events = %d: %+v", len(deletes), deletes)
	}
	for _, ev := range deletes {
		if ev.Output != "" || ev.ExitCode == nil || *ev.ExitCode != 0 {
			t.Fatalf("delete event = %+v", ev)
		}
	}
	if events[len(events)-1].Type != journal.TypeResult || !strings.Contains(events[len(events)-1].Content, `"state":"done"`) {
		t.Fatalf("last event = %+v", events[len(events)-1])
	}
	// backup delete events precede verify and done
	verifyIdx, deleteIdx := -1, -1
	for i, ev := range events {
		if ev.Type == journal.TypeVerify {
			verifyIdx = i
		}
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorSystem && deleteIdx < 0 {
			deleteIdx = i
		}
	}
	if deleteIdx < 0 || verifyIdx < 0 || deleteIdx > verifyIdx {
		t.Fatalf("delete (%d) must precede verify (%d): %+v", deleteIdx, verifyIdx, events)
	}
}

func TestVerifyFailureOrFlagOffKeepsBackupFiles(t *testing.T) {
	cases := []struct {
		name     string
		deleteFl bool
		verdict  domain.Verdict
		terminal bool
	}{
		{"failed with delete flag", true, domain.Verdict{Round: 1, OK: false, Outcome: domain.VerdictOutcomeFailed, Checks: []domain.Check{{Name: "x", Pass: false}}}, false},
		{"unachievable with delete flag", true, domain.Verdict{Round: 1, OK: false, Outcome: domain.VerdictOutcomeUnachievable, Remarks: "not possible"}, true},
		{"passed without delete flag", false, domain.Verdict{Round: 1, OK: true, Outcome: domain.VerdictOutcomePassed}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			backup := filepath.Join(dir, "app.dump")
			undo := filepath.Join(dir, "undo-1.jsonl")
			for _, path := range []string{backup, undo} {
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h := newServiceHarness(t, nil)
			id := seedSQLAwaiting(t, h, sqlPlan("", 1, backup, undo, undo+".pending"))
			if err := h.svc.ApproveWithOptions(context.Background(), id, "note", ApproveOptions{DeleteBackupAfterVerify: tc.deleteFl}); err != nil {
				t.Fatal(err)
			}
			if err := h.svc.ApplyModelAnswered(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if err := h.svc.ApplyVerdict(context.Background(), id, tc.verdict); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{backup, undo} {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("file %s removed: %v", path, err)
				}
			}
			for _, ev := range h.events(t) {
				if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorSystem && strings.HasPrefix(ev.Content, "backup delete") {
					t.Fatalf("unexpected delete event: %+v", ev)
				}
			}
		})
	}
}

func TestVerifyPassedDeletionErrorDoesNotCancelDone(t *testing.T) {
	dir := t.TempDir()
	backup := filepath.Join(dir, "app.dump")
	// non-empty directory makes os.Remove fail
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "child"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	undo := filepath.Join(dir, "undo-1.jsonl")
	h := newServiceHarness(t, nil)
	id := seedSQLAwaiting(t, h, sqlPlan("", 1, backup, undo, undo+".pending"))
	if err := h.svc.ApproveWithOptions(context.Background(), id, "note", ApproveOptions{DeleteBackupAfterVerify: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyModelAnswered(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(context.Background(), id, domain.Verdict{Round: 1, OK: true, Outcome: domain.VerdictOutcomePassed}); err != nil {
		t.Fatal(err)
	}
	if h.task(t, id).State != domain.StateDone {
		t.Fatal("task not done after cleanup error")
	}
	foundFailed := false
	for _, ev := range h.events(t) {
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorSystem &&
			ev.Content == "backup delete "+backup && ev.ExitCode != nil && *ev.ExitCode == 1 {
			foundFailed = true
		}
	}
	if !foundFailed {
		t.Fatal("cleanup failure was not journaled with exit_code 1")
	}
}
