// sql_test.go: JSON-поля SQLAction/SQLPreview/ExecutionSQLFact, hashAction и Decision.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestSQLJSONShapesAndHashOrder(t *testing.T) {
	action := Action{
		Index: 1, Kind: ActionKindSQLExec, Repeat: 1, Reason: "delete",
		SQL:     &SQLAction{Database: "app", SQL: "DELETE FROM users WHERE id = 1", Host: "localhost", Port: 5432},
		Preview: Preview{SQL: &SQLPreview{Database: "app", Statement: "delete"}},
	}
	data, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"index":1`, `"kind":"sql_exec"`, `"sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1","host":"localhost","port":5432}`,
		`"reason":"delete"`, `"repeat":1`, `"preview":{"diff":"","new_file":false`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("action JSON missing %q: %s", want, data)
		}
	}
	if strings.Index(string(data), `"sql"`) > strings.Index(string(data), `"reason"`) {
		t.Fatalf("sql must come before reason: %s", data)
	}
	// hash order: index, kind, command, file, script, sql, reason, repeat; preview excluded
	canonical := `[{"index":1,"kind":"sql_exec","sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1","host":"localhost","port":5432},"reason":"delete","repeat":1}]`
	sum := sha256.Sum256([]byte(canonical))
	if got := HashActions([]Action{action}); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash = %s, want sha256(%s)", got, canonical)
	}
	// empty host/port omitted
	action.SQL.Host = ""
	action.SQL.Port = 0
	data, _ = json.Marshal(action.SQL)
	if string(data) != `{"database":"app","sql":"DELETE FROM users WHERE id = 1"}` {
		t.Fatalf("SQLAction omitempty = %s", data)
	}
	// preview changes do not affect hash
	previewChanged := action
	previewChanged.Preview.Backup = "/x"
	previewChanged.Preview.SQL = &SQLPreview{Database: "app", Tables: []SQLTablePreview{{Table: "t"}}}
	if HashActions([]Action{action}) != HashActions([]Action{previewChanged}) {
		t.Fatal("preview changed hash")
	}
}

func TestSQLPreviewAndExecutionFactJSON(t *testing.T) {
	preview := SQLPreview{
		Database: "app", Statement: "delete", RowsAffected: 3,
		UndoLog: "/u.jsonl", UndoPending: "/u.jsonl.pending",
		Tables: []SQLTablePreview{{
			Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2,
			PKs: []map[string]any{{"id": "1"}}, Fingerprint: "fp", Examples: []map[string]any{{"id": "1"}},
		}},
	}
	data, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"database":"app"`, `"statement":"delete"`, `"tables":[{"table":"public.users","kind":"target","primary_key":["id"]`,
		`"rows_affected":2`, `"pks":[{"id":"1"}]`, `"fingerprint":"fp"`, `"examples":[{"id":"1"}]`,
		`"rows_affected":3`, `"undo_log":"/u.jsonl"`, `"undo_pending":"/u.jsonl.pending"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("SQLPreview JSON missing %s: %s", key, data)
		}
	}
	fact := ExecutionSQLFact{
		Database: "app", SQL: "DELETE FROM users WHERE id = 1", RowsAffected: 1,
		Tables: []ExecutionSQLTable{{Table: "public.users", RowsAffected: 1, PKs: []map[string]any{{"id": "1"}}, Fingerprint: "fp", UndoLog: "/u.jsonl"}},
	}
	data, err = json.Marshal(fact)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"database":"app"`, `"sql":"DELETE FROM users WHERE id = 1"`, `"rows_affected":1`,
		`"tables":[{"table":"public.users","rows_affected":1`, `"undo_log":"/u.jsonl"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("ExecutionSQLFact JSON missing %q: %s", want, data)
		}
	}
}

func TestDecisionBackupFieldsJSONAndDefaults(t *testing.T) {
	old := Decision{PlanID: "7-1", PlanHash: "h", Decision: DecisionApprove}
	if old.DeleteBackupAfterVerify {
		t.Fatalf("old defaults = %+v", old)
	}
	data, _ := json.Marshal(old)
	if strings.Contains(string(data), "create_backup") || strings.Contains(string(data), "delete_backup_after_verify") {
		t.Fatalf("old decision JSON has backup fields: %s", data)
	}
	deleteAfter := Decision{PlanID: "7-1", PlanHash: "h", Decision: DecisionApprove, DeleteBackupAfterVerify: true}
	data, _ = json.Marshal(deleteAfter)
	if strings.Contains(string(data), "create_backup") || !strings.Contains(string(data), `"delete_backup_after_verify":true`) {
		t.Fatalf("explicit decision JSON = %s", data)
	}
	// Старое решение с create_backup=false не отключает бэкап: поле игнорируется.
	var loaded Decision
	if err := json.Unmarshal([]byte(`{"plan_id":"7-1","plan_hash":"h","decision":"approve","create_backup":false,"delete_backup_after_verify":true}`), &loaded); err != nil {
		t.Fatal(err)
	}
	if !loaded.DeleteBackupAfterVerify {
		t.Fatalf("loaded decision = %+v", loaded)
	}
}
