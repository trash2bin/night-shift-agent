// adapter_test.go: Reader.Discover/Query/Preview на фейковом psql без сети.
package db

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/target"
)

type fakePSQL struct {
	mu      sync.Mutex
	calls   []target.Command
	respond func(cmd target.Command) (target.Result, error)
}

func (f *fakePSQL) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	fn := f.respond
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return target.Result{}, err
	}
	return fn(cmd)
}

func (f *fakePSQL) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakePSQL) lastCall() target.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func scriptOf(cmd target.Command) string { return string(cmd.Stdin) }

func csvResult(stdout string, truncated bool) target.Result {
	return target.Result{ExitCode: 0, Stdout: []byte(stdout), Truncated: truncated}
}

func TestQuerySuccessAndArgv(t *testing.T) {
	cfg := testConfig()
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) {
		return csvResult("id,name,empty,id\n1,alice,,2\n3,bob,NULL,4\n", false), nil
	}}
	reader, err := NewReader(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	res, err := reader.Query(context.Background(), QueryRequest{
		Database: "app", Host: "localhost", Port: 5433,
		SQL: `SELECT id, name, NULL AS empty, id FROM users LIMIT 5; -- comment`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.RowCount != 2 || len(res.Rows) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if res.Columns[2] != "empty" || res.Columns[3] != "id" {
		t.Fatalf("duplicate columns lost: %v", res.Columns)
	}
	if res.Rows[0][2] != "" || res.Rows[1][1] != "bob" {
		t.Fatalf("rows = %v", res.Rows)
	}
	if strings.Contains(res.Canonical, "--") || strings.Contains(res.Canonical, ";") {
		t.Fatalf("canonical = %q", res.Canonical)
	}
	cmd := fake.lastCall()
	wantArgv := []string{"sudo", "postgres", "psql", "--csv", "-d", "app", "-h", "localhost", "-p", "5433"}
	joined := strings.Join(cmd.Argv, " ")
	for _, part := range wantArgv {
		if !strings.Contains(joined, part) {
			t.Errorf("argv %q missing %q", joined, part)
		}
	}
	if !strings.Contains(joined, "sudo -n -u postgres psql -X -q -w -v ON_ERROR_STOP=1 --csv -d app -h localhost -p 5433") {
		t.Fatalf("argv = %q", joined)
	}
	script := scriptOf(cmd)
	for _, want := range []string{"BEGIN READ ONLY;", "SET LOCAL statement_timeout = 10000;",
		"SET LOCAL lock_timeout = 2000;", "SET LOCAL idle_in_transaction_session_timeout = 15000;",
		"AS agent_query LIMIT 11;", "COMMIT;"} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
}

func TestQueryRefusalsHappenBeforePSQL(t *testing.T) {
	cfg := testConfig()
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) { t.Fatal("psql called"); return target.Result{}, nil }}
	reader, _ := NewReader(cfg, fake)
	for _, sql := range []string{`DELETE FROM users WHERE id = 1`, `SELECT pg_read_file('/etc/shadow')`, `SELECT 1; SELECT 2`,
		`COPY (SELECT 1) TO PROGRAM 'id'`, `COPY (SELECT 1) TO '/tmp/x'`, `SELECT dblink('x', 'y')`} {
		_, err := reader.Query(context.Background(), QueryRequest{Database: "app", SQL: sql})
		if _, ok := errors.AsType[*GuardError](err); !ok {
			t.Errorf("Query(%q) error = %v, want GuardError", sql, err)
		}
	}
	_, err := reader.Query(context.Background(), QueryRequest{Database: "host=evil", SQL: "SELECT 1"})
	if _, ok := errors.AsType[*ValidationError](err); !ok {
		t.Fatalf("validation error = %v", err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("psql called %d times before refusal", fake.callCount())
	}
}

func TestQueryTruncationAndRowCap(t *testing.T) {
	cfg := testConfig()
	cfg.QueryMaxRows = 2
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) {
		// partial last CSV line must be dropped when output cap truncated output
		return csvResult("id,name\n1,a\n2,b\n3,c\n4,pa", true), nil
	}}
	reader, _ := NewReader(cfg, fake)
	res, err := reader.Query(context.Background(), QueryRequest{Database: "app", SQL: "SELECT id, name FROM users"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.RowCount != 2 || len(res.Rows) != 2 || res.Rows[1][1] != "b" {
		t.Fatalf("truncated result = %+v", res)
	}
	// complete rows over max rows without output-cap flag
	fake.respond = func(cmd target.Command) (target.Result, error) {
		return csvResult("id\n1\n2\n3\n", false), nil
	}
	res, err = reader.Query(context.Background(), QueryRequest{Database: "app", SQL: "SELECT id FROM users"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.RowCount != 2 {
		t.Fatalf("server cap result = %+v", res)
	}
}

func TestQueryPSErrorAndTransportCodes(t *testing.T) {
	cfg := testConfig()
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) {
		return target.Result{ExitCode: 3, Stderr: []byte("ERROR: syntax error")}, nil
	}}
	reader, _ := NewReader(cfg, fake)
	res, err := reader.Query(context.Background(), QueryRequest{Database: "app", SQL: "SELECT 1"})
	if err != nil || res.ExitCode != 3 || !strings.Contains(res.Stderr, "syntax error") {
		t.Fatalf("psql error result = %+v err=%v", res, err)
	}
	fake.respond = func(cmd target.Command) (target.Result, error) {
		return target.Result{}, errors.New("ssh transport broke")
	}
	res, err = reader.Query(context.Background(), QueryRequest{Database: "app", SQL: "SELECT 1"})
	if err != nil || res.ExitCode != 255 || !strings.Contains(res.Stderr, "ssh transport broke") {
		t.Fatalf("transport result = %+v err=%v", res, err)
	}
	fake.respond = func(cmd target.Command) (target.Result, error) {
		return target.Result{TimedOut: true}, nil
	}
	res, err = reader.Query(context.Background(), QueryRequest{Database: "app", SQL: "SELECT 1"})
	if err != nil || res.ExitCode != 124 || !res.TimedOut {
		t.Fatalf("timeout result = %+v err=%v", res, err)
	}
}

func TestDiscoverSuccessAndOldServer(t *testing.T) {
	cfg := testConfig()
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) {
		return csvResult("database,user,version,server_version_num,databases\npostgres,postgres,\"PostgreSQL 16.2\",160002,\"app\npostgres\"\n", false), nil
	}}
	reader, _ := NewReader(cfg, fake)
	res, err := reader.Discover(context.Background(), DiscoverRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Connected || res.Database != "postgres" || res.User != "postgres" || res.Version == "" ||
		len(res.Databases) != 2 || res.Databases[0] != "app" {
		t.Fatalf("discover = %+v", res)
	}
	cmd := fake.lastCall()
	if !strings.Contains(strings.Join(cmd.Argv, " "), "-d postgres") {
		t.Fatalf("default database argv = %v", cmd.Argv)
	}
	res, err = reader.Discover(context.Background(), DiscoverRequest{Database: "app"})
	if err != nil || !res.Connected || len(res.Databases) != 0 {
		t.Fatalf("discover explicit = %+v err=%v", res, err)
	}
	fake.respond = func(cmd target.Command) (target.Result, error) {
		return csvResult("database,user,version,server_version_num,databases\npostgres,postgres,PostgreSQL 10,100002,\"\"\n", false), nil
	}
	res, err = reader.Discover(context.Background(), DiscoverRequest{})
	if err != nil || res.Connected || !strings.Contains(res.Error, "12 or newer") {
		t.Fatalf("old server = %+v err=%v", res, err)
	}
	fake.respond = func(cmd target.Command) (target.Result, error) {
		return target.Result{ExitCode: 2, Stderr: []byte("psql: error: connection refused")}, nil
	}
	res, err = reader.Discover(context.Background(), DiscoverRequest{})
	if err != nil || res.Connected || res.ExitCode != 2 || !strings.Contains(res.Error, "connection refused") {
		t.Fatalf("failed connect = %+v err=%v", res, err)
	}
	fake.respond = func(cmd target.Command) (target.Result, error) { t.Fatal("psql called"); return target.Result{}, nil }
	_, err = reader.Discover(context.Background(), DiscoverRequest{Host: "8.8.8.8"})
	if _, ok := errors.AsType[*ValidationError](err); !ok {
		t.Fatalf("host validation error = %v", err)
	}
}

type backend struct {
	usersRows    [][]string
	ledgerRows   [][]string
	trigger      bool
	noPK         bool
	delType      string
	updType      string
	tableMissing bool
	cascade      bool
}

func (b backend) csv(header []string, rows ...[]string) target.Result {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	_ = writer.Write(header)
	for _, row := range rows {
		_ = writer.Write(row)
	}
	writer.Flush()
	return csvResult(buf.String(), false)
}

func (b backend) respond(sql string) target.Result {
	switch {
	case strings.Contains(sql, "FROM pg_class c"):
		if b.tableMissing {
			return b.csv([]string{"oid", "schema", "name"})
		}
		return b.csv([]string{"oid", "schema", "name"}, []string{"1", "public", "users"})
	case strings.Contains(sql, "FROM pg_index i"):
		if b.noPK {
			return b.csv([]string{"name"})
		}
		return b.csv([]string{"name"}, []string{"id"})
	case strings.Contains(sql, "FROM pg_trigger"):
		if b.trigger {
			return b.csv([]string{"name"}, []string{"trg"})
		}
		return b.csv([]string{"name"})
	case strings.Contains(sql, "FROM pg_constraint con"):
		if strings.Contains(strings.Join(strings.Fields(sql), ""), "confrelid='1'::oid") {
			fk := fkInfo{Schema: "public", Table: "ledger_entries", OID: "2",
				Del: b.delType, Upd: b.updType, ChildCols: []string{"user_id"}, ParentCols: []string{"id"}}
			data, _ := json.Marshal(fk)
			return b.csv([]string{"info"}, []string{string(data)})
		}
		return b.csv([]string{"info"})
	case strings.Contains(sql, "json_build_object"):
		header := []string{"id", "name", "is_test"}
		rows := b.usersRows
		if strings.Contains(sql, `SELECT * FROM "public"."ledger_entries"`) {
			header = []string{"id", "user_id", "amount"}
			rows = b.ledgerRows
		}
		items := make([]map[string]string, 0, len(rows))
		for _, row := range rows {
			item := map[string]string{}
			for i, col := range header {
				if i < len(row) {
					item[col] = row[i]
				}
			}
			items = append(items, item)
		}
		payload, _ := json.Marshal(map[string]any{"rows": len(items), "items": items})
		return b.csv([]string{"snapshot"}, []string{string(payload)})
	case strings.Contains(sql, `SELECT * FROM "public"."users"`):
		header := []string{"id", "name", "is_test"}
		rows := b.usersRows
		return b.csv(header, rows...)
	case strings.Contains(sql, `SELECT * FROM "public"."ledger_entries"`):
		header := []string{"id", "user_id", "amount"}
		return b.csv(header, b.ledgerRows...)
	default:
		return target.Result{ExitCode: 3, Stderr: []byte("unexpected SQL: " + sql)}
	}
}

func newPreviewReader(t *testing.T, cfg Config, b *backend) (*Adapter, *fakePSQL) {
	t.Helper()
	fake := &fakePSQL{respond: func(cmd target.Command) (target.Result, error) {
		sql := scriptOf(cmd)
		if strings.Contains(sql, "SELECT current_database()") {
			return csvResult("database,user,version,server_version_num,databases\npostgres,postgres,PostgreSQL 16,160000,\"\"\n", false), nil
		}
		return b.respond(sql), nil
	}}
	reader, err := NewReader(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	return reader, fake
}

func TestPreviewDeleteCascade(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRowsPerAction = 10
	b := backend{
		delType: "c", updType: "a", cascade: true,
		usersRows:  [][]string{{"1", "alice", "true"}, {"2", "bob", "true"}},
		ledgerRows: [][]string{{"10", "1", "100"}, {"11", "1", "200"}, {"12", "2", "300"}},
	}
	reader, fake := newPreviewReader(t, cfg, &b)
	var observed int
	preview, err := reader.Preview(context.Background(), PreviewRequest{
		Database: "app", SQL: `DELETE FROM users WHERE is_test = true`, Full: true,
		Observe: func(obs QueryObservation) { observed++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Statement != "delete" || len(preview.Tables) != 2 || preview.RowsAffected != 5 {
		t.Fatalf("preview = %+v", preview)
	}
	targetTable, cascadeTable := preview.Tables[0], preview.Tables[1]
	if targetTable.Table != "public.users" || targetTable.Kind != "target" || targetTable.RowsAffected != 2 ||
		cascadeTable.Table != "public.ledger_entries" || cascadeTable.Kind != "cascade" || cascadeTable.RowsAffected != 3 {
		t.Fatalf("tables = %+v", preview.Tables)
	}
	if targetTable.Fingerprint != FingerprintPKs(targetTable.PKs) || targetTable.Fingerprint == "" {
		t.Fatalf("fingerprint = %q pks=%v", targetTable.Fingerprint, targetTable.PKs)
	}
	if len(targetTable.Examples) != 2 || targetTable.Examples[0]["name"] != "alice" {
		t.Fatalf("examples = %v", targetTable.Examples)
	}
	if targetTable.Before == nil || !targetTable.Before.Complete || targetTable.Before.Rows != 2 ||
		targetTable.Before.SHA256 == "" {
		t.Fatalf("target before snapshot = %+v", targetTable.Before)
	}
	if cascadeTable.Before == nil || !cascadeTable.Before.Complete || cascadeTable.Before.Rows != 3 ||
		cascadeTable.Before.SHA256 == "" {
		t.Fatalf("cascade before snapshot = %+v", cascadeTable.Before)
	}
	if len(cascadeTable.PKs) != 3 || cascadeTable.PKs[0]["id"] != "10" {
		t.Fatalf("cascade pks = %v", cascadeTable.PKs)
	}
	if observed == 0 {
		t.Fatal("internal preview queries were not observed")
	}
	// chain query must include cascade mapping and target where
	foundCascadeSelect := false
	for _, call := range fake.calls {
		sql := scriptOf(call)
		if strings.Contains(sql, `FROM "public"."ledger_entries"`) && !strings.Contains(sql, "json_build_object") {
			foundCascadeSelect = true
			if !strings.Contains(sql, `("user_id") IN (SELECT "id" FROM "public"."users" WHERE is_test = true)`) {
				t.Errorf("cascade condition SQL = %s", sql)
			}
		}
	}
	if !foundCascadeSelect {
		t.Fatal("cascade preview query was not issued")
	}
}

func TestPreviewCheckModeSkipsCounts(t *testing.T) {
	cfg := testConfig()
	b := backend{delType: "r", updType: "a", usersRows: [][]string{{"1", "alice", "true"}}}
	reader, fake := newPreviewReader(t, cfg, &b)
	preview, err := reader.Preview(context.Background(), PreviewRequest{
		Database: "app", SQL: `DELETE FROM users WHERE is_test = true`, Full: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Tables) != 1 || preview.Tables[0].RowsAffected != 0 || preview.Tables[0].PrimaryKey[0] != "id" {
		t.Fatalf("check preview = %+v", preview)
	}
	for _, call := range fake.calls {
		sql := scriptOf(call)
		if strings.Contains(sql, `FROM "public"."users"`) {
			t.Fatal("add_actions check mode issued count/preview query")
		}
	}
}

func TestPreviewRejections(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRowsPerAction = 2
	cases := []struct {
		name string
		b    backend
		sql  string
		want string
	}{
		{"update pk", backend{updType: "a"}, `UPDATE users SET id = 5 WHERE id = 1`, "primary key"},
		{"trigger", backend{updType: "a", trigger: true}, `UPDATE users SET name = 'x' WHERE id = 1`, "trigger"},
		{"set null", backend{delType: "n", updType: "a"}, `DELETE FROM users WHERE is_test = true`, "cascade"},
		{"update cascade", backend{delType: "r", updType: "c"}, `DELETE FROM users WHERE is_test = true`, "cascade"},
		{"no pk", backend{updType: "a", noPK: true}, `UPDATE users SET name = 'x' WHERE id = 1`, "primary key"},
		{"missing table", backend{updType: "a", tableMissing: true}, `UPDATE users SET name = 'x' WHERE id = 1`, "does not exist"},
		{"too many rows", backend{updType: "a", usersRows: [][]string{{"1", "a", "false"}, {"2", "b", "false"}, {"3", "c", "false"}}}, `UPDATE users SET name = 'x' WHERE id = 1`, "limit"},
		{"guard refusal", backend{}, `DROP TABLE users`, "write"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader, _ := newPreviewReader(t, cfg, &tc.b)
			_, err := reader.Preview(context.Background(), PreviewRequest{Database: "app", SQL: tc.sql, Full: true})
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPreviewInsertAndExamples(t *testing.T) {
	cfg := testConfig()
	cfg.PreviewExamplesMax = 1
	b := backend{updType: "a"}
	reader, _ := newPreviewReader(t, cfg, &b)
	preview, err := reader.Preview(context.Background(), PreviewRequest{
		Database: "app", SQL: `INSERT INTO users (id, name) VALUES (1, 'a'), (2, 'b')`, Full: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Statement != "insert" || preview.RowsAffected != 2 || len(preview.Tables) != 1 {
		t.Fatalf("insert preview = %+v", preview)
	}
	table := preview.Tables[0]
	if table.Fingerprint != "" || len(table.PKs) != 0 || len(table.Examples) != 1 || table.Examples[0]["name"] != "'a'" {
		t.Fatalf("insert table preview = %+v", table)
	}
}

func TestPreviewSnapshotIncompleteWhenTableExceedsLimit(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRowsPerAction = 10
	cfg.SnapshotMaxRows = 1
	b := backend{updType: "a", usersRows: [][]string{{"1", "alice", "true"}, {"2", "bob", "true"}}}
	reader, _ := newPreviewReader(t, cfg, &b)
	preview, err := reader.Preview(context.Background(), PreviewRequest{
		Database: "app", SQL: `UPDATE users SET name = 'x' WHERE id = 1`, Full: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := preview.Tables[0].Before
	if snap == nil || snap.Complete || snap.Rows != 2 || snap.SHA256 != "" {
		t.Fatalf("limit snapshot = %+v", snap)
	}
}
