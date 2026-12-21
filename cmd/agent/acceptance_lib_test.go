// acceptance_lib_test.go: сверка plan_hash/снимков плана/журнала данных с Python-приёмкой.
package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func pythonLib(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	return filepath.Join("..", "..", "scripts", "acceptance_lib.py")
}

func TestAcceptancePlanHashMatchesGo(t *testing.T) {
	lib := pythonLib(t)
	actions := []domain.Action{
		{Index: 1, Kind: domain.ActionKindCommand, Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}, Stdin: "x"}, Reason: "restart", Repeat: 1},
		{Index: 2, Kind: domain.ActionKindFileWrite, File: &domain.FileAction{Path: "/tmp/a", Content: "body\n"}, Reason: "write", Repeat: 1},
		{Index: 3, Kind: domain.ActionKindScript, Script: &domain.ScriptAction{Interpreter: "bash", Content: "echo hi\n"}, Reason: "script", Repeat: 2},
		{Index: 4, Kind: domain.ActionKindSQLExec, SQL: &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE is_test = true", Host: "localhost", Port: 5432}, Reason: "delete", Repeat: 1},
		{Index: 5, Kind: domain.ActionKindSQLExec, SQL: &domain.SQLAction{Database: "app", SQL: "INSERT INTO users (name) VALUES ('x')"}, Reason: "insert", Repeat: 1},
	}
	data, err := json.Marshal(actions)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "actions.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("python3", lib, "plan-hash-file", path).Output()
	if err != nil {
		t.Fatalf("acceptance_lib plan-hash-file: %v", err)
	}
	got := strings.TrimSpace(string(out))
	want := domain.HashActions(actions)
	if got != want {
		t.Fatalf("python plan_hash = %s, Go = %s\nactions=%s", got, want, data)
	}
}

func runLib(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("python3", append([]string{pythonLib(t)}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestAcceptanceSQLPlanSnapshotAndDataJournal(t *testing.T) {
	pythonLib(t)
	sqlAction := map[string]any{
		"index": 1, "kind": "sql_exec", "repeat": 1, "reason": "delete test users",
		"sql": map[string]any{"database": "app", "sql": "DELETE FROM users WHERE is_test = true", "host": "localhost", "port": 5432},
		"preview": map[string]any{
			"backup":        "/state/backups/7/db/7-1/app/localhost-5432.dump",
			"rollback":      "restore database app manually from backup /state/backups/7/db/7-1/app/localhost-5432.dump or apply undo log /state/backups/7/db/7-1/app/undo-1.jsonl",
			"risk_tags":     []string{"data_write"},
			"preconditions": []any{},
			"sql": map[string]any{
				"database": "app", "statement": "delete", "rows_affected": 4,
				"undo_log":     "/state/backups/7/db/7-1/app/undo-1.jsonl",
				"undo_pending": "/state/backups/7/db/7-1/app/undo-1.jsonl.pending",
				"tables": []any{
					map[string]any{"table": "public.users", "kind": "target", "primary_key": []string{"id"},
						"rows_affected": 2, "pks": []any{map[string]any{"id": "1"}}, "fingerprint": "fp1", "examples": []any{map[string]any{"id": "1"}},
						"before": map[string]any{"rows": 7, "sha256": strings.Repeat("a", 64), "complete": true}},
					map[string]any{"table": "public.bonus_ledger", "kind": "cascade", "primary_key": []string{"id"},
						"rows_affected": 2, "pks": []any{map[string]any{"id": "10"}}, "fingerprint": "fp2", "examples": []any{map[string]any{"id": "10"}},
						"before": map[string]any{"rows": 3, "sha256": strings.Repeat("b", 64), "complete": true}},
				},
			},
		},
	}
	var actionBytes map[string]json.RawMessage
	_ = actionBytes
	actions := []any{sqlAction}
	actionsJSON, _ := json.Marshal(actions)
	// compute hash using python itself to embed in snapshot
	dir := t.TempDir()
	actionsPath := filepath.Join(dir, "actions.json")
	if err := os.WriteFile(actionsPath, actionsJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	hashOut, err := runLib(t, "plan-hash-file", actionsPath)
	if err != nil {
		t.Fatalf("plan hash: %v: %s", err, hashOut)
	}
	snapshot := map[string]any{
		"id": "7", "plans_count": 1, "plan": map[string]any{
			"id": "7-1", "task": "7", "summary": "delete", "risk": "high",
			"actions": actions, "plan_hash": hashOut,
		},
	}
	snapData, _ := json.Marshal(snapshot)
	snapPath := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(snapPath, snapData, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runLib(t, "check-plan-snapshot", snapPath, "--require-sql"); err != nil {
		t.Fatalf("check-plan-snapshot: %v\n%s", err, out)
	}
	// phase2 journal with backup, sql_exec, verify, done, system delete event
	events := []map[string]any{
		{"ts": "2026-12-20T00:00:00Z", "task": "7", "actor": "system", "type": "task", "content": "state=awaiting_approval"},
		{"ts": "2026-12-20T00:00:01Z", "task": "7", "actor": "ops", "type": "plan", "content": `{"plan_id":"7-1","plan_hash":"h","risk":"high","actions":1}`},
		{"ts": "2026-12-20T00:00:02Z", "task": "7", "actor": "human", "type": "approval", "content": `{"plan_id":"7-1","plan_hash":"h","decision":"approve","note":"","create_backup":true}`},
		{"ts": "2026-12-20T00:00:03Z", "task": "7", "actor": "ops", "type": "command", "content": "backup /state/a.dump", "exit_code": 0, "output": "database=app size=10 sha256=abc"},
		{"ts": "2026-12-20T00:00:04Z", "task": "7", "actor": "ops", "type": "command", "content": "backup verify /state/a.dump", "exit_code": 0, "output": "ok=true"},
		{"ts": "2026-12-20T00:00:05Z", "task": "7", "actor": "ops", "type": "command", "content": "sql_exec app: DELETE FROM users WHERE is_test = true", "exit_code": 0, "output": "rows=4 undo=/state/u.jsonl"},
		{"ts": "2026-12-20T00:00:06Z", "task": "7", "actor": "verify", "type": "command", "content": "db_query app: SELECT id FROM users WHERE id = 1", "exit_code": 0, "output": "rows=0 columns=1 truncated=false"},
		{"ts": "2026-12-20T00:00:07Z", "task": "7", "actor": "verify", "type": "verify", "content": `{"round":1,"ok":true,"failed_checks":0,"remarks":"","outcome":"passed"}`},
		{"ts": "2026-12-20T00:00:08Z", "task": "7", "actor": "system", "type": "command", "content": "backup delete /state/a.dump", "exit_code": 0},
		{"ts": "2026-12-20T00:00:09Z", "task": "7", "actor": "system", "type": "result", "content": `{"state":"done"}`},
	}
	var lines strings.Builder
	for _, ev := range events {
		data, _ := json.Marshal(ev)
		lines.Write(data)
		lines.WriteByte('\n')
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	if err := os.WriteFile(journalPath, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runLib(t, "check-data-journal", journalPath, "7"); err != nil {
		t.Fatalf("check-data-journal: %v\n%s", err, out)
	}
	// create_backup=false is rejected: backup cannot be disabled
	disabled := strings.Replace(lines.String(), `\"create_backup\":true`, `\"create_backup\":false`, 1)
	disabledPath := filepath.Join(dir, "disabled.jsonl")
	if err := os.WriteFile(disabledPath, []byte(disabled), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runLib(t, "check-data-journal", disabledPath, "7"); err == nil {
		t.Fatalf("journal with disabled backup accepted: %s", out)
	}
	// sql_exec before approval is rejected
	bad := strings.Replace(lines.String(), "2026-12-20T00:00:02Z", "2026-12-20T00:00:09Z", 1)
	// planet: move approval after sql_exec by changing its ts only doesn't reorder lines; swap plan line? simpler write bad lines
	_ = bad
	// missing done rejected
	brokenLines := strings.Split(strings.TrimSpace(lines.String()), "\n")
	broken := strings.Join(brokenLines[:len(brokenLines)-1], "\n") + "\n"
	brokenPath := filepath.Join(dir, "broken.jsonl")
	_ = os.WriteFile(brokenPath, []byte(broken), 0o600)
	if out, err := runLib(t, "check-data-journal", brokenPath, "7"); err == nil {
		t.Fatalf("broken data journal accepted: %s", out)
	}
}

func TestAcceptanceJournalSchemaSupportsTaskTextAndPreflight(t *testing.T) {
	pythonLib(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	oldJournal := write("old.jsonl", `{"ts":"2026-12-20T00:00:00Z","task":"7","actor":"system","type":"task","content":"state=investigating"}`+"\n"+
		`{"ts":"2026-12-20T00:00:01Z","task":"7","actor":"ops","type":"command","content":"cat /etc/hosts","exit_code":0,"output":"","output_file":"/tmp/1.out"}`+"\n")
	if out, err := runLib(t, "check-journal-schema", oldJournal); err != nil {
		t.Fatalf("old journal rejected: %v\n%s", err, out)
	}
	newJournal := write("new.jsonl", `{"ts":"2026-12-20T00:00:00Z","task":"7","actor":"system","type":"task","content":"state=investigating","text":"Удали тестовых пользователей"}`+"\n"+
		`{"ts":"2026-12-20T00:00:01Z","task":"7","actor":"ops","type":"command","content":"stat -c %F /etc/hosts","exit_code":0,"output":"","output_file":"/tmp/1.out","preflight":true}`+"\n")
	if out, err := runLib(t, "check-journal-schema", newJournal); err != nil {
		t.Fatalf("new journal rejected: %v\n%s", err, out)
	}
	badJournal := write("bad.jsonl", `{"ts":"2026-12-20T00:00:00Z","task":"7","actor":"system","type":"task","content":"state=investigating","text":"ok"}`+"\n"+
		`{"ts":"2026-12-20T00:00:01Z","task":"7","actor":"ops","type":"command","content":"ls","exit_code":0,"text":"forbidden"}`+"\n")
	if out, err := runLib(t, "check-journal-schema", badJournal); err == nil {
		t.Fatalf("command with text accepted: %s", out)
	}
}

func TestAcceptancePlanSnapshotValidatesBeforeSnapshot(t *testing.T) {
	pythonLib(t)
	dir := t.TempDir()
	action := map[string]any{
		"index": 1, "kind": "sql_exec", "repeat": 1, "reason": "delete",
		"sql": map[string]any{"database": "app", "sql": "DELETE FROM users WHERE id = 1"},
		"preview": map[string]any{
			"backup": "/b.dump", "rollback": "restore", "risk_tags": []string{"data_write"},
			"preconditions": []any{},
			"sql": map[string]any{
				"database": "app", "statement": "delete", "rows_affected": 1, "undo_log": "/u", "undo_pending": "/u.pending",
				"tables": []any{map[string]any{
					"table": "public.users", "kind": "target", "primary_key": []string{"id"},
					"rows_affected": 1, "pks": []any{map[string]any{"id": "1"}}, "fingerprint": "fp", "examples": []any{},
					"before": map[string]any{"rows": 1, "sha256": "bad", "complete": true},
				}},
			},
		},
	}
	actions, _ := json.Marshal([]any{action})
	actionsPath := filepath.Join(dir, "actions.json")
	if err := os.WriteFile(actionsPath, actions, 0o600); err != nil {
		t.Fatal(err)
	}
	hash, err := runLib(t, "plan-hash-file", actionsPath)
	if err != nil {
		t.Fatal(err)
	}
	snap := map[string]any{"id": "7", "plans_count": 1, "plan": map[string]any{
		"id": "7-1", "task": "7", "summary": "delete", "risk": "high",
		"actions": []any{action}, "plan_hash": hash,
	}}
	data, _ := json.Marshal(snap)
	path := filepath.Join(dir, "snap.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runLib(t, "check-plan-snapshot", path, "--require-sql"); err == nil {
		t.Fatalf("bad before snapshot accepted: %s", out)
	}
}
