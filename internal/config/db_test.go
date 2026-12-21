// db_test.go: дефолты и валидация db_* ключей конфигурации.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfigFile(t *testing.T, mutate func(map[string]any)) string {
	t.Helper()
	var raw map[string]any
	data, err := json.Marshal(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["model"] = "m"
	raw["pool"] = "p"
	raw["state_dir"] = filepath.Join(t.TempDir(), "state")
	if mutate != nil {
		mutate(raw)
	}
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDBConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DBDefaultHost != "" || cfg.DBDefaultPort != 0 || cfg.DBDefaultDatabase != "postgres" ||
		cfg.DBSuperuser != "postgres" || len(cfg.DBAllowedHosts) != 3 ||
		cfg.DBQueryMaxRows != 500 || cfg.DBPreviewExamplesMax != 5 || cfg.DBMaxRowsPerAction != 1000 ||
		cfg.DBSnapshotMaxRows != 1000 {
		t.Fatalf("db defaults = %+v", cfg)
	}
	for _, d := range []Duration{cfg.DBStatementTimeout, cfg.DBLockTimeout, cfg.DBIdleInTxTimeout,
		cfg.DBQueryTimeout, cfg.DBExecTimeout, cfg.DBDumpTimeout, cfg.DBRestoreTimeout, cfg.DBDumpLockTimeout} {
		if d.Duration() <= 0 {
			t.Fatalf("db timeout not positive: %v", d)
		}
	}
	path := writeConfigFile(t, nil)
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DBDefaultDatabase != "postgres" || loaded.DBQueryMaxRows != 500 ||
		loaded.DBSnapshotMaxRows != 1000 || loaded.DBExecTimeout.Duration().Seconds() != 60 {
		t.Fatalf("loaded defaults = %+v", loaded)
	}
}

func TestDBConfigValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"empty database", func(m map[string]any) { m["db_default_database"] = "" }, "db_default_database"},
		{"dsn database", func(m map[string]any) { m["db_default_database"] = "postgresql://x" }, "db_default_database"},
		{"space database", func(m map[string]any) { m["db_default_database"] = "a b" }, "db_default_database"},
		{"dotdot database", func(m map[string]any) { m["db_default_database"] = "a..b" }, "db_default_database"},
		{"bad superuser upper", func(m map[string]any) { m["db_superuser"] = "Postgres" }, "db_superuser"},
		{"bad superuser dash", func(m map[string]any) { m["db_superuser"] = "-postgres" }, "db_superuser"},
		{"port negative", func(m map[string]any) { m["db_default_port"] = -1 }, "db_default_port"},
		{"port too large", func(m map[string]any) { m["db_default_port"] = 70000 }, "db_default_port"},
		{"host not allowed default", func(m map[string]any) { m["db_default_host"] = "8.8.8.8" }, "db_default_host"},
		{"bad allowed host", func(m map[string]any) { m["db_allowed_hosts"] = []string{"ok", "bad host"} }, "db_allowed_hosts"},
		{"empty allowed hosts", func(m map[string]any) { m["db_allowed_hosts"] = []string{} }, "db_allowed_hosts"},
		{"duplicate allowed host", func(m map[string]any) { m["db_allowed_hosts"] = []string{"localhost", "localhost"} }, "db_allowed_hosts"},
		{"negative max rows", func(m map[string]any) { m["db_max_rows_per_action"] = -5 }, "db_max_rows_per_action"},
		{"zero query rows", func(m map[string]any) { m["db_query_max_rows"] = 0 }, "db_query_max_rows"},
		{"zero examples", func(m map[string]any) { m["db_preview_examples_max"] = 0 }, "db_preview_examples_max"},
		{"zero snapshot rows", func(m map[string]any) { m["db_snapshot_max_rows"] = 0 }, "db_snapshot_max_rows"},
		{"zero timeout", func(m map[string]any) { m["db_query_timeout"] = "0s" }, "db_query_timeout"},
		{"negative timeout", func(m map[string]any) { m["db_exec_timeout"] = "-1s" }, "db_exec_timeout"},
		{"bad lock timeout", func(m map[string]any) { m["db_dump_lock_timeout"] = "nope" }, "db_dump_lock_timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfigFile(t, tc.mutate)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want mention of %s", err, tc.want)
			}
		})
	}
	// default host listed in allowed hosts is accepted
	path := writeConfigFile(t, func(m map[string]any) {
		m["db_default_host"] = "localhost"
		m["db_default_port"] = 5432
		m["db_allowed_hosts"] = []string{"localhost"}
	})
	cfg, err := Load(path)
	if err != nil || cfg.DBDefaultHost != "localhost" || cfg.DBDefaultPort != 5432 {
		t.Fatalf("valid db config = %+v err=%v", cfg, err)
	}
}
