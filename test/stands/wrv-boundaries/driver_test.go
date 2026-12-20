//go:build wrvstand

// driver_test.go: точка входа и общие помощники детерминированного стенда wrv-boundaries.
package wrvstand_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/jsonc"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// checkReport считает проверки стенда и печатает PASS/FAIL по каждой.
type checkReport struct {
	total  int
	passed int
	failed int
}

func (r *checkReport) run(group, name string, fn func() error) {
	r.total++
	defer func() {
		if rec := recover(); rec != nil {
			r.failed++
			fmt.Printf("FAIL: [%s] %s: panic: %v\n", group, name, rec)
		}
	}()
	if err := fn(); err != nil {
		r.failed++
		fmt.Printf("FAIL: [%s] %s: %v\n", group, name, err)
		return
	}
	r.passed++
	fmt.Printf("PASS: [%s] %s\n", group, name)
}

func (r *checkReport) finish(t *testing.T) {
	fmt.Printf("%d/%d checks passed\n", r.passed, r.total)
	if r.failed > 0 {
		t.Errorf("%d/%d checks failed", r.failed, r.total)
	}
}

// standEnv окружение драйвера: реальный SSH-таргет, локальный temp и remote-каталог.
type standEnv struct {
	ctx    context.Context
	host   string
	ssh    *target.SSH
	dir    string
	root   string
	logger *slog.Logger
}

func TestWRVStand(t *testing.T) {
	addr := strings.TrimSpace(os.Getenv("WRV_SSH_ADDR"))
	if addr == "" {
		t.Skip("WRV_SSH_ADDR is not set; use test/stands/wrv-boundaries/run.sh")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	key := strings.TrimSpace(os.Getenv("WRV_SSH_KEY"))
	if key == "" {
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		key = filepath.Join(root, "secrets", "lab_key")
	}
	user := strings.TrimSpace(os.Getenv("WRV_SSH_USER"))
	if user == "" {
		user = "ops"
	}
	host := strings.TrimSpace(os.Getenv("WRV_HOST"))
	if host == "" {
		host = "wrv-target"
	}
	mem, err := memory.NewStore(filepath.Join(dir, "memory"), 4096, logger)
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := target.NewSSH(target.SSHOptions{
		Host: host, Addr: addr, User: user, KeyPath: key,
		OutputCap: 262144, Pinner: mem, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &standEnv{
		ctx: context.Background(), host: host, ssh: ssh, dir: dir, logger: logger,
		root: fmt.Sprintf("/tmp/wrv-stand-%d", time.Now().UnixNano()),
	}
	t.Cleanup(e.cleanup)
	report := &checkReport{}
	if err := e.prepare(); err != nil {
		report.run("setup", "target SSH and passwordless sudo", func() error { return err })
		report.finish(t)
		return
	}
	report.run("setup", "target SSH and passwordless sudo", func() error { return nil })

	filter := strings.TrimSpace(os.Getenv("WRV_FILTER"))
	groups := []struct {
		name string
		fn   func(*standEnv, *checkReport)
	}{
		{"sensitive", runSensitiveGroup},
		{"integrity", runIntegrityGroup},
		{"outcomes", runOutcomesGroup},
	}
	for _, group := range groups {
		if filter != "" && !strings.Contains(group.name, filter) {
			continue
		}
		group.fn(e, report)
	}
	report.finish(t)
}

func (e *standEnv) prepare() error {
	res, err := e.execArgv([]string{"id", "-u"}, nil)
	if err != nil {
		return fmt.Errorf("ssh: %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("ssh id exit %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	res, err = e.execArgv([]string{"sudo", "-n", "id", "-u"}, nil)
	if err != nil {
		return fmt.Errorf("sudo over ssh: %w", err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) != "0" {
		return fmt.Errorf("passwordless sudo failed: exit=%d stdout=%q stderr=%q",
			res.ExitCode, string(res.Stdout), string(res.Stderr))
	}
	if err := e.mustRun("mkdir", "-p", "-m", "0700", e.root); err != nil {
		return err
	}
	return nil
}

func (e *standEnv) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = e.ssh.Exec(ctx, target.Command{Argv: []string{"rm", "-rf", "--", e.root}})
}

func (e *standEnv) execArgv(argv []string, stdin []byte) (target.Result, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
	defer cancel()
	return e.ssh.Exec(ctx, target.Command{Argv: argv, Stdin: stdin})
}

func (e *standEnv) execShell(script string) (target.Result, error) {
	return e.execArgv([]string{"/bin/bash", "-c", script}, nil)
}

func (e *standEnv) mustRun(argv ...string) error {
	res, err := e.execArgv(argv, nil)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("remote %s exit %d: %s", strings.Join(argv, " "), res.ExitCode,
			strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}

func (e *standEnv) mustShell(script string) error {
	res, err := e.execShell(script)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("remote shell exit %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}

func (e *standEnv) subdir(name string) (string, error) {
	dir := filepath.Join(e.root, name)
	if err := e.mustRun("mkdir", "-p", "-m", "0700", dir); err != nil {
		return "", err
	}
	return dir, nil
}

func (e *standEnv) writeFile(path string, data []byte) error {
	res, err := e.execArgv([]string{"/bin/bash", "-c", `cat > "$1"`, "_", path}, data)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("write %s exit %d: %s", path, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}

func (e *standEnv) readFile(path string) (string, error) {
	res, err := e.execArgv([]string{"cat", "--", path}, nil)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("read %s exit %d: %s", path, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return string(res.Stdout), nil
}

func (e *standEnv) fileExists(path string) (bool, error) {
	res, err := e.execArgv([]string{"test", "-e", path}, nil)
	if err != nil {
		return false, err
	}
	switch res.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("test -e %s exit %d: %s", path, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
}

func (e *standEnv) isSymlink(path string) (bool, error) {
	res, err := e.execArgv([]string{"test", "-L", path}, nil)
	if err != nil {
		return false, err
	}
	switch res.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("test -L %s exit %d: %s", path, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
}

func (e *standEnv) sha256WithSudo(path string) (string, error) {
	res, err := e.execArgv([]string{"sudo", "-n", "sha256sum", "--", path}, nil)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("sudo sha256sum %s exit %d: %s", path, res.ExitCode,
			strings.TrimSpace(string(res.Stderr)))
	}
	fields := strings.Fields(string(res.Stdout))
	if len(fields) == 0 {
		return "", fmt.Errorf("sudo sha256sum %s: empty output", path)
	}
	return fields[0], nil
}

func (e *standEnv) localDir(prefix string) (string, error) {
	return os.MkdirTemp(e.dir, prefix)
}

// runSensitiveGroup, runIntegrityGroup и runOutcomesGroup определены в отдельных файлах.

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("repository root (go.mod) not found")
}

// writeForbidEnvPolicy строит внешнюю политику из встроенной с mode: forbid для *.env.
func writeForbidEnvPolicy(dir string) (string, error) {
	root, err := repoRoot()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(root, "internal", "gate", "default_policy.jsonc"))
	if err != nil {
		return "", err
	}
	jsonData := jsonc.ToJSON(raw)
	var doc map[string]any
	if err := json.Unmarshal(jsonData, &doc); err != nil {
		return "", fmt.Errorf("parse default policy: %w", err)
	}
	sensitive, ok := doc["sensitive_reads"].(map[string]any)
	if !ok {
		return "", errors.New("default policy has no sensitive_reads object")
	}
	rules, ok := sensitive["rules"].([]any)
	if !ok {
		return "", errors.New("default policy has no sensitive_reads.rules")
	}
	found := false
	for _, item := range rules {
		rule, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if rule["rule"] == "sensitive-read-env" {
			rule["rule"] = "sensitive-read-env-forbid"
			rule["mode"] = "forbid"
			found = true
		}
	}
	if !found {
		return "", errors.New("default policy has no sensitive-read-env rule")
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "policy-forbid-env.jsonc")
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func mustJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func commandAction(argv []string, stdin string) map[string]any {
	command := map[string]any{"argv": argv}
	if stdin != "" {
		command["stdin"] = stdin
	}
	return map[string]any{"kind": "command", "command": command}
}

func fileAction(path, content string) map[string]any {
	return map[string]any{
		"kind": "file_write",
		"file": map[string]any{"path": path, "content": content},
	}
}

func actionsPayload(actions ...map[string]any) []byte {
	return mustJSON(map[string]any{"actions": actions})
}

func errContains(err error, parts ...string) error {
	if err == nil {
		return fmt.Errorf("expected error containing %q, got nil", strings.Join(parts, " | "))
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			return fmt.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}
	return nil
}

func draftFingerprint(draft domain.Draft) string {
	data, err := json.Marshal(draft)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func preconditionsByKind(pre []domain.Precondition, kind string) []domain.Precondition {
	var out []domain.Precondition
	for _, item := range pre {
		if item.Kind == kind {
			out = append(out, item)
		}
	}
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
