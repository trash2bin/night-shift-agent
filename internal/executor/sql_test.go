// sql_test.go: sql_exec исполнение, бэкап/проверка восстановления, stale и журнал без строк данных.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type fakeDBWriter struct {
	calls      []string
	dumpRes    db.DumpResult
	dumpErr    error
	restoreRes db.RestoreResult
	restoreErr error
	execRes    db.ExecuteResult
	execErr    error
}

func (f *fakeDBWriter) Dump(_ context.Context, req db.DumpRequest) (db.DumpResult, error) {
	f.calls = append(f.calls, "dump:"+req.Path)
	if f.dumpErr != nil || !f.dumpRes.OK {
		return f.dumpRes, f.dumpErr
	}
	res := f.dumpRes
	res.Path = req.Path
	res.Database = req.Database
	if res.SHA256 == "" {
		res.SHA256 = strings.Repeat("a", 64)
	}
	return res, nil
}

func (f *fakeDBWriter) Restore(_ context.Context, req db.RestoreRequest) (db.RestoreResult, error) {
	f.calls = append(f.calls, "restore:"+req.Path)
	return f.restoreRes, f.restoreErr
}

func (f *fakeDBWriter) Execute(_ context.Context, req db.ExecuteRequest) (db.ExecuteResult, error) {
	f.calls = append(f.calls, "execute:"+req.Database)
	if f.execErr != nil {
		return f.execRes, f.execErr
	}
	if !f.execRes.Started {
		f.execRes.Started = true
	}
	return f.execRes, nil
}

func sqlAction(index int, dbName, sqlText, backupPath, undoLog string, tables []domain.SQLTablePreview) domain.Action {
	return domain.Action{
		Index:  index,
		Kind:   domain.ActionKindSQLExec,
		SQL:    &domain.SQLAction{Database: dbName, SQL: sqlText, Host: "localhost", Port: 5432},
		Reason: "data change",
		Repeat: 1,
		Preview: domain.Preview{
			Backup:   backupPath,
			Rollback: "restore database manually",
			RiskTags: []string{"data_write"},
			SQL: &domain.SQLPreview{
				Database: dbName, Statement: "delete", Tables: tables, RowsAffected: 2,
				UndoLog: undoLog, UndoPending: undoLog + ".pending",
			},
		},
	}
}

func approvedSQLTask(t *testing.T, action domain.Action) domain.Task {
	t.Helper()
	return newApprovedTask(t, "7", []domain.Action{action})
}

func newSQLHarness(t *testing.T, fake *fakeDBWriter) (*execHarness, string) {
	t.Helper()
	h := newExecHarness(t, nil)
	h.exec.dbWriter = fake
	return h, t.TempDir()
}

func sqlTables() []domain.SQLTablePreview {
	return []domain.SQLTablePreview{
		{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2,
			PKs: []map[string]any{{"id": "1"}, {"id": "2"}}, Fingerprint: "fp", Examples: []map[string]any{{"id": "1"}}},
		{Table: "public.ledger_entries", Kind: "cascade", PrimaryKey: []string{"id"}, RowsAffected: 2,
			PKs: []map[string]any{{"id": "10"}, {"id": "11"}}, Fingerprint: "fp2", Examples: []map[string]any{{"id": "10"}}},
	}
}

func TestSQLExecBackupVerifyAndJournal(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "app.dump")
	undoPath := filepath.Join(dir, "undo-1.jsonl")
	fake := &fakeDBWriter{
		dumpRes:    db.DumpResult{OK: true, Size: 123, SHA256: strings.Repeat("b", 64)},
		restoreRes: db.RestoreResult{Verified: true, ExitCode: 0},
		execRes: db.ExecuteResult{
			ExitCode: 0, RowsAffected: 4, UndoLog: undoPath, Started: true,
			StdoutSummary: "rows=4",
			Tables: []db.ExecutedTable{
				{Table: "public.users", Kind: "target", RowsAffected: 2, PKs: []map[string]any{{"id": "1"}}, Fingerprint: "fp", UndoLog: undoPath},
				{Table: "public.ledger_entries", Kind: "cascade", RowsAffected: 2, PKs: []map[string]any{{"id": "10"}}, Fingerprint: "fp2", UndoLog: undoPath},
			},
		},
	}
	h, _ := newSQLHarness(t, fake)
	action := sqlAction(1, "app", "DELETE FROM users WHERE is_test = true", backupPath, undoPath, sqlTables())
	task := approvedSQLTask(t, action)
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 3 || !strings.HasPrefix(fake.calls[0], "dump:") ||
		!strings.HasPrefix(fake.calls[1], "restore:") || fake.calls[2] != "execute:app" {
		t.Fatalf("call order = %v (want dump, restore, execute)", fake.calls)
	}
	if res.Kind != domain.ActionKindSQLExec || res.RowsAffected != 4 || res.ExecutionsUsed != 1 ||
		res.Action.SQL == nil || res.Action.SQL.Database != "app" || res.SQL == nil ||
		len(res.SQL.Tables) != 2 || res.SQL.Database != "app" {
		t.Fatalf("result = %+v", res)
	}
	if task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("executions_used = %d", task.Pool[0].ExecutionsUsed)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	var contents []string
	for _, ev := range events {
		if ev.Type == journal.TypeCommand {
			contents = append(contents, ev.Content)
		}
	}
	if len(contents) != 3 {
		t.Fatalf("journal commands = %v", contents)
	}
	if contents[0] != "backup "+backupPath || contents[1] != "backup verify "+backupPath ||
		!strings.HasPrefix(contents[2], "sql_exec app: DELETE FROM users") {
		t.Fatalf("journal contents = %v", contents)
	}
	if !strings.Contains(events[0].Output, "database=app") || !strings.Contains(events[0].Output, "size=123") ||
		!strings.Contains(events[0].Output, "sha256="+strings.Repeat("b", 64)) {
		t.Fatalf("backup output = %q", events[0].Output)
	}
	if events[1].Output != "ok=true" || events[0].ExitCode == nil || *events[0].ExitCode != 0 {
		t.Fatalf("backup verify event = %+v", events[1])
	}
	if events[2].Output != "rows=4 undo="+undoPath || events[2].ExitCode == nil || *events[2].ExitCode != 0 {
		t.Fatalf("sql_exec event = %+v", events[2])
	}
	if events[2].OutputFile == "" {
		t.Fatal("sql_exec has no output artifact")
	}
	info, err := os.Stat(events[2].OutputFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sql artifact = %v err=%v", info, err)
	}
	if strings.Contains(events[2].Output, "alice") {
		t.Fatal("row data leaked to journal output")
	}
}

func TestSQLExecBackupFailureStopsAction(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "app.dump")
	fake := &fakeDBWriter{dumpRes: db.DumpResult{OK: false, ExitCode: 1, Stderr: "pg_dump failed"}}
	h, _ := newSQLHarness(t, fake)
	action := sqlAction(1, "app", "DELETE FROM users WHERE is_test = true", backupPath, filepath.Join(dir, "u.jsonl"), sqlTables())
	task := approvedSQLTask(t, action)
	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
		t.Fatalf("error = %v, want precondition_failed", err)
	}
	if len(fake.calls) != 1 || !strings.HasPrefix(fake.calls[0], "dump:") {
		t.Fatalf("calls = %v, want only dump", fake.calls)
	}
	if task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("executions_used changed on failed backup: %d", task.Pool[0].ExecutionsUsed)
	}
	events, _ := journal.Read(h.journalPath)
	if len(events) != 1 || !strings.HasPrefix(events[0].Content, "backup ") ||
		events[0].ExitCode == nil || *events[0].ExitCode != 1 {
		t.Fatalf("journal = %+v", events)
	}
	// restore verification failure also stops before DML
	fake = &fakeDBWriter{
		dumpRes:    db.DumpResult{OK: true, Size: 10, SHA256: strings.Repeat("c", 64)},
		restoreRes: db.RestoreResult{Verified: false, ExitCode: 1, Stderr: "restore failed"},
	}
	h, _ = newSQLHarness(t, fake)
	task = approvedSQLTask(t, action)
	_, err = h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
		t.Fatalf("restore error = %v", err)
	}
	if len(fake.calls) != 2 || task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("calls = %v used=%d", fake.calls, task.Pool[0].ExecutionsUsed)
	}
	events, _ = journal.Read(h.journalPath)
	if len(events) != 2 || events[1].Output != "ok=false" || *events[1].ExitCode != 1 {
		t.Fatalf("journal = %+v", events)
	}
}

func TestSQLExecBackupAlwaysRunsAndReuse(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "app.dump")
	undo := filepath.Join(dir, "undo.jsonl")
	execRes := db.ExecuteResult{ExitCode: 0, RowsAffected: 1, UndoLog: undo, Started: true,
		Tables: []db.ExecutedTable{{Table: "public.users", Kind: "target", RowsAffected: 1, UndoLog: undo}}}
	fake := &fakeDBWriter{dumpRes: db.DumpResult{OK: true, Size: 10, SHA256: strings.Repeat("c", 64)},
		restoreRes: db.RestoreResult{Verified: true}, execRes: execRes}
	h, _ := newSQLHarness(t, fake)
	action := sqlAction(1, "app", "UPDATE users SET bonus = 1 WHERE id = 1", backupPath, undo, sqlTables())
	// Даже старая задача с create_backup=false в JSON не может отключить бэкап.
	task := approvedSQLTask(t, action)
	if err := json.Unmarshal([]byte(`{"create_backup":false}`), task.Decision); err != nil {
		t.Fatal(err)
	}
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 3 || !strings.HasPrefix(fake.calls[0], "dump:") ||
		!strings.HasPrefix(fake.calls[1], "restore:") || fake.calls[2] != "execute:app" {
		t.Fatalf("backup must always run: calls = %v", fake.calls)
	}
	events, _ := journal.Read(h.journalPath)
	if len(events) != 3 || !strings.HasPrefix(events[0].Content, "backup ") ||
		!strings.HasPrefix(events[1].Content, "backup verify ") ||
		!strings.HasPrefix(events[2].Content, "sql_exec ") {
		t.Fatalf("journal with forced backup = %+v", events)
	}
	// reusable verified dump skips dump/restore
	content := []byte("verified-dump")
	if err := os.WriteFile(backupPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if err := db.WriteBackupMeta(backupPath, db.BackupMeta{
		SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content)),
		Database: "app", Host: "localhost", Port: 5432, Verified: true,
	}); err != nil {
		t.Fatal(err)
	}
	fake = &fakeDBWriter{execRes: execRes}
	h, _ = newSQLHarness(t, fake)
	task = approvedSQLTask(t, action)
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "execute:app" {
		t.Fatalf("reuse calls = %v", fake.calls)
	}
}

func TestSQLExecStaleAndErrors(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "app.dump")
	undo := filepath.Join(dir, "undo.jsonl")
	action := sqlAction(1, "app", "DELETE FROM users WHERE is_test = true", backupPath, undo, sqlTables())
	// missing Preview.SQL -> plan_stale without psql
	noPreview := action
	noPreview.Preview.SQL = nil
	fake := &fakeDBWriter{}
	h, _ := newSQLHarness(t, fake)
	task := approvedSQLTask(t, noPreview)
	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) || len(fake.calls) != 0 {
		t.Fatalf("missing preview error = %v calls=%v", err, fake.calls)
	}
	// stale from db.Writer
	fake = &fakeDBWriter{dumpRes: db.DumpResult{OK: true, Size: 10, SHA256: strings.Repeat("c", 64)},
		restoreRes: db.RestoreResult{Verified: true}, execRes: db.ExecuteResult{Started: true, ExitCode: 0}, execErr: &db.StaleError{Detail: "row set changed"}}
	h, _ = newSQLHarness(t, fake)
	task = approvedSQLTask(t, action)
	_, err = h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) || !strings.Contains(err.Error(), "row set changed") {
		t.Fatalf("stale error = %v", err)
	}
	if task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("stale incremented executions_used")
	}
	events, _ := journal.Read(h.journalPath)
	if len(events) != 3 || !strings.HasPrefix(events[0].Content, "backup ") ||
		!strings.HasPrefix(events[1].Content, "backup verify ") ||
		!strings.HasPrefix(events[2].Content, "sql_exec ") ||
		events[2].ExitCode == nil || *events[2].ExitCode != 0 {
		t.Fatalf("stale journal = %+v", events)
	}
	// psql timeout exit code 124 logged after mandatory backup
	fake = &fakeDBWriter{dumpRes: db.DumpResult{OK: true, Size: 10, SHA256: strings.Repeat("c", 64)},
		restoreRes: db.RestoreResult{Verified: true},
		execRes:    db.ExecuteResult{Started: true, ExitCode: 124, TimedOut: true, Stderr: "timeout"},
		execErr:    errors.New("db: sql_exec failed (exit 124)")}
	h, _ = newSQLHarness(t, fake)
	task = approvedSQLTask(t, action)
	_, err = h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err == nil || task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("timeout error=%v used=%d", err, task.Pool[0].ExecutionsUsed)
	}
	events, _ = journal.Read(h.journalPath)
	if len(events) != 3 || events[2].ExitCode == nil || *events[2].ExitCode != 124 {
		t.Fatalf("timeout journal = %+v", events)
	}
	if events[2].OutputFile == "" {
		t.Fatal("error output artifact missing")
	}
}
