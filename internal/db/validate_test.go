// validate_test.go: проверки database/host/port/superuser, путей бэкапов и конфига без сети.
package db

import (
	"strings"
	"testing"
	"time"
)

func testConfig() Config {
	return Config{
		DefaultDatabase: "postgres", Superuser: "postgres",
		AllowedHosts: []string{"localhost", "127.0.0.1", "::1"},
		QueryMaxRows: 10, PreviewExamplesMax: 2, MaxRowsPerAction: 5, SnapshotMaxRows: 1000,
		StatementTimeout: 10 * time.Second, LockTimeout: 2 * time.Second,
		IdleInTransactionTimeout: 15 * time.Second, QueryTimeout: 15 * time.Second,
		ExecTimeout: 60 * time.Second, DumpTimeout: 600 * time.Second,
		RestoreTimeout: 600 * time.Second, DumpLockTimeout: 30 * time.Second,
		ReadOutputCap: 1024, BackupsRoot: "/state/backups",
	}
}

func TestEndpointValidation(t *testing.T) {
	cfg := testConfig()
	for _, bad := range []string{"host=evil user=x", "postgresql://x", "a..b", "a b", "a=b", "", strings.Repeat("a", 64), "a/b", "a\x00b"} {
		if err := ValidateDatabase(bad); err == nil {
			t.Errorf("ValidateDatabase(%q) accepted", bad)
		}
	}
	for _, good := range []string{"postgres", "app_db", "app-1.2", "A9"} {
		if err := ValidateDatabase(good); err != nil {
			t.Errorf("ValidateDatabase(%q) rejected: %v", good, err)
		}
	}
	for _, bad := range []string{"Postgres", "-x", "1user", "", "a b", "postgres;drop"} {
		if err := ValidateSuperuser(bad); err == nil {
			t.Errorf("ValidateSuperuser(%q) accepted", bad)
		}
	}
	for _, port := range []int{-1, 65536} {
		if err := ValidatePort(port); err == nil {
			t.Errorf("ValidatePort(%d) accepted", port)
		}
	}
	for _, port := range []int{0, 1, 5432, 65535} {
		if err := ValidatePort(port); err != nil {
			t.Errorf("ValidatePort(%d) rejected: %v", port, err)
		}
	}
	if _, err := cfg.ResolveEndpoint("app", "8.8.8.8", 0); err == nil || !strings.Contains(err.Error(), "host is not allowed") {
		t.Fatalf("host pivot error = %v", err)
	}
	if _, err := cfg.ResolveEndpoint("app", "localhost", 0); err != nil {
		t.Fatalf("allowed host rejected: %v", err)
	}
	if _, err := cfg.ResolveEndpoint("", "", 0); err == nil {
		t.Fatal("empty database accepted")
	}
	if _, err := cfg.ResolveEndpoint("app", "", 70000); err == nil {
		t.Fatal("bad port accepted")
	}
	ep, err := cfg.ResolveEndpoint("app", "", 0)
	if err != nil || ep.Host != cfg.DefaultHost || ep.Port != cfg.DefaultPort {
		t.Fatalf("resolved = %+v, err=%v", ep, err)
	}
	// stored endpoint must not apply new defaults
	cfg.DefaultHost = "localhost"
	ep, err = cfg.ResolveStoredEndpoint("app", "", 0)
	if err != nil || ep.Host != "" || ep.Port != 0 {
		t.Fatalf("stored endpoint changed by defaults: %+v, err=%v", ep, err)
	}
}

func TestSanitizeAndBackupPath(t *testing.T) {
	for _, input := range []string{"../../etc/passwd", "a/b", "db name", "..", "."} {
		out := SanitizeName(input)
		if strings.ContainsAny(out, "/\\") || out == "." || out == ".." || out == "" {
			t.Errorf("SanitizeName(%q) = %q", input, out)
		}
	}
	cfg := testConfig()
	ep := Endpoint{Database: "app", Host: "localhost", Port: 5432}
	path := cfg.BackupPath("7", "7-1", ep)
	want := "/state/backups/7/db/7-1/app/localhost-5432.dump"
	if path != want {
		t.Fatalf("BackupPath = %q, want %q", path, want)
	}
	ep2 := Endpoint{Database: "../x", Host: "", Port: 0}
	path2 := cfg.BackupPath("7", "7-1", ep2)
	if strings.Contains(path2, "..") || !strings.Contains(path2, "/db/7-1/") {
		t.Fatalf("unsanitized backup path = %q", path2)
	}
}
