// db_test.go: verify db_query (actor verify, сводка без строк) и SQL-факты во входе проверки.
package verify

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type fakeVerifyDB struct {
	result db.QueryResult
	err    error
}

func (f *fakeVerifyDB) Discover(context.Context, db.DiscoverRequest) (db.DiscoverResult, error) {
	return db.DiscoverResult{}, nil
}
func (f *fakeVerifyDB) Query(context.Context, db.QueryRequest) (db.QueryResult, error) {
	return f.result, f.err
}
func (f *fakeVerifyDB) Preview(context.Context, db.PreviewRequest) (db.Preview, error) {
	return db.Preview{}, nil
}

func TestVerifyDBQueryLogsAsVerifyAndReadOnly(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	fake := &fakeVerifyDB{result: db.QueryResult{
		ExitCode: 0, Canonical: "SELECT id FROM users WHERE id = 1",
		Stdout: "id\n1\n", Columns: []string{"id"}, Rows: [][]string{{"1"}}, RowCount: 1, DurationMS: 3,
	}}
	h.toolbox.dbReader = fake
	h.toolbox.dbConfig = db.Config{DefaultDatabase: "postgres"}
	raw, err := h.call(t, "db_query", `{"database":"app","sql":"SELECT id FROM users WHERE id = 1"}`)
	if err != nil {
		t.Fatal(err)
	}
	var out DBQueryOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.RowCount != 1 || out.Rows[0][0] != "1" {
		t.Fatalf("db_query output = %+v", out)
	}
	events := h.journalEvents(t)
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	ev := events[0]
	if ev.Actor != journal.ActorVerify || ev.Type != journal.TypeCommand ||
		ev.Content != "db_query app: SELECT id FROM users WHERE id = 1" ||
		ev.Output != "rows=1 columns=1 truncated=false" || ev.ExitCode == nil || *ev.ExitCode != 0 {
		t.Fatalf("journal = %+v", ev)
	}
	if strings.Contains(ev.Output, "\n1") {
		t.Fatal("row data in journal summary")
	}
	info, err := os.Stat(ev.OutputFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("artifact = %v err=%v", info, err)
	}
	// guard refusal before psql: sql_refused and no journal
	before := len(events)
	fake.err = &db.GuardError{Kind: "write", Detail: "delete_stmt"}
	if _, err := h.call(t, "db_query", `{"database":"app","sql":"DELETE FROM users WHERE id = 1"}`); err == nil ||
		!strings.HasPrefix(err.Error(), "sql_refused:") {
		t.Fatalf("guard refusal = %v", err)
	}
	if len(h.journalEvents(t)) != before {
		t.Fatal("guard refusal created command event")
	}
	// validation error returns schema_error
	fake.err = &db.ValidationError{Detail: "host is not allowed"}
	if _, err := h.call(t, "db_query", `{"database":"app","host":"8.8.8.8","sql":"SELECT 1"}`); err == nil ||
		!strings.HasPrefix(err.Error(), "schema_error:") {
		t.Fatalf("validation error = %v", err)
	}
}

func TestVerifyInputCarriesSQLFactsTablesAndPKs(t *testing.T) {
	action := domain.Action{
		Index: 1, Kind: domain.ActionKindSQLExec, Repeat: 1,
		SQL: &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE is_test = true"},
		Preview: domain.Preview{
			Backup: "/backups/app.dump", Rollback: "manual",
			SQL: &domain.SQLPreview{
				Database: "app", Statement: "delete", RowsAffected: 3,
				UndoLog: "/backups/undo-1.jsonl",
				Tables: []domain.SQLTablePreview{
					{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2,
						PKs: []map[string]any{{"id": "1"}, {"id": "2"}}, Fingerprint: "fp1", Examples: []map[string]any{{"id": "1"}}},
					{Table: "public.ledger_entries", Kind: "cascade", PrimaryKey: []string{"id"}, RowsAffected: 1,
						PKs: []map[string]any{{"id": "10"}}, Fingerprint: "fp2", Examples: []map[string]any{{"id": "10"}}},
				},
			},
		},
	}
	task := domain.Task{
		ID: "7", Text: "delete test users", State: domain.StateVerifying,
		Pool: domain.ApprovedPool{{PlanID: "7-1", Index: 1, Action: action, Preview: action.Preview,
			ExecutionsUsed: 1, Repeat: 1, PlanRisk: "high", PlanHash: "h"}},
		Executions: []domain.ExecutionFact{{
			PlanID: "7-1", Index: 1, Kind: domain.ActionKindSQLExec, ExitCode: 0,
			SQL: &domain.ExecutionSQLFact{
				Database: "app", SQL: "DELETE FROM users WHERE is_test = true", RowsAffected: 3,
				Tables: []domain.ExecutionSQLTable{
					{Table: "public.users", RowsAffected: 2, PKs: []map[string]any{{"id": "1"}, {"id": "2"}}, Fingerprint: "fp1", UndoLog: "/backups/undo-1.jsonl"},
					{Table: "public.ledger_entries", RowsAffected: 1, PKs: []map[string]any{{"id": "10"}}, Fingerprint: "fp2", UndoLog: "/backups/undo-1.jsonl"},
				},
			},
		}},
	}
	input, err := BuildInput(task)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"sql":{"database":"app","sql":"DELETE FROM users WHERE is_test = true"}`,
		`"sql":{"database":"app","statement":"delete"`,
		`"tables":[{"table":"public.users","kind":"target","primary_key":["id"]`,
		`"kind":"cascade"`, `"fingerprint":"fp1"`, `"pks":[{"id":"1"}`, `"sql":{"database":"app","sql":"DELETE FROM users WHERE is_test = true","rows_affected":3`,
		`"table":"public.ledger_entries","rows_affected":1`,
	} {
		if !strings.Contains(input, want) {
			t.Errorf("verify input missing %q:\n%s", want, input)
		}
	}
}
