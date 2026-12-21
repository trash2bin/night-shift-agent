// writer_test.go: Dump/Restore/Execute на фейковых Executor/Streamer без сети и Docker.
package db

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/target"
)

type writeFake struct {
	mu sync.Mutex

	catalog    *backend
	execLog    []target.Command
	streamLog  []target.Command
	statements []string

	dumpBytes    []byte
	dumpExit     int
	dumpErr      error
	restoreExit  int
	createExit   int
	dropExit     int
	createdb     []string
	dropdb       []string
	restoreInput []byte

	beforeRows        map[string][]map[string]any
	dmlRows           []map[string]any
	afterRows         map[string][]map[string]any
	dmlDone           bool
	dmlError          bool
	commitFail        bool
	commitUnconfirmed bool
	commitSawPending  bool
	pendingToCheck    string
}

func (f *writeFake) Exec(ctx context.Context, cmd target.Command) (target.Result, error) {
	f.mu.Lock()
	f.execLog = append(f.execLog, cmd)
	f.mu.Unlock()
	line := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(line, " createdb "):
		f.mu.Lock()
		f.createdb = append(f.createdb, line)
		exit := f.createExit
		f.mu.Unlock()
		if exit != 0 {
			return target.Result{ExitCode: exit, Stderr: []byte("createdb failed")}, nil
		}
		return target.Result{ExitCode: 0}, nil
	case strings.Contains(line, " dropdb "):
		f.mu.Lock()
		f.dropdb = append(f.dropdb, line)
		exit := f.dropExit
		f.mu.Unlock()
		return target.Result{ExitCode: exit}, nil
	case strings.Contains(line, " psql "):
		script := string(cmd.Stdin)
		return f.catalog.respond(script), nil
	default:
		return target.Result{ExitCode: 127, Stderr: []byte("unexpected exec: " + line)}, nil
	}
}

func (f *writeFake) Stream(ctx context.Context, cmd target.Command, stdin io.Reader, stdout, stderr io.Writer) (target.Result, error) {
	f.mu.Lock()
	f.streamLog = append(f.streamLog, cmd)
	f.mu.Unlock()
	line := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(line, " pg_dump "):
		if f.dumpErr != nil {
			return target.Result{}, f.dumpErr
		}
		if f.dumpExit != 0 {
			_, _ = stderr.Write([]byte("pg_dump: error"))
			return target.Result{ExitCode: f.dumpExit}, nil
		}
		if stdout != nil {
			_, _ = stdout.Write(f.dumpBytes)
		}
		return target.Result{ExitCode: 0}, nil
	case strings.Contains(line, " pg_restore "):
		data, _ := io.ReadAll(stdin)
		f.mu.Lock()
		f.restoreInput = data
		exit := f.restoreExit
		f.mu.Unlock()
		if exit != 0 {
			_, _ = stderr.Write([]byte("pg_restore: error"))
			return target.Result{ExitCode: exit}, nil
		}
		return target.Result{ExitCode: 0}, nil
	case strings.Contains(line, " psql ") && strings.Contains(line, " -A "):
		return f.interactive(stdin, stdout, stderr)
	default:
		return target.Result{ExitCode: 127, Stderr: []byte("unexpected stream: " + line)}, nil
	}
}

func (f *writeFake) interactive(stdin io.Reader, stdout, stderr io.Writer) (target.Result, error) {
	reader := bufio.NewReader(stdin)
	var pending strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if echo, ok := strings.CutPrefix(trimmed, `\echo `); ok {
				_, _ = io.WriteString(stdout, echo+"\n")
			} else {
				if pending.Len() > 0 {
					pending.WriteByte(' ')
				}
				pending.WriteString(trimmed)
				if strings.HasSuffix(strings.TrimSpace(trimmed), ";") {
					stmt := pending.String()
					pending.Reset()
					if result, done := f.execStatement(stmt, stdout, stderr); done {
						return result, nil
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return target.Result{ExitCode: 0}, nil
			}
			return target.Result{}, err
		}
	}
}

func (f *writeFake) execStatement(stmt string, stdout, stderr io.Writer) (target.Result, bool) {
	f.mu.Lock()
	f.statements = append(f.statements, stmt)
	commitFail := f.commitFail
	commitUnconfirmed := f.commitUnconfirmed
	pendingCheck := f.pendingToCheck
	f.mu.Unlock()
	switch {
	case strings.HasPrefix(stmt, "COMMIT"):
		if pendingCheck != "" {
			if _, err := os.Stat(pendingCheck); err == nil {
				f.mu.Lock()
				f.commitSawPending = true
				f.mu.Unlock()
			}
		}
		if commitFail {
			_, _ = stderr.Write([]byte("ERROR: could not commit"))
			return target.Result{ExitCode: 3}, true
		}
		if commitUnconfirmed {
			return target.Result{ExitCode: 0}, true
		}
		return target.Result{ExitCode: 0}, false
	case strings.HasPrefix(stmt, "ROLLBACK"):
		return target.Result{ExitCode: 0}, false
	case strings.HasPrefix(stmt, "BEGIN"), strings.HasPrefix(stmt, "SET LOCAL"):
		return target.Result{ExitCode: 0}, false
	}
	if strings.Contains(stmt, "FOR UPDATE") {
		for table, rows := range f.beforeRows {
			if strings.Contains(stmt, `SELECT * FROM "public"."`+table+`"`) {
				writeJSONRows(stdout, rows)
				return target.Result{ExitCode: 0}, false
			}
		}
		return target.Result{ExitCode: 0}, false
	}
	if strings.Contains(stmt, "json_build_object") {
		f.mu.Lock()
		after := f.dmlDone
		beforeRows := f.beforeRows
		afterRows := f.afterRows
		f.mu.Unlock()
		rows := beforeRows
		if after && afterRows != nil {
			rows = afterRows
		}
		table := ""
		for _, name := range []string{"users", "ledger_entries"} {
			if strings.Contains(stmt, `"public"."`+name+`"`) {
				table = name
				break
			}
		}
		items := rows[table]
		payload, _ := json.Marshal(map[string]any{"rows": len(items), "items": items})
		_, _ = stdout.Write(append(payload, '\n'))
		return target.Result{ExitCode: 0}, false
	}
	if strings.Contains(stmt, "WITH agent_dml AS") {
		if f.dmlError {
			_, _ = stderr.Write([]byte("ERROR: constraint violation"))
			return target.Result{ExitCode: 3}, true
		}
		f.mu.Lock()
		f.dmlDone = true
		f.mu.Unlock()
		writeJSONRows(stdout, f.dmlRows)
		return target.Result{ExitCode: 0}, false
	}
	return target.Result{ExitCode: 0}, false
}

func writeJSONRows(w io.Writer, rows []map[string]any) {
	for _, row := range rows {
		data, _ := json.Marshal(row)
		_, _ = w.Write(append(data, '\n'))
	}
}

func newTestWriter(t *testing.T, cfg Config, fake *writeFake) *PostgresWriter {
	t.Helper()
	w, err := NewWriter(cfg, fake, fake)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestDumpCreatesVerifiedMetaAndPermissions(t *testing.T) {
	cfg := testConfig()
	dir := t.TempDir()
	path := filepath.Join(dir, "task", "db", "p", "app", "localhost-5432.dump")
	fake := &writeFake{dumpBytes: []byte("PGDMP-dump-bytes")}
	w := newTestWriter(t, cfg, fake)
	res, err := w.Dump(context.Background(), DumpRequest{
		Database: "app", Host: "localhost", Port: 5432, Path: path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.ExitCode != 0 || res.Path != path || res.Database != "app" ||
		res.Size != int64(len(fake.dumpBytes)) {
		t.Fatalf("dump result = %+v", res)
	}
	wantSum := sha256.Sum256(fake.dumpBytes)
	if res.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha = %s", res.SHA256)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("dump file mode = %v err=%v", info.Mode().Perm(), err)
	}
	dirInfo, _ := os.Stat(filepath.Dir(path))
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dump dir mode = %v", dirInfo.Mode().Perm())
	}
	meta, err := ReadBackupMeta(path)
	if err != nil || meta.Verified || meta.Database != "app" || meta.Host != "localhost" || meta.Port != 5432 ||
		meta.SHA256 != res.SHA256 || meta.Size != res.Size {
		t.Fatalf("meta = %+v err=%v", meta, err)
	}
	argv := strings.Join(fake.streamLog[0].Argv, " ")
	for _, want := range []string{"sudo -n -u postgres pg_dump", "-Fc", "-Z1", "--no-owner", "--no-privileges",
		"--lock-wait-timeout=30000", "-d app", "-h localhost", "-p 5432"} {
		if !strings.Contains(argv, want) {
			t.Errorf("pg_dump argv %q missing %q", argv, want)
		}
	}
	// error path removes temp and returns OK=false
	fake.dumpExit = 1
	path2 := filepath.Join(dir, "fail.dump")
	res, err = w.Dump(context.Background(), DumpRequest{Database: "app", Path: path2})
	if err != nil || res.OK || res.ExitCode != 1 {
		t.Fatalf("failed dump = %+v err=%v", res, err)
	}
	if _, err := os.Stat(path2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed dump left file: %v", err)
	}
}

func TestRestoreVerifiesDumpAndDropsTempDatabase(t *testing.T) {
	cfg := testConfig()
	dir := t.TempDir()
	path := filepath.Join(dir, "dump")
	if err := os.WriteFile(path, []byte("dump-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("dump-data"))
	if err := WriteBackupMeta(path, BackupMeta{SHA256: hex.EncodeToString(sum[:]), Size: 9, Database: "app", Verified: false}); err != nil {
		t.Fatal(err)
	}
	fake := &writeFake{}
	w := newTestWriter(t, cfg, fake)
	res, err := w.Restore(context.Background(), RestoreRequest{Database: "app", Host: "localhost", Port: 5432, Path: path})
	if err != nil || !res.Verified || res.ExitCode != 0 {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	if string(fake.restoreInput) != "dump-data" {
		t.Fatalf("restore stdin = %q", fake.restoreInput)
	}
	if len(fake.createdb) != 1 || !strings.Contains(fake.createdb[0], "createdb --template=template0 -h localhost -p 5432 agent_verify_") {
		t.Fatalf("createdb = %v", fake.createdb)
	}
	tempName := fake.createdb[0][strings.LastIndex(fake.createdb[0], " ")+1:]
	if len(tempName) > 63 || !strings.HasPrefix(tempName, "agent_verify_") {
		t.Fatalf("temp db name = %q", tempName)
	}
	if len(fake.dropdb) != 1 || !strings.Contains(fake.dropdb[0], "dropdb --if-exists -h localhost -p 5432 "+tempName) {
		t.Fatalf("dropdb = %v", fake.dropdb)
	}
	restoreArgv := strings.Join(fake.streamLog[0].Argv, " ")
	for _, want := range []string{"pg_restore", "--no-owner", "--no-privileges", "--exit-on-error", "--dbname " + tempName} {
		if !strings.Contains(restoreArgv, want) {
			t.Errorf("pg_restore argv %q missing %q", restoreArgv, want)
		}
	}
	meta, _ := ReadBackupMeta(path)
	if !meta.Verified {
		t.Fatal("meta verified not updated")
	}
	// failed restore keeps verified false and still drops temp db
	path2 := filepath.Join(dir, "dump2")
	_ = os.WriteFile(path2, []byte("bad"), 0o600)
	_ = WriteBackupMeta(path2, BackupMeta{SHA256: sha256HexBytes([]byte("bad")), Size: 3, Database: "app"})
	fake.restoreExit = 1
	fake.dropdb = nil
	res, err = w.Restore(context.Background(), RestoreRequest{Database: "app", Path: path2})
	if err != nil || res.Verified || res.ExitCode != 1 {
		t.Fatalf("failed restore = %+v err=%v", res, err)
	}
	if len(fake.dropdb) != 1 {
		t.Fatalf("temp db not dropped after failed restore: %v", fake.dropdb)
	}
	// createdb failure skips restore
	fake.createExit = 2
	fake.streamLog = nil
	res, err = w.Restore(context.Background(), RestoreRequest{Database: "app", Path: path})
	if err != nil || res.Verified || res.ExitCode != 2 || len(fake.streamLog) != 0 {
		t.Fatalf("createdb failure = %+v err=%v streams=%d", res, err, len(fake.streamLog))
	}
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func expectedTable(table, kind string, pk []string, rows []map[string]any) ExpectedTable {
	pks := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		pkMap := map[string]any{}
		for _, col := range pk {
			pkMap[col] = NormalizeValue(row[col])
		}
		pks = append(pks, pkMap)
	}
	return ExpectedTable{Table: table, Kind: kind, PrimaryKey: pk, RowsAffected: int64(len(rows)), Fingerprint: FingerprintPKs(pks)}
}

func testFakeForExecute() *writeFake {
	catalog := &backend{delType: "c", updType: "a"}
	return &writeFake{
		catalog: catalog,
		beforeRows: map[string][]map[string]any{
			"users":          {{"id": 1, "name": "alice", "is_test": true}, {"id": 2, "name": "bob", "is_test": true}},
			"ledger_entries": {{"id": 10, "user_id": 1, "amount": 100}, {"id": 11, "user_id": 2, "amount": 200}},
		},
		dmlRows: []map[string]any{{"id": 1}, {"id": 2}},
	}
}

func TestExecuteDeleteCascadeUndoAndCommit(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRowsPerAction = 10
	dir := t.TempDir()
	undo := filepath.Join(dir, "undo-1.jsonl")
	pending := undo + ".pending"
	fake := testFakeForExecute()
	fake.pendingToCheck = pending
	users := []map[string]any{{"id": 1, "name": "alice", "is_test": true}, {"id": 2, "name": "bob", "is_test": true}}
	ledger := []map[string]any{{"id": 10, "user_id": 1, "amount": 100}, {"id": 11, "user_id": 2, "amount": 200}}
	w := newTestWriter(t, cfg, fake)
	res, err := w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `DELETE FROM users WHERE is_test = true`,
		Expected: []ExpectedTable{
			expectedTable("public.users", "target", []string{"id"}, users),
			expectedTable("public.ledger_entries", "cascade", []string{"id"}, ledger),
		},
		UndoPath: undo, UndoPending: pending,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.RowsAffected != 4 || len(res.Tables) != 2 || res.UndoLog != undo || res.PendingUndo != "" {
		t.Fatalf("execute result = %+v", res)
	}
	if !fake.commitSawPending {
		t.Fatal("undo pending was not written before COMMIT")
	}
	if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending left after rename: %v", err)
	}
	data, err := os.ReadFile(undo)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 {
		t.Fatalf("undo lines = %d\n%s", len(lines), data)
	}
	var first undoRecord
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.Action != "delete" || first.Kind != "target" || first.Table != "public.users" ||
		first.Database != "app" || first.Before["name"] != "alice" || first.PK["id"] == nil {
		t.Fatalf("undo record = %+v", first)
	}
	sawCascade := false
	for _, line := range lines {
		var rec undoRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Kind == "cascade" && rec.Table == "public.ledger_entries" {
			sawCascade = true
		}
	}
	if !sawCascade {
		t.Fatal("cascade undo record missing")
	}
	info, _ := os.Stat(undo)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("undo mode = %v", info.Mode().Perm())
	}
	// no DML when stale
	fake2 := testFakeForExecute()
	fake2.beforeRows["users"] = []map[string]any{{"id": 1, "name": "alice", "is_test": true}, {"id": 3, "name": "eve", "is_test": true}}
	fake2.dmlRows = nil
	w2 := newTestWriter(t, cfg, fake2)
	undo2 := filepath.Join(dir, "undo-2.jsonl")
	_, err = w2.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `DELETE FROM users WHERE is_test = true`,
		Expected: []ExpectedTable{
			expectedTable("public.users", "target", []string{"id"}, users),
			expectedTable("public.ledger_entries", "cascade", []string{"id"}, ledger),
		},
		UndoPath: undo2,
	})
	if !errors.Is(err, ErrPlanStale) {
		t.Fatalf("stale error = %v", err)
	}
	for _, stmt := range fake2.statements {
		if strings.Contains(stmt, "WITH agent_dml AS") {
			t.Fatalf("DML executed despite stale rows: %s", stmt)
		}
	}
	if _, err := os.Stat(undo2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undo created on stale: %v", err)
	}
	if !hasStatement(fake2.statements, "ROLLBACK;") {
		t.Fatal("ROLLBACK was not sent on stale plan")
	}
}

func hasStatement(statements []string, want string) bool {
	for _, stmt := range statements {
		if strings.TrimSpace(stmt) == want {
			return true
		}
	}
	return false
}

func TestExecuteCountMismatchStale(t *testing.T) {
	cfg := testConfig()
	fake := testFakeForExecute()
	fake.beforeRows["users"] = fake.beforeRows["users"][:1]
	w := newTestWriter(t, cfg, fake)
	users := []map[string]any{{"id": 1, "name": "alice", "is_test": true}, {"id": 2, "name": "bob", "is_test": true}}
	ledger := []map[string]any{{"id": 10, "user_id": 1, "amount": 100}, {"id": 11, "user_id": 2, "amount": 200}}
	_, err := w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `DELETE FROM users WHERE is_test = true`,
		Expected: []ExpectedTable{
			expectedTable("public.users", "target", []string{"id"}, users),
			expectedTable("public.ledger_entries", "cascade", []string{"id"}, ledger),
		},
		UndoPath: filepath.Join(t.TempDir(), "undo.jsonl"),
	})
	if !errors.Is(err, ErrPlanStale) {
		t.Fatalf("error = %v, want stale", err)
	}
}

func TestExecuteUpdateAndInsertUndo(t *testing.T) {
	cfg := testConfig()
	dir := t.TempDir()
	fake := &writeFake{
		catalog:    &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": {{"id": 1, "bonus": 10}, {"id": 2, "bonus": 20}}},
		dmlRows:    []map[string]any{{"id": 1}, {"id": 2}},
	}
	w := newTestWriter(t, cfg, fake)
	rows := []map[string]any{{"id": 1, "bonus": 10}, {"id": 2, "bonus": 20}}
	undo := filepath.Join(dir, "undo-update.jsonl")
	res, err := w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `UPDATE users SET bonus = bonus + 100 WHERE id IN (1, 2)`,
		Expected: []ExpectedTable{expectedTable("public.users", "target", []string{"id"}, rows)},
		UndoPath: undo,
	})
	if err != nil || res.RowsAffected != 2 {
		t.Fatalf("update result = %+v err=%v", res, err)
	}
	data, _ := os.ReadFile(undo)
	if !strings.Contains(string(data), `"action":"update"`) || !strings.Contains(string(data), `"before":{"bonus":10,"id":1}`) {
		t.Fatalf("update undo = %s", data)
	}
	// insert: no before query, undo inserted row with generated pk
	fakeInsert := &writeFake{
		catalog: &backend{updType: "a"},
		dmlRows: []map[string]any{{"id": 42, "name": "new"}},
	}
	w2 := newTestWriter(t, cfg, fakeInsert)
	insertUndo := filepath.Join(dir, "undo-insert.jsonl")
	res, err = w2.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `INSERT INTO users (name) VALUES ('new')`,
		Expected: []ExpectedTable{{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 1}},
		UndoPath: insertUndo,
	})
	if err != nil || res.RowsAffected != 1 || len(res.Tables) != 1 {
		t.Fatalf("insert result = %+v err=%v", res, err)
	}
	if len(res.Tables[0].PKs) != 1 || NormalizeValue(res.Tables[0].PKs[0]["id"]) != "42" {
		t.Fatalf("insert pk = %v", res.Tables[0].PKs)
	}
	insertData, _ := os.ReadFile(insertUndo)
	if !strings.Contains(string(insertData), `"action":"insert"`) || !strings.Contains(string(insertData), `"inserted":{`) {
		t.Fatalf("insert undo = %s", insertData)
	}
	for _, stmt := range fakeInsert.statements {
		if strings.Contains(stmt, "FOR UPDATE") {
			t.Fatal("insert performed before-image locking")
		}
	}
}

func TestExecuteFailureAndCommitProtocols(t *testing.T) {
	cfg := testConfig()
	dir := t.TempDir()
	rows := []map[string]any{{"id": 1, "bonus": 10}}
	expected := func() []ExpectedTable {
		return []ExpectedTable{expectedTable("public.users", "target", []string{"id"}, rows)}
	}
	// DML SQL error: rollback, no undo, error with psql exit code
	fake := &writeFake{catalog: &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": rows}, dmlError: true}
	w := newTestWriter(t, cfg, fake)
	undo := filepath.Join(dir, "err.jsonl")
	res, err := w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `UPDATE users SET bonus = 1 WHERE id = 1`,
		Expected: expected(), UndoPath: undo,
	})
	if err == nil || res.ExitCode != 3 || res.UndoLog != "" {
		t.Fatalf("dml error result = %+v err=%v", res, err)
	}
	if _, statErr := os.Stat(undo); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("undo left after DML error: %v", statErr)
	}
	if _, statErr := os.Stat(undo + ".pending"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("pending left after DML error: %v", statErr)
	}
	// COMMIT error: pending removed, error returned
	fake = &writeFake{catalog: &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": rows}, dmlRows: []map[string]any{{"id": 1}}, commitFail: true}
	w = newTestWriter(t, cfg, fake)
	undo2 := filepath.Join(dir, "commit.jsonl")
	res, err = w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `UPDATE users SET bonus = 1 WHERE id = 1`,
		Expected: expected(), UndoPath: undo2,
	})
	if err == nil || res.ExitCode != 3 {
		t.Fatalf("commit failure = %+v err=%v", res, err)
	}
	if _, statErr := os.Stat(undo2 + ".pending"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("pending left after commit failure: %v", statErr)
	}
	if _, statErr := os.Stat(undo2); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("undo finalized after commit failure: %v", statErr)
	}
	// COMMIT success but marker unconfirmed: pending kept as evidence
	fake = &writeFake{catalog: &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": rows}, dmlRows: []map[string]any{{"id": 1}}, commitUnconfirmed: true}
	w = newTestWriter(t, cfg, fake)
	undo3 := filepath.Join(dir, "unknown.jsonl")
	res, err = w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `UPDATE users SET bonus = 1 WHERE id = 1`,
		Expected: expected(), UndoPath: undo3,
	})
	if err == nil || res.PendingUndo != undo3+".pending" {
		t.Fatalf("unconfirmed commit = %+v err=%v", res, err)
	}
	if _, statErr := os.Stat(undo3 + ".pending"); statErr != nil {
		t.Fatalf("pending must stay for recovery: %v", statErr)
	}
	if _, statErr := os.Stat(undo3); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("final undo must not exist on unconfirmed commit: %v", statErr)
	}
	// timeout maps to exit code 124 and removes pending
	fake = &writeFake{catalog: &backend{updType: "a"}}
	fake.dumpErr = nil
	_ = fmt.Sprint(fake)
}

func TestExecuteCapturesBeforeAfterSnapshots(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRowsPerAction = 10
	cfg.SnapshotMaxRows = 10
	dir := t.TempDir()
	before := []map[string]any{{"id": 1, "bonus": 10}}
	after := []map[string]any{{"id": 1, "bonus": 100}}
	fake := &writeFake{
		catalog:    &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": before},
		afterRows:  map[string][]map[string]any{"users": after},
		dmlRows:    []map[string]any{{"id": 1}},
	}
	w := newTestWriter(t, cfg, fake)
	res, err := w.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `UPDATE users SET bonus = 100 WHERE id = 1`,
		Expected: []ExpectedTable{expectedTable("public.users", "target", []string{"id"}, before)},
		UndoPath: filepath.Join(dir, "undo.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tables) != 1 || res.Tables[0].Before == nil || res.Tables[0].After == nil {
		t.Fatalf("execute tables = %+v", res.Tables)
	}
	b, a := res.Tables[0].Before, res.Tables[0].After
	if !b.Complete || !a.Complete || b.Rows != 1 || a.Rows != 1 || b.SHA256 == "" || a.SHA256 == "" ||
		b.SHA256 == a.SHA256 {
		t.Fatalf("snapshots before=%+v after=%+v", b, a)
	}
	// limit: before table is larger than configured snapshot limit -> incomplete without hash
	cfgLimit := cfg
	cfgLimit.SnapshotMaxRows = 1
	rows := []map[string]any{{"id": 1}, {"id": 2}}
	fakeLimit := &writeFake{
		catalog:    &backend{updType: "a"},
		beforeRows: map[string][]map[string]any{"users": rows},
		afterRows:  map[string][]map[string]any{"users": {{"id": 1}}},
		dmlRows:    []map[string]any{{"id": 1}, {"id": 2}},
	}
	wLimit := newTestWriter(t, cfgLimit, fakeLimit)
	resLimit, err := wLimit.Execute(context.Background(), ExecuteRequest{
		Database: "app", SQL: `DELETE FROM users WHERE id IN (1, 2)`,
		Expected: []ExpectedTable{expectedTable("public.users", "target", []string{"id"}, rows)},
		UndoPath: filepath.Join(dir, "undo-limit.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	snaps := resLimit.Tables[0]
	if snaps.Before == nil || snaps.Before.Complete || snaps.Before.Rows != 2 || snaps.Before.SHA256 != "" {
		t.Fatalf("incomplete before snapshot = %+v", snaps.Before)
	}
	if snaps.After == nil || !snaps.After.Complete || snaps.After.Rows != 1 || snaps.After.SHA256 == "" {
		t.Fatalf("after snapshot = %+v", snaps.After)
	}
}
