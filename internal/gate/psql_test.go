// psql_test.go: отдельное правило forbidden-psql, подсказка тулов и неослабляемость override.
package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPSQLRuleAndHint(t *testing.T) {
	cases := []string{
		"psql -c 'select 1'",
		"sudo -u postgres psql -c 'DROP DATABASE app'",
		"sudo -n -u postgres psql -d app",
		"env psql -c 'select 1'",
		"nice -n 5 psql -c 'select 1'",
		"timeout 5 psql -c 'select 1'",
		"echo x | psql",
		"/usr/bin/psql -c 'select 1'",
	}
	for _, command := range cases {
		got := Classify(command)
		if got.Class != Forbidden || got.Rule != "forbidden-psql" {
			t.Errorf("Classify(%q) = %+v, want forbidden-psql", command, got)
			continue
		}
		if got.Cause != "use db_connect/db_query; change data via an sql_exec plan action" {
			t.Errorf("Classify(%q) cause = %q", command, got.Cause)
		}
		if strings.Contains(got.Cause, "sql_exec tool") || strings.Contains(got.Cause, "tool sql_exec") {
			t.Errorf("cause calls sql_exec a tool: %q", got.Cause)
		}
	}
}

func TestDatabaseClientsOtherThanPSQLStayForbiddenDatabase(t *testing.T) {
	for _, command := range []string{"dropdb app", "createdb app", "createuser app", "pg_dump app", "pg_restore d"} {
		got := Classify(command)
		if got.Class != Forbidden || got.Rule != "forbidden-database" {
			t.Errorf("Classify(%q) = %+v, want forbidden-database", command, got)
		}
	}
}

func TestPSQLOverrideCannotLoosen(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{
		`{"read":[{"name":"loosen-psql","argv_prefix":["psql"]}]}`,
		`{"read":[{"name":"loosen-sudo-psql","argv_prefix":["sudo","psql"]}]}`,
		`{"forbid":[{"name":"custom-psql","argv_prefix":["psql"]}]}`,
	} {
		path := filepath.Join(dir, "rules.jsonc")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		engine, _, err := LoadOverride(path)
		if err != nil {
			t.Fatal(err)
		}
		got := engine.Classify("psql -c 'select 1'")
		if got.Class != Forbidden || got.Rule != "forbidden-psql" {
			t.Errorf("override %s -> %+v, want forbidden-psql", body, got)
		}
		if got := engine.Classify("sudo -u postgres psql"); got.Class != Forbidden || got.Rule != "forbidden-psql" {
			t.Errorf("override sudo psql -> %+v", got)
		}
	}
}

func TestPSQLNotInReadAllowlist(t *testing.T) {
	got := Classify("psql -c 'select 1'")
	if got.Class == Read {
		t.Fatal("psql became a read command")
	}
	if got.Rule == "read-psql" {
		t.Fatal("psql got a read rule")
	}
}
