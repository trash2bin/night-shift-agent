// reload_test.go: горячая перезагрузка политики и правил без рестарта.
package gate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeFileAt(t *testing.T, path, content string, offset time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(offset)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func protectedPolicyJSON(t *testing.T, rule, exact string) string {
	t.Helper()
	return string(mutatePolicyJSON(t, func(doc map[string]any) {
		doc["paths"].(map[string]any)["protected_files"] = []any{
			map[string]any{"rule": rule, "exact": []any{exact}},
		}
	}))
}

func TestReloaderHotReload(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	rulesPath := filepath.Join(dir, "rules.json")
	writeFileAt(t, policyPath, protectedPolicyJSON(t, "forbidden-write-calibration-a", "/srv/a"), time.Second)
	reloader, warnings, err := NewReloader(policyPath, rulesPath)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if got := reloader.Classify("echo x > /srv/a"); got.Rule != "forbidden-write-calibration-a" {
		t.Fatalf("initial policy result = %+v", got)
	}

	writeFileAt(t, policyPath, protectedPolicyJSON(t, "forbidden-write-calibration-b", "/srv/bb"), 2*time.Second)
	if got := reloader.Classify("echo x > /srv/bb"); got.Rule != "forbidden-write-calibration-b" {
		t.Fatalf("updated policy result = %+v", got)
	}

	writeFileAt(t, rulesPath, `{"read":[{"name":"calibration-read","argv_prefix":["systemctl","list-dependencies"]}]}`, 3*time.Second)
	if got := reloader.Classify("systemctl list-dependencies nginx"); got != (Result{Class: Read, Rule: "calibration-read"}) {
		t.Fatalf("updated rules result = %+v", got)
	}

	writeFileAt(t, policyPath, `{`, 4*time.Second)
	if got := reloader.Classify("systemctl list-dependencies nginx"); got != (Result{Class: Read, Rule: "calibration-read"}) {
		t.Fatalf("invalid policy replaced engine: %+v", got)
	}
	if reloader.LastError() == nil || !strings.Contains(reloader.LastError().Error(), "gate policy") {
		t.Fatalf("LastError = %v, want policy error", reloader.LastError())
	}

	writeFileAt(t, policyPath, protectedPolicyJSON(t, "forbidden-write-calibration-c", "/srv/ccc"), 5*time.Second)
	if got := reloader.Classify("echo x > /srv/ccc"); got.Rule != "forbidden-write-calibration-c" {
		t.Fatalf("recovered policy result = %+v", got)
	}
	if reloader.LastError() != nil {
		t.Fatalf("LastError after recovery = %v", reloader.LastError())
	}
}

func commandPolicyJSON(t *testing.T, mutate func(map[string]any)) string {
	t.Helper()
	return string(mutatePolicyJSON(t, mutate))
}

func TestReloaderAnalyzeCommandAndExecDirs(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.jsonc")
	writeFileAt(t, policyPath, commandPolicyJSON(t, func(doc map[string]any) {
		doc["writes"].(map[string]any)["exec_dirs"] = []any{"/srv/bin"}
	}), time.Second)
	reloader, _, err := NewReloader(policyPath, "")
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	if got := reloader.ExecDirs(); len(got) != 1 || got[0] != "/srv/bin" {
		t.Fatalf("ExecDirs = %v", got)
	}
	if got := reloader.AnalyzeCommand([]string{"tee", "-Z", "/tmp/x"}, "", "/home/ops"); len(got.Reasons) == 0 {
		t.Fatalf("unknown tee flag must fail closed: %+v", got)
	}
	writeFileAt(t, policyPath, commandPolicyJSON(t, func(doc map[string]any) {
		writes := doc["writes"].(map[string]any)
		writes["exec_dirs"] = []any{"/opt/bin"}
		tee := writes["tee_flags"].(map[string]any)
		tee["bool_flags"] = append(tee["bool_flags"].([]any), "-Z")
	}), 2*time.Second)
	if got := reloader.ExecDirs(); len(got) != 1 || got[0] != "/opt/bin" {
		t.Fatalf("ExecDirs after reload = %v", got)
	}
	if got := reloader.AnalyzeCommand([]string{"tee", "-Z", "/tmp/x"}, "", "/home/ops"); len(got.Reasons) != 0 {
		t.Fatalf("reloaded tee flag must be accepted: %+v", got)
	}
}

func TestNewReloaderRejectsBrokenInitialPolicy(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewReloader(policyPath, ""); err == nil {
		t.Fatal("NewReloader expected error")
	}
}

func TestNewReloaderRejectsBrokenInitialRules(t *testing.T) {
	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "rules.jsonc")
	if err := os.WriteFile(rulesPath, []byte(`{"read": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewReloader("", rulesPath); err == nil {
		t.Fatal("NewReloader expected error")
	}
	if err := os.WriteFile(rulesPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewReloader("", rulesPath); err == nil {
		t.Fatal("NewReloader expected error for empty rules")
	}
}

func TestReloaderClearsErrorAfterFileRemoved(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.jsonc")
	reloader, _, err := NewReloader(policyPath, "")
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	if err := os.WriteFile(policyPath, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reloader.Classify("cat /etc/hosts"); got.Class != Read {
		t.Fatalf("broken policy replaced engine: %+v", got)
	}
	if reloader.LastError() == nil {
		t.Fatal("LastError is nil after broken policy")
	}
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	if got := reloader.Classify("cat /etc/hosts"); got.Class != Read {
		t.Fatalf("default engine classify = %+v", got)
	}
	if reloader.LastError() != nil {
		t.Fatalf("LastError after delete = %v, want nil", reloader.LastError())
	}
}

func TestReloaderConcurrent(t *testing.T) {
	reloader, _, err := NewReloader("", "")
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_ = reloader.Classify("cat /etc/hosts")
				_ = reloader.Engine()
				_ = reloader.LastError()
				_, _ = reloader.Reload()
			}
		})
	}
	wg.Wait()
}
