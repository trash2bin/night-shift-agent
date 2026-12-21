// sqlguard_test.go: фикстуры атак и канонической формы read/write SQL guard без сети.
package db

import (
	"strings"
	"testing"
)

func TestCheckReadAcceptsSimpleSelect(t *testing.T) {
	cases := []string{
		`SELECT id, name FROM users LIMIT 5`,
		`SELECT count(*) FROM users WHERE id IN (1, 2) AND name LIKE 'a%'`,
		`SELECT CASE WHEN x > 0 THEN 1 ELSE 2 END, COALESCE(a, b), a::int FROM t JOIN u ON t.id = u.id ORDER BY 1 DESC LIMIT 10 OFFSET 1`,
		`SELECT current_user, session_user, current_database(), now(), lower(name) FROM users`,
		`SELECT DISTINCT id FROM users WHERE id IS DISTINCT FROM 1 AND name ILIKE '%x%'`,
		`SELECT id FROM users WHERE id BETWEEN 1 AND 5 AND deleted_at IS NULL`,
		`SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'users'`,
		`SELECT id FROM users WHERE id = 1; -- ok`,
		`SELECT a.b FROM users a JOIN accounts b ON a.id = b.user_id`,
	}
	for _, sql := range cases {
		check, err := CheckRead(sql, 10)
		if err != nil {
			t.Errorf("CheckRead(%q) failed: %v", sql, err)
			continue
		}
		if !strings.Contains(check.SQL, "AS agent_query LIMIT 11") {
			t.Errorf("wrapped SQL = %q, want LIMIT 11", check.SQL)
		}
		if _, err := CheckRead(check.Canonical, 10); err != nil {
			t.Errorf("canonical %q is not accepted again: %v", check.Canonical, err)
		}
	}
}

func TestCheckReadCanonicalStripsComments(t *testing.T) {
	check, err := CheckRead(`SELECT id FROM users WHERE id = 1; -- ok`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(check.Canonical, "--") || strings.Contains(check.Canonical, ";") {
		t.Fatalf("canonical = %q, want no comments/semicolon", check.Canonical)
	}
	if check.Canonical != "SELECT id FROM users WHERE id = 1" {
		t.Fatalf("canonical = %q", check.Canonical)
	}
}

func TestCheckReadRejectsAttacks(t *testing.T) {
	cases := []string{
		`SELECT 1; DELETE FROM users`,
		`WITH d AS (SELECT 1) SELECT * FROM d`,
		`SELECT * FROM (SELECT 1) x`,
		`SELECT * FROM users UNION SELECT * FROM admins`,
		`SELECT * FROM users INTERSECT SELECT * FROM admins`,
		`SELECT 1 FOR UPDATE`,
		`SELECT 1 FOR SHARE`,
		`SELECT * INTO copy FROM users`,
		`SELECT row_number() OVER () FROM users`,
		`SELECT * FROM users, LATERAL (SELECT 1) x`,
		`SELECT pg_read_file('/etc/shadow')`,
		`SELECT pg_sleep(1)`,
		`SELECT nextval('s')`,
		`SELECT setval('s', 1)`,
		`SELECT set_config('x', 'y', false)`,
		`SELECT dblink('x', 'y')`,
		`SELECT pg_terminate_backend(1)`,
		`SELECT lo_import('/etc/passwd')`,
		`SELECT query_to_xml('select 1', true, false, '')`,
		`SELECT * FROM pg_authid`,
		`SELECT * FROM pg_catalog.pg_shadow`,
		`SELECT * FROM pg_user_mappings`,
		`SELECT * FROM pg_largeobject`,
		`SELECT * FROM pg_toast.pg_toast_1`,
		`DELETE FROM users WHERE id = 1`,
		`INSERT INTO users (name) VALUES ('x')`,
		`UPDATE users SET name = 'x' WHERE id = 1`,
		`COPY users TO stdout`,
		`COPY (SELECT 1) TO PROGRAM 'id'`,
		`COPY (SELECT 1) TO '/tmp/x'`,
		`SET statement_timeout = 0`,
		`CREATE TABLE t (x int)`,
		`DROP TABLE users`,
		`SELECT * FROM generate_series(1, 10)`,
		`SELECT 1; SELECT 2`,
		`SHOW server_version`,
		`SELECT * FROM users WHERE id = (SELECT id FROM users LIMIT 1)`,
		`SELECT * FROM users WHERE id IN (SELECT id FROM admins)`,
	}
	for _, sql := range cases {
		if _, err := CheckRead(sql, 10); err == nil {
			t.Errorf("CheckRead(%q) accepted, want refusal", sql)
		} else if !strings.Contains(err.Error(), ":") {
			t.Errorf("CheckRead(%q) error %q has no kind", sql, err)
		}
	}
}

func TestCheckWriteAcceptsSimpleDML(t *testing.T) {
	cases := []struct {
		sql       string
		kind      string
		table     string
		schema    string
		where     string
		columns   []string
		valuesLen int
	}{
		{`INSERT INTO users (name, bonus) VALUES ('a', 1 + 2)`, "insert", "users", "", "", []string{"name", "bonus"}, 1},
		{`INSERT INTO public.users (id, name) VALUES (1, 'a'), (2, 'b')`, "insert", "users", "public", "", []string{"id", "name"}, 2},
		{`UPDATE users SET bonus = bonus + 100 WHERE id IN (1, 2)`, "update", "users", "", "id IN (1, 2)", []string{"bonus"}, 0},
		{`UPDATE public.users SET bonus = 5, name = upper(name) WHERE id = 1`, "", "", "", "", nil, 0},
		{`UPDATE public.users SET bonus = 5 WHERE id = 1 AND active = true`, "update", "users", "public", "id = 1 AND active = true", []string{"bonus"}, 0},
		{`DELETE FROM users WHERE is_test = true`, "delete", "users", "", "is_test = true", nil, 0},
		{`DELETE FROM public.users WHERE id IN (1, 2); -- comment`, "delete", "users", "public", "id IN (1, 2)", nil, 0},
		{`DELETE FROM users WHERE name IS NOT NULL AND id BETWEEN 1 AND 2`, "delete", "users", "", "name IS NOT NULL AND id BETWEEN 1 AND 2", nil, 0},
	}
	for _, tc := range cases {
		info, err := CheckWrite(tc.sql)
		if tc.kind == "" {
			if err == nil {
				t.Errorf("CheckWrite(%q) accepted, want refusal", tc.sql)
			}
			continue
		}
		if err != nil {
			t.Errorf("CheckWrite(%q) failed: %v", tc.sql, err)
			continue
		}
		if info.Kind != tc.kind || info.Table != tc.table || info.Schema != tc.schema {
			t.Errorf("CheckWrite(%q) = %s %s.%s", tc.sql, info.Kind, info.Schema, info.Table)
		}
		if tc.where != "" && info.WhereSQL != tc.where {
			t.Errorf("CheckWrite(%q) where = %q, want %q", tc.sql, info.WhereSQL, tc.where)
		}
		if len(tc.columns) > 0 && strings.Join(info.Columns, ",") != strings.Join(tc.columns, ",") {
			t.Errorf("CheckWrite(%q) columns = %v, want %v", tc.sql, info.Columns, tc.columns)
		}
		if len(info.Values) != tc.valuesLen {
			t.Errorf("CheckWrite(%q) values = %d, want %d", tc.sql, len(info.Values), tc.valuesLen)
		}
		if strings.Contains(info.Canonical, "--") || strings.Contains(info.Canonical, ";") {
			t.Errorf("canonical %q contains comment/semicolon", info.Canonical)
		}
		if _, err := CheckWrite(info.Canonical); err != nil {
			t.Errorf("canonical %q rejected on recheck: %v", info.Canonical, err)
		}
	}
}

func TestCheckWriteRejectsAttacks(t *testing.T) {
	cases := []string{
		`DELETE FROM users WHERE id = 1; DROP TABLE users`,
		`WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d`,
		`EXPLAIN ANALYZE DELETE FROM users WHERE id = 1`,
		`DELETE FROM users`,
		`UPDATE users SET bonus = 1`,
		`UPDATE users SET bonus = nextval('s') WHERE id = 1`,
		`UPDATE users SET bonus = 1 WHERE pg_sleep(1) IS NULL`,
		`DELETE FROM users WHERE pg_sleep(1) IS NULL`,
		`DELETE FROM users WHERE name = current_user`,
		`INSERT INTO users (name) SELECT name FROM other`,
		`UPDATE users SET bonus = 1 FROM other WHERE users.id = other.id`,
		`DELETE FROM users USING other WHERE users.id = other.id`,
		`UPDATE users u SET bonus = 1 WHERE u.id = 1`,
		`UPDATE pg_catalog.pg_authid SET rolname = 'x' WHERE oid = 1`,
		`INSERT INTO pg_catalog.t (a) VALUES (1)`,
		`DELETE FROM information_schema.t WHERE x = 1`,
		`DELETE FROM pg_toast.t WHERE x = 1`,
		`DELETE FROM users WHERE id = 1 RETURNING *`,
		`INSERT INTO users (id) VALUES (1) ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO users VALUES (1)`,
		`INSERT INTO users (id) VALUES (nextval('s'))`,
		`UPDATE users SET bonus = pg_read_file('/x') WHERE id = 1`,
		`DELETE FROM users WHERE id = (SELECT id FROM users LIMIT 1)`,
		`DELETE FROM users WHERE id IN (SELECT id FROM other)`,
		`TRUNCATE users`,
		`COPY users TO '/tmp/x'`,
		`COPY (SELECT 1) TO PROGRAM 'id'`,
		`SET statement_timeout = 0`,
		`CREATE TABLE x (a int)`,
		`GRANT ALL ON users TO public`,
		`DELETE FROM users WHERE id = 1 AND bonus = nextval('s')`,
		`INSERT INTO users (name) VALUES (pg_sleep(1))`,
		`UPDATE users SET bonus = bonus WHERE id = 1 AND bonus = 1 OR pg_sleep(1) IS NULL`,
	}
	for _, sql := range cases {
		if _, err := CheckWrite(sql); err == nil {
			t.Errorf("CheckWrite(%q) accepted, want refusal", sql)
		}
	}
}

func TestWriteNeverPassesRead(t *testing.T) {
	writes := []string{
		`INSERT INTO users (name) VALUES ('x')`,
		`UPDATE users SET name = 'x' WHERE id = 1`,
		`DELETE FROM users WHERE id = 1`,
	}
	for _, sql := range writes {
		if _, err := CheckRead(sql, 10); err == nil {
			t.Errorf("CheckRead accepted write %q", sql)
		}
	}
}

func TestGuardErrorsAreShortAndDeterministic(t *testing.T) {
	for _, sql := range []string{`SELECT pg_sleep(1) FROM users`, `DELETE FROM users`, `WITH x AS (SELECT 1) SELECT * FROM x`} {
		_, err1 := CheckRead(sql, 10)
		_, err2 := CheckRead(sql, 10)
		if err1 == nil || err2 == nil || err1.Error() != err2.Error() {
			t.Errorf("errors differ for %q: %v / %v", sql, err1, err2)
		}
		if len([]rune(err1.Error())) > 120 || strings.Contains(err1.Error(), "\n") {
			t.Errorf("error not short/single-line: %q", err1.Error())
		}
	}
}
