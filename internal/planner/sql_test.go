// sql_test.go: действие sql_exec в add_actions/finish_plan: guard, каскады, preview, пути и хэш.
package planner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type fakePlannerDB struct {
	requests []db.PreviewRequest
	preview  db.Preview
	err      error
}

func (f *fakePlannerDB) Discover(context.Context, db.DiscoverRequest) (db.DiscoverResult, error) {
	return db.DiscoverResult{}, errors.New("unused")
}

func (f *fakePlannerDB) Query(context.Context, db.QueryRequest) (db.QueryResult, error) {
	return db.QueryResult{}, errors.New("unused")
}

func (f *fakePlannerDB) Preview(ctx context.Context, req db.PreviewRequest) (db.Preview, error) {
	f.requests = append(f.requests, req)
	if req.Observe != nil {
		req.Observe(db.QueryObservation{
			SQL: `SELECT * FROM "public"."users" WHERE is_test = true`, ExitCode: 0,
			Columns: []string{"id", "name"}, Rows: 2, DurationMS: 5,
			Stdout: []byte("id,name\n1,a\n2,b\n"), Stderr: nil,
		})
	}
	if f.err != nil {
		return db.Preview{}, f.err
	}
	return f.preview, nil
}

func plannerDBConfig() db.Config {
	return db.Config{
		DefaultHost: "localhost", DefaultPort: 5432, DefaultDatabase: "postgres", Superuser: "postgres",
		AllowedHosts: []string{"localhost", "127.0.0.1", "::1"},
		QueryMaxRows: 10, PreviewExamplesMax: 2, MaxRowsPerAction: 10, SnapshotMaxRows: 1000,
		QueryTimeout: 5e9, StatementTimeout: 5e9, LockTimeout: 5e9, IdleInTransactionTimeout: 5e9,
	}
}

func installFakeDB(t *testing.T, tp *testPlanner, fake *fakePlannerDB) {
	t.Helper()
	cfg := plannerDBConfig()
	cfg.BackupsRoot = tp.backups
	tp.planner.dbReader = fake
	tp.planner.dbConfig = cfg
}

func TestAddActionsSQLExecGuardAndFrozenParams(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	fake := &fakePlannerDB{}
	installFakeDB(t, tp, fake)
	p := tp.planner
	draft := p.StartDraft("data")
	raw := []byte(`{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"UPDATE users SET bonus = bonus + 100 WHERE id IN (1, 2)"},"reason":"bonus"}]}`)
	res, err := p.AddActions(context.Background(), "7", &draft, nil, raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || len(draft.Actions) != 1 {
		t.Fatalf("result=%+v draft=%+v", res, draft.Actions)
	}
	action := draft.Actions[0]
	if action.Kind != domain.ActionKindSQLExec || action.Repeat != 1 || action.SQL == nil {
		t.Fatalf("action = %+v", action)
	}
	if action.SQL.Database != "app" || action.SQL.Host != "localhost" || action.SQL.Port != 5432 ||
		!strings.Contains(action.SQL.SQL, "UPDATE users") {
		t.Fatalf("frozen sql parameters = %+v", action.SQL)
	}
	if len(fake.requests) != 1 || fake.requests[0].Full {
		t.Fatalf("add_actions preview requests = %+v", fake.requests)
	}
	if fake.requests[0].Database != "app" || fake.requests[0].Host != "localhost" || fake.requests[0].Port != 5432 {
		t.Fatalf("preview request = %+v", fake.requests[0])
	}
	if action.Preview.SQL != nil {
		t.Fatal("add_actions computed data preview; finish_plan must do it")
	}
	before := len(fake.requests)
	badCases := []struct {
		name string
		args string
		want string
	}{
		{"repeat 2", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1"},"repeat":2}]}`, "schema_error"},
		{"missing database", `{"actions":[{"kind":"sql_exec","sql":{"sql":"DELETE FROM users WHERE id = 1"}}]}`, "schema_error"},
		{"host pivot", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","host":"8.8.8.8","sql":"DELETE FROM users WHERE id = 1"}}]}`, "schema_error"},
		{"dsn database", `{"actions":[{"kind":"sql_exec","sql":{"database":"host=evil","sql":"DELETE FROM users WHERE id = 1"}}]}`, "schema_error"},
		{"dangerous write", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"UPDATE users SET x = nextval('s') WHERE id = 1"}}]}`, "schema_error"},
		{"copy to program", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"COPY (SELECT 1) TO PROGRAM 'id'"}}]}`, "schema_error"},
		{"copy to file", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"COPY users TO '/tmp/x'"}}]}`, "schema_error"},
		{"complex write", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d"}}]}`, "schema_error"},
		{"extra field", `{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1","argv":["x"]}}]}`, "schema_error"},
		{"command and sql", `{"actions":[{"kind":"sql_exec","command":{"argv":["ls"]},"sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1"}}]}`, "schema_error"},
	}
	for _, tc := range badCases {
		_, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(tc.args))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %s", tc.name, err, tc.want)
		}
	}
	if len(fake.requests) != before {
		t.Fatalf("refused sql_exec calls reached db preview: %d -> %d", before, len(fake.requests))
	}
}

func TestAddActionsSQLPreviewErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"no pk", &db.GuardError{Kind: "table", Detail: "public.users has no primary key"}, "schema_error"},
		{"preview error", &db.PreconditionError{Detail: "connection failed"}, "precondition_failed"},
		{"validation", &db.ValidationError{Detail: "host is not allowed"}, "schema_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			installFakeDB(t, tp, &fakePlannerDB{err: tc.err})
			draft := tp.planner.StartDraft("x")
			_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil,
				[]byte(`{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"DELETE FROM users WHERE id = 1"}}]}`))
			if err == nil || !strings.HasPrefix(err.Error(), tc.want+":") {
				t.Fatalf("error = %v, want prefix %s", err, tc.want)
			}
		})
	}
}

func finishSQLDraft(t *testing.T, tp *testPlanner, sqlText, database string) domain.Plan {
	t.Helper()
	draft := tp.planner.StartDraft("data task")
	args, _ := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind":   "sql_exec",
		"sql":    map[string]any{"database": database, "sql": sqlText},
		"reason": "required change",
	}}})
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, args); err != nil {
		t.Fatal(err)
	}
	plan, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{"summary":"delete test users"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestFinishSQLExecPreviewPathsAndHash(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	fake := &fakePlannerDB{preview: db.Preview{
		Statement: "delete", RowsAffected: 5,
		Tables: []db.TablePreview{
			{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2,
				PKs: []map[string]any{{"id": "1"}, {"id": "2"}}, Fingerprint: "fp-users",
				Examples: []map[string]any{{"id": "1", "name": "alice"}}},
			{Table: "public.ledger_entries", Kind: "cascade", PrimaryKey: []string{"id"}, RowsAffected: 3,
				PKs: []map[string]any{{"id": "10"}}, Fingerprint: "fp-ledger",
				Examples: []map[string]any{{"id": "10"}}},
		},
	}}
	installFakeDB(t, tp, fake)
	plan := finishSQLDraft(t, tp, `DELETE FROM users WHERE is_test = true`, "app")
	if plan.Risk != domain.RiskHigh || len(plan.Actions) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	action := plan.Actions[0]
	if action.SQL == nil || action.SQL.Database != "app" || action.SQL.Host != "localhost" || action.SQL.Port != 5432 {
		t.Fatalf("action sql = %+v", action.SQL)
	}
	preview := action.Preview
	if preview.SQL == nil || preview.SQL.Database != "app" || preview.SQL.Statement != "delete" ||
		preview.SQL.RowsAffected != 5 || len(preview.SQL.Tables) != 2 {
		t.Fatalf("preview sql = %+v", preview.SQL)
	}
	if preview.SQL.Tables[0].Table != "public.users" || preview.SQL.Tables[1].Kind != "cascade" ||
		preview.SQL.Tables[0].Fingerprint != "fp-users" || len(preview.SQL.Tables[0].PKs) != 2 ||
		len(preview.SQL.Tables[0].Examples) != 1 {
		t.Fatalf("preview tables = %+v", preview.SQL.Tables)
	}
	wantBackup := tp.backups + "/7/db/7-1/app/localhost-5432.dump"
	if preview.Backup != wantBackup {
		t.Fatalf("backup path = %q, want %q", preview.Backup, wantBackup)
	}
	wantUndo := tp.backups + "/7/db/7-1/app/undo-1.jsonl"
	if preview.SQL.UndoLog != wantUndo || preview.SQL.UndoPending != wantUndo+".pending" {
		t.Fatalf("undo paths = %q / %q", preview.SQL.UndoLog, preview.SQL.UndoPending)
	}
	for _, want := range []string{wantBackup, wantUndo, "sequences are not rolled back", "public.ledger_entries", "manually"} {
		if !strings.Contains(preview.Rollback, want) {
			t.Errorf("rollback %q missing %q", preview.Rollback, want)
		}
	}
	if len(preview.RiskTags) != 1 || preview.RiskTags[0] != "data_write" {
		t.Fatalf("risk tags = %v", preview.RiskTags)
	}
	if len(fake.requests) == 0 || !fake.requests[len(fake.requests)-1].Full {
		t.Fatal("finish_plan did not request full preview")
	}
	// observer logged internal query as db_query with artifact
	events, err := journal.Read(tp.journal)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorOps &&
			strings.HasPrefix(ev.Content, "db_query app: SELECT ") {
			found = true
			if ev.ExitCode == nil || *ev.ExitCode != 0 || !strings.Contains(ev.Output, "rows=2") ||
				!strings.Contains(ev.Output, "columns=2") || strings.Contains(ev.Output, "alice") {
				t.Fatalf("db_query event = %+v", ev)
			}
			if ev.OutputFile == "" {
				t.Fatal("db_query event has no output artifact")
			}
			info, err := os.Stat(ev.OutputFile)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("db artifact = %v err=%v", info, err)
			}
		}
	}
	if !found {
		t.Fatalf("no internal db_query event in journal: %+v", events)
	}
	// hash changes with SQL, preview and backup paths do not affect hash
	baseHash := plan.PlanHash
	if baseHash != domain.HashActions(plan.Actions) {
		t.Fatal("plan hash mismatch")
	}
	first := plan.Actions[0]
	first.Preview.Backup = "/other"
	first.Preview.SQL.UndoLog = "/other/undo"
	if domain.HashActions([]domain.Action{first}) != baseHash {
		t.Fatal("preview fields changed plan hash")
	}
	changed := plan.Actions[0]
	changed.SQL = &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE is_test = false", Host: "localhost", Port: 5432}
	if domain.HashActions([]domain.Action{changed}) == baseHash {
		t.Fatal("changed SQL did not change plan hash")
	}
}

func TestFinishSQLExecMultipleDatabasesAndErrors(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	fake := &fakePlannerDB{preview: db.Preview{
		Statement: "update", RowsAffected: 1,
		Tables: []db.TablePreview{{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"},
			RowsAffected: 1, PKs: []map[string]any{{"id": "1"}}, Fingerprint: "fp", Examples: []map[string]any{{"id": "1"}}}},
	}}
	installFakeDB(t, tp, fake)
	draft := tp.planner.StartDraft("multi")
	raw := []byte(`{"actions":[
		{"kind":"sql_exec","sql":{"database":"app","sql":"UPDATE users SET bonus = 1 WHERE id = 1"},"reason":"a"},
		{"kind":"sql_exec","sql":{"database":"other","sql":"UPDATE users SET bonus = 2 WHERE id = 1"},"reason":"b"}
	]}`)
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, raw); err != nil {
		t.Fatal(err)
	}
	plan, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Actions[0].Preview.SQL.UndoLog == plan.Actions[1].Preview.SQL.UndoLog ||
		!strings.Contains(plan.Actions[0].Preview.SQL.UndoLog, "undo-1.jsonl") ||
		!strings.Contains(plan.Actions[0].Preview.Backup, "/app/") ||
		!strings.Contains(plan.Actions[1].Preview.Backup, "/other/") {
		t.Fatalf("paths = %q %q %q", plan.Actions[0].Preview.Backup, plan.Actions[0].Preview.SQL.UndoLog, plan.Actions[1].Preview.SQL.UndoLog)
	}
	// preview guard error in finish -> schema_error, precondition error -> precondition_failed
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"guard", &db.GuardError{Kind: "table", Detail: "table not found"}, "schema_error"},
		{"precondition", &db.PreconditionError{Detail: "query failed"}, "precondition_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp2 := newTestPlanner(t, nil, defaultLimits())
			fake2 := &fakePlannerDB{preview: fake.preview}
			installFakeDB(t, tp2, fake2)
			// add_actions must succeed with check preview, then finish fails on full preview
			fake2.err = nil
			draft2 := tp2.planner.StartDraft("x")
			if _, err := tp2.planner.AddActions(context.Background(), "7", &draft2, nil,
				[]byte(`{"actions":[{"kind":"sql_exec","sql":{"database":"app","sql":"UPDATE users SET bonus = 1 WHERE id = 1"}}]}`)); err != nil {
				t.Fatal(err)
			}
			fake2.err = tc.err
			_, err := tp2.planner.Finish(context.Background(), &draft2, "7", 1, []byte(`{}`), nil)
			if err == nil || !strings.HasPrefix(err.Error(), tc.want+":") {
				t.Fatalf("finish error = %v, want prefix %s", err, tc.want)
			}
		})
	}
}
