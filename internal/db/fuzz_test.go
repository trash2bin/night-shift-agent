// fuzz_test.go: инварианты guard: write никогда не проходит read, ошибки короткие и детерминированные.
package db

import (
	"strings"
	"testing"
)

func FuzzCheckGuards(f *testing.F) {
	seeds := []string{
		`SELECT id FROM users WHERE id = 1`,
		`SELECT count(*) FROM users`,
		`DELETE FROM users WHERE id = 1`,
		`UPDATE users SET name = 'x' WHERE id = 1`,
		`INSERT INTO users (name) VALUES ('x')`,
		`WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d`,
		`SELECT pg_read_file('/etc/passwd')`,
		`SELECT * FROM pg_authid`,
		`UPDATE users SET x = nextval('s') WHERE id = 1`,
		`DELETE FROM users WHERE id = 1; DROP TABLE users`,
		`SELECT * FROM users WHERE id IN (SELECT id FROM admins)`,
		`UPDATE users SET name = 'x'`,
		`DELETE FROM pg_catalog.pg_authid WHERE oid = 1`,
		`SELECT row_number() OVER () FROM users`,
		`SELECT 1 FOR UPDATE`,
		`SELECT * INTO t FROM users`,
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		read, readErr := CheckRead(sql, 10)
		if readErr == nil {
			if strings.TrimSpace(read.Canonical) == "" || strings.Contains(read.Canonical, ";") {
				t.Fatalf("accepted read has invalid canonical %q", read.Canonical)
			}
			if !strings.Contains(read.SQL, "AS agent_query LIMIT 11") {
				t.Fatalf("wrapped read missing limit: %q", read.SQL)
			}
			if _, err := CheckRead(read.Canonical, 10); err != nil {
				t.Fatalf("canonical read rejected: %v (%q)", err, read.Canonical)
			}
			read2, readErr2 := CheckRead(sql, 10)
			if readErr2 != nil || read2.Canonical != read.Canonical {
				t.Fatalf("non-deterministic read canonical: %q vs %q", read.Canonical, read2.Canonical)
			}
		} else {
			assertShortGuardError(t, readErr)
			if readErr2 := func() error { _, err := CheckRead(sql, 10); return err }(); readErr2 == nil || readErr2.Error() != readErr.Error() {
				t.Fatalf("non-deterministic read error: %v vs %v", readErr, readErr2)
			}
		}
		write, writeErr := CheckWrite(sql)
		if writeErr == nil {
			if readErr == nil {
				t.Fatalf("write %q also passed CheckRead", sql)
			}
			if strings.TrimSpace(write.Canonical) == "" || strings.Contains(write.Canonical, ";") {
				t.Fatalf("accepted write has invalid canonical %q", write.Canonical)
			}
			if write.Kind != "insert" && write.Kind != "update" && write.Kind != "delete" {
				t.Fatalf("unexpected write kind %q", write.Kind)
			}
			if _, err := CheckWrite(write.Canonical); err != nil {
				t.Fatalf("canonical write rejected: %v (%q)", err, write.Canonical)
			}
		} else {
			assertShortGuardError(t, writeErr)
		}
	})
}

func assertShortGuardError(t *testing.T, err error) {
	t.Helper()
	text := err.Error()
	if text == "" || strings.Contains(text, "\n") || len([]rune(text)) > 150 {
		t.Fatalf("guard error is not short/single-line: %q", text)
	}
	guardErr, ok := err.(*GuardError)
	if !ok || guardErr.Kind == "" {
		t.Fatalf("guard error has no kind: %#v", err)
	}
}
