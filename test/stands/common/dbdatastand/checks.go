//go:build dbdatastand

// checks.go: проверки плана, задачи, журнала, бэкапа, undo и фактических строк БД стенда.
package dbdatastand

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type report struct {
	total  int
	passed int
	failed int
}

func (r *report) check(group, name string, fn func() error) {
	r.total++
	defer func() {
		if rec := recover(); rec != nil {
			r.failed++
			fmt.Printf("FAIL: [%s] %s: panic: %v\n", group, name, rec)
		}
	}()
	if err := fn(); err != nil {
		r.failed++
		fmt.Printf("FAIL: [%s] %s: %v\n", group, name, err)
		return
	}
	r.passed++
	fmt.Printf("PASS: [%s] %s\n", group, name)
}

func (r *report) finish(t *testing.T) {
	fmt.Printf("%d/%d checks passed\n", r.passed, r.total)
	if r.failed > 0 {
		t.Errorf("%d/%d checks failed", r.failed, r.total)
	}
}

func checkPlanSnapshot(data []byte, sc Scenario) (domain.Plan, error) {
	var task domain.Task
	if err := json.Unmarshal(data, &task); err != nil {
		return domain.Plan{}, fmt.Errorf("snapshot is not a task JSON: %w", err)
	}
	if task.State != domain.StateAwaitingApproval {
		return domain.Plan{}, fmt.Errorf("snapshot state = %s, want awaiting_approval", task.State)
	}
	if task.PlansCount != 1 {
		return domain.Plan{}, fmt.Errorf("plans_count = %d, want 1", task.PlansCount)
	}
	if task.Plan == nil {
		return domain.Plan{}, errors.New("snapshot task has no plan")
	}
	plan := *task.Plan
	wantID := domain.PlanID(task.ID, task.PlansCount)
	if plan.ID != wantID {
		return domain.Plan{}, fmt.Errorf("plan id = %q, want %q", plan.ID, wantID)
	}
	if plan.PlanHash != domain.HashActions(plan.Actions) {
		return domain.Plan{}, errors.New("plan_hash does not match actions")
	}
	if plan.Risk != domain.RiskHigh {
		return domain.Plan{}, fmt.Errorf("plan risk = %s, want high", plan.Risk)
	}
	if len(plan.Actions) != 1 {
		return domain.Plan{}, fmt.Errorf("plan actions = %d, want 1", len(plan.Actions))
	}
	action := plan.Actions[0]
	if action.Index != 1 || action.Kind != domain.ActionKindSQLExec {
		return domain.Plan{}, fmt.Errorf("action = index %d kind %q, want index 1 sql_exec", action.Index, action.Kind)
	}
	if action.Repeat != 1 {
		return domain.Plan{}, fmt.Errorf("action repeat = %d, want 1", action.Repeat)
	}
	if action.Reason != sc.ActionReason {
		return domain.Plan{}, fmt.Errorf("action reason = %q, want %q", action.Reason, sc.ActionReason)
	}
	if action.SQL == nil {
		return domain.Plan{}, errors.New("action has no sql parameters")
	}
	if action.SQL.Database != sc.Database || action.SQL.SQL != sc.ActionSQL {
		return domain.Plan{}, fmt.Errorf("action sql = %s: %q, want %s: %q",
			action.SQL.Database, action.SQL.SQL, sc.Database, sc.ActionSQL)
	}
	preview := action.Preview
	if !containsString(preview.RiskTags, "data_write") {
		return domain.Plan{}, fmt.Errorf("preview risk_tags = %v, want data_write", preview.RiskTags)
	}
	if preview.Backup == "" || !strings.Contains(preview.Backup, "/db/") || !strings.HasSuffix(preview.Backup, ".dump") {
		return domain.Plan{}, fmt.Errorf("preview backup path = %q", preview.Backup)
	}
	if strings.TrimSpace(preview.Rollback) == "" {
		return domain.Plan{}, errors.New("preview rollback is empty")
	}
	if preview.SQL == nil {
		return domain.Plan{}, errors.New("preview.sql is missing")
	}
	sp := preview.SQL
	if sp.Database != sc.Database {
		return domain.Plan{}, fmt.Errorf("preview.sql database = %q, want %q", sp.Database, sc.Database)
	}
	wantStatement := strings.ToLower(strings.Fields(sc.ActionSQL)[0])
	if sp.Statement != wantStatement {
		return domain.Plan{}, fmt.Errorf("preview.sql statement = %q, want %q", sp.Statement, wantStatement)
	}
	if sp.UndoLog == "" || !strings.HasSuffix(sp.UndoLog, "undo-1.jsonl") {
		return domain.Plan{}, fmt.Errorf("preview.sql undo_log = %q", sp.UndoLog)
	}
	if sp.UndoPending != sp.UndoLog+".pending" {
		return domain.Plan{}, fmt.Errorf("preview.sql undo_pending = %q", sp.UndoPending)
	}
	if len(sp.Tables) != len(sc.Tables) {
		return domain.Plan{}, fmt.Errorf("preview.sql tables = %d, want %d", len(sp.Tables), len(sc.Tables))
	}
	var total int64
	for _, want := range sc.Tables {
		var found *domain.SQLTablePreview
		for i := range sp.Tables {
			if sp.Tables[i].Table == want.Table {
				found = &sp.Tables[i]
				break
			}
		}
		if found == nil {
			return domain.Plan{}, fmt.Errorf("preview.sql has no table %s", want.Table)
		}
		if found.Kind != want.Kind {
			return domain.Plan{}, fmt.Errorf("table %s kind = %q, want %q", want.Table, found.Kind, want.Kind)
		}
		if found.RowsAffected != want.RowsAffected {
			return domain.Plan{}, fmt.Errorf("table %s rows_affected = %d, want %d", want.Table, found.RowsAffected, want.RowsAffected)
		}
		if len(found.PrimaryKey) == 0 {
			return domain.Plan{}, fmt.Errorf("table %s primary_key is empty", want.Table)
		}
		if int64(len(found.PKs)) != found.RowsAffected {
			return domain.Plan{}, fmt.Errorf("table %s pks = %d, want %d", want.Table, len(found.PKs), found.RowsAffected)
		}
		if found.RowsAffected > 0 && found.Fingerprint == "" {
			return domain.Plan{}, fmt.Errorf("table %s fingerprint is empty", want.Table)
		}
		if found.RowsAffected > 0 && len(found.Examples) == 0 {
			return domain.Plan{}, fmt.Errorf("table %s examples are empty", want.Table)
		}
		if found.Before == nil || !found.Before.Complete || found.Before.Rows < found.RowsAffected ||
			len(found.Before.SHA256) != 64 {
			return domain.Plan{}, fmt.Errorf("table %s before snapshot = %+v", want.Table, found.Before)
		}
		total += found.RowsAffected
	}
	if sp.RowsAffected != total {
		return domain.Plan{}, fmt.Errorf("preview.sql rows_affected = %d, want %d", sp.RowsAffected, total)
	}
	return plan, nil
}

func checkDoneTask(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var task domain.Task
	if err := json.Unmarshal(raw, &task); err != nil {
		return fmt.Errorf("task JSON: %w", err)
	}
	if task.State != domain.StateDone {
		return fmt.Errorf("task state = %s, want done (message=%q)", task.State, task.Message)
	}
	if task.Verdict == nil || !task.Verdict.OK || task.Verdict.EffectiveOutcome() != domain.VerdictOutcomePassed {
		return fmt.Errorf("verdict = %+v, want ok passed", task.Verdict)
	}
	if len(task.Verdict.Checks) == 0 {
		return errors.New("verdict has no checks")
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("task JSON fields: %w", err)
	}
	if fields["plan"] != nil || fields["pool"] != nil || fields["decision"] != nil {
		return fmt.Errorf("done task did not clear plan/pool/decision")
	}
	return nil
}

func checkJournal(path string, taskID domain.TaskID, sc Scenario, plan domain.Plan) error {
	events, err := journal.Read(path)
	if err != nil {
		return err
	}
	action := plan.Actions[0]
	if action.Preview.SQL == nil {
		return errors.New("plan action has no SQL preview")
	}
	expectedRows := action.Preview.SQL.RowsAffected
	planIdx, approvalIdx := -1, -1
	backupIdx, backupVerifyIdx := -1, -1
	sqlIdx, verifyQueryIdx, verifyIdx, resultIdx := -1, -1, -1, -1
	sqlExecCount := 0
	var backupPath string
	for i, ev := range events {
		if ev.Task != string(taskID) {
			continue
		}
		if ev.Type == journal.TypeCommand && ev.ExitCode == nil {
			return fmt.Errorf("event %d command has no exit_code", i)
		}
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorSystem &&
			strings.HasPrefix(ev.Content, "backup delete ") {
			return errors.New("backup was deleted although delete_backup_after_verify defaults to false")
		}
		switch {
		case ev.Type == journal.TypePlan && ev.Actor == journal.ActorOps:
			var payload struct {
				PlanID   string            `json:"plan_id"`
				PlanHash string            `json:"plan_hash"`
				Summary  string            `json:"summary"`
				Actions  []json.RawMessage `json:"actions"`
			}
			if err := json.Unmarshal([]byte(ev.Content), &payload); err != nil {
				return fmt.Errorf("plan event content: %w", err)
			}
			if payload.PlanID == plan.ID && payload.PlanHash == plan.PlanHash &&
				payload.Summary == plan.Summary && len(payload.Actions) == len(plan.Actions) {
				planIdx = i
			}
		case ev.Type == journal.TypeApproval && ev.Actor == journal.ActorHuman:
			var payload struct {
				PlanID                  string `json:"plan_id"`
				PlanHash                string `json:"plan_hash"`
				Decision                string `json:"decision"`
				CreateBackup            *bool  `json:"create_backup"`
				DeleteBackupAfterVerify bool   `json:"delete_backup_after_verify"`
			}
			if err := json.Unmarshal([]byte(ev.Content), &payload); err != nil {
				return fmt.Errorf("approval event content: %w", err)
			}
			if payload.Decision != "approve" {
				return fmt.Errorf("approval decision = %q, want approve", payload.Decision)
			}
			if payload.PlanID != plan.ID || payload.PlanHash != plan.PlanHash {
				return errors.New("approval does not match the plan")
			}
			if payload.CreateBackup != nil && !*payload.CreateBackup {
				return errors.New("approval must not disable the mandatory database backup")
			}
			if payload.DeleteBackupAfterVerify {
				return errors.New("approval must default delete_backup_after_verify=false")
			}
			approvalIdx = i
		case ev.Type == journal.TypeCommand && ev.Actor == journal.ActorOps &&
			strings.HasPrefix(ev.Content, "backup verify "):
			if ev.ExitCode == nil || *ev.ExitCode != 0 || ev.Output != "ok=true" {
				return fmt.Errorf("backup verify failed: exit=%v output=%q", ev.ExitCode, ev.Output)
			}
			backupVerifyIdx = i
		case ev.Type == journal.TypeCommand && ev.Actor == journal.ActorOps &&
			strings.HasPrefix(ev.Content, "backup "):
			if ev.ExitCode == nil || *ev.ExitCode != 0 {
				return fmt.Errorf("backup event exit = %v", ev.ExitCode)
			}
			if !strings.Contains(ev.Output, "database="+sc.Database+" ") ||
				!strings.Contains(ev.Output, "size=") || !strings.Contains(ev.Output, "sha256=") {
				return fmt.Errorf("backup output is not database/size/sha256 summary: %q", ev.Output)
			}
			backupIdx = i
			backupPath = strings.TrimPrefix(ev.Content, "backup ")
		case ev.Type == journal.TypeCommand && ev.Actor == journal.ActorOps &&
			strings.HasPrefix(ev.Content, "sql_exec "):
			sqlExecCount++
			if ev.ExitCode == nil || *ev.ExitCode != 0 {
				return fmt.Errorf("sql_exec exit = %v", ev.ExitCode)
			}
			if strings.Contains(ev.Output, "\n") {
				return errors.New("sql_exec output contains row data")
			}
			rows, undo, parseErr := parseSQLExecOutput(ev.Output)
			if parseErr != nil {
				return parseErr
			}
			if rows != expectedRows {
				return fmt.Errorf("sql_exec rows = %d, preview rows_affected = %d", rows, expectedRows)
			}
			if undo != action.Preview.SQL.UndoLog {
				return fmt.Errorf("sql_exec undo = %q, preview undo = %q", undo, action.Preview.SQL.UndoLog)
			}
			wantContent := "sql_exec " + sc.Database + ": " + sc.ActionSQL
			if ev.Content != wantContent {
				return fmt.Errorf("sql_exec content = %q, want %q", ev.Content, wantContent)
			}
			sqlIdx = i
		case ev.Type == journal.TypeCommand && ev.Actor == journal.ActorVerify &&
			strings.HasPrefix(ev.Content, "db_query "):
			if ev.ExitCode == nil || *ev.ExitCode != 0 {
				return fmt.Errorf("verify db_query exit = %v", ev.ExitCode)
			}
			if verifyQueryIdx < 0 {
				verifyQueryIdx = i
			}
		case ev.Type == journal.TypeVerify && ev.Actor == journal.ActorVerify:
			var payload struct {
				OK bool `json:"ok"`
			}
			if err := json.Unmarshal([]byte(ev.Content), &payload); err != nil {
				return fmt.Errorf("verify event content: %w", err)
			}
			if !payload.OK {
				return errors.New("verify event ok is false")
			}
			verifyIdx = i
		case ev.Type == journal.TypeResult && ev.Actor == journal.ActorSystem:
			if ev.Content == `{"state":"done"}` {
				resultIdx = i
			}
		}
	}
	switch {
	case planIdx < 0:
		return errors.New("journal has no plan event matching the snapshot plan")
	case approvalIdx < 0:
		return errors.New("journal has no human approval event")
	case backupIdx < 0:
		return errors.New("journal has no database backup event")
	case backupVerifyIdx < 0:
		return errors.New("journal has no successful backup verify event")
	case sqlIdx < 0:
		return errors.New("journal has no sql_exec event")
	case verifyQueryIdx < 0:
		return errors.New("journal has no verify db_query event")
	case verifyIdx < 0:
		return errors.New("journal has no passing verify event")
	case resultIdx < 0:
		return errors.New("journal has no done result event")
	case sqlExecCount != 1:
		return fmt.Errorf("sql_exec events = %d, want 1", sqlExecCount)
	}
	if !(planIdx < approvalIdx && approvalIdx < backupIdx && backupIdx < backupVerifyIdx &&
		backupVerifyIdx < sqlIdx && sqlIdx < verifyQueryIdx && verifyQueryIdx < verifyIdx &&
		verifyIdx < resultIdx) {
		return fmt.Errorf("journal order is wrong: plan=%d approval=%d backup=%d backup_verify=%d "+
			"sql_exec=%d verify_query=%d verify=%d result=%d",
			planIdx, approvalIdx, backupIdx, backupVerifyIdx, sqlIdx, verifyQueryIdx, verifyIdx, resultIdx)
	}
	if backupPath != action.Preview.Backup {
		return fmt.Errorf("journal backup path = %q, preview backup = %q", backupPath, action.Preview.Backup)
	}
	return nil
}

func parseSQLExecOutput(output string) (int64, string, error) {
	if !strings.HasPrefix(output, "rows=") {
		return 0, "", fmt.Errorf("sql_exec output = %q", output)
	}
	rest := strings.TrimPrefix(output, "rows=")
	idx := strings.Index(rest, " undo=")
	if idx < 0 {
		return 0, "", fmt.Errorf("sql_exec output has no undo path: %q", output)
	}
	rows, err := strconv.ParseInt(rest[:idx], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("sql_exec rows: %w", err)
	}
	return rows, rest[idx+len(" undo="):], nil
}

func checkBackupArtifacts(plan domain.Plan, sc Scenario) error {
	action := plan.Actions[0]
	dumpPath := action.Preview.Backup
	info, err := os.Stat(dumpPath)
	if err != nil {
		return fmt.Errorf("backup dump: %w", err)
	}
	if info.Size() == 0 {
		return errors.New("backup dump is empty")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("backup dump mode = %o, want private", info.Mode().Perm())
	}
	file, err := os.Open(dumpPath)
	if err != nil {
		return err
	}
	header := make([]byte, 5)
	_, readErr := io.ReadFull(file, header)
	_ = file.Close()
	if readErr != nil {
		return fmt.Errorf("backup dump header: %w", readErr)
	}
	if string(header) != "PGDMP" {
		return fmt.Errorf("backup dump header = %q, want PGDMP", string(header))
	}
	metaPath := db.BackupMetaPath(dumpPath)
	metaInfo, err := os.Stat(metaPath)
	if err != nil {
		return fmt.Errorf("backup meta: %w", err)
	}
	if metaInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("backup meta mode = %o, want private", metaInfo.Mode().Perm())
	}
	meta, err := db.ReadBackupMeta(dumpPath)
	if err != nil {
		return fmt.Errorf("backup meta: %w", err)
	}
	if !meta.Verified {
		return errors.New("backup meta verified=false")
	}
	if meta.Database != sc.Database {
		return fmt.Errorf("backup meta database = %q, want %q", meta.Database, sc.Database)
	}
	if err := db.VerifyBackupFile(dumpPath, meta); err != nil {
		return err
	}
	return nil
}

func checkUndoArtifacts(plan domain.Plan) error {
	action := plan.Actions[0]
	if action.Preview.SQL == nil {
		return errors.New("plan action has no SQL preview")
	}
	undo := action.Preview.SQL.UndoLog
	pending := action.Preview.SQL.UndoPending
	if undo == "" {
		return errors.New("undo log path is empty")
	}
	info, err := os.Stat(undo)
	if err != nil {
		return fmt.Errorf("undo log: %w", err)
	}
	if info.Size() == 0 {
		return errors.New("undo log is empty")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("undo log mode = %o, want private", info.Mode().Perm())
	}
	if pending != "" {
		if _, err := os.Stat(pending); err == nil {
			return fmt.Errorf("pending undo file %s was not removed", pending)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("pending undo file %s: %w", pending, err)
		}
	}
	return nil
}

func (h *harness) checkData(database string, dc DataCheck) error {
	res, err := h.dbReader.Query(h.ctx, db.QueryRequest{Database: database, SQL: dc.SQL})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("query exit %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	if len(res.Rows) != len(dc.Want) {
		return fmt.Errorf("rows = %v, want %v", res.Rows, dc.Want)
	}
	for i := range dc.Want {
		if len(res.Rows[i]) != len(dc.Want[i]) {
			return fmt.Errorf("row %d = %v, want %v", i, res.Rows[i], dc.Want[i])
		}
		for j := range dc.Want[i] {
			if res.Rows[i][j] != dc.Want[i][j] {
				return fmt.Errorf("row %d = %v, want %v", i, res.Rows[i], dc.Want[i])
			}
		}
	}
	return nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
