//go:build linux

// launcher_linux_test.go: интеграционные проверки Landlock-песочницы, пределов и моста.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--sandbox-child" {
		os.Exit(ChildMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func requireLandlock(t *testing.T) int {
	t.Helper()
	abi, err := llsyscall.LandlockGetABIVersion()
	if err != nil {
		t.Skipf("Landlock unavailable: %v", err)
	}
	if abi < 4 {
		t.Skipf("Landlock ABI %d below 4", abi)
	}
	return abi
}

func newLinuxLauncher(t *testing.T) (*Launcher, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	var logs bytes.Buffer
	launcher, err := NewLauncher(LauncherOptions{
		Binary:        os.Args[0],
		Interpreter:   "python3",
		WorkspaceRoot: root,
		Logger:        slog.New(slog.NewTextHandler(&logs, nil)),
		Policy:        testPolicy(),
		Env:           testEnv(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return launcher, &logs
}

func TestSandboxIsolationEnvLimitsAndCleanup(t *testing.T) {
	abi := requireLandlock(t)
	launcher, logs := newLinuxLauncher(t)
	secretPath := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(secretPath, []byte("secret-key-material"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "deepseek-secret")
	t.Setenv("TARGET_SSH_KEY", secretPath)
	script := fmt.Sprintf(`import json, os, resource, socket, subprocess
cwd = os.getcwd()
env = dict(os.environ)
def denied(fn):
    try:
        fn()
        return "allowed"
    except PermissionError:
        return "denied"
    except Exception as exc:
        return type(exc).__name__
def read_one(path):
    with open(path, "r") as f:
        return f.read(1)
checks = {}
checks["passwd"] = denied(lambda: read_one("/etc/passwd"))
checks["key"] = denied(lambda: read_one(%s))
checks["proc"] = denied(lambda: read_one("/proc/self/environ"))
checks["exec"] = denied(lambda: subprocess.run(["/bin/sh", "-c", "true"], check=False))
def tcp():
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.settimeout(0.2)
    try:
        sock.connect(("127.0.0.1", 1))
    finally:
        sock.close()
checks["tcp"] = denied(tcp)
with open("written.txt", "w") as f:
    f.write("ok")
checks["write"] = open("written.txt").read()
limits = {}
for name in ("RLIMIT_CPU", "RLIMIT_AS", "RLIMIT_FSIZE", "RLIMIT_NOFILE", "RLIMIT_CORE", "RLIMIT_NPROC"):
    limits[name] = list(resource.getrlimit(getattr(resource, name)))
print(json.dumps({"cwd": cwd, "home": env.get("HOME"), "env": sorted(env.keys()), "checks": checks, "limits": limits}))
`, strconv.Quote(secretPath))
	res, err := launcher.Run(context.Background(), Request{
		Script: script, Timeout: 10 * time.Second, OutputCap: 64 * 1024,
	})
	if err != nil {
		t.Fatalf("Run failed: %v; stderr=%s; logs=%s", err, res.Stderr, logs.String())
	}
	if res.ExitCode != 0 || res.TimedOut || res.Truncated {
		t.Fatalf("result = %+v stderr=%s", res, res.Stderr)
	}
	var parsed struct {
		Cwd    string             `json:"cwd"`
		Home   string             `json:"home"`
		Env    []string           `json:"env"`
		Checks map[string]string  `json:"checks"`
		Limits map[string][]int64 `json:"limits"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(res.Stdout), &parsed); err != nil {
		t.Fatalf("stdout is not clean json: %s err=%v", res.Stdout, err)
	}
	for name, want := range map[string]string{
		"passwd": "denied", "key": "denied", "proc": "denied", "exec": "denied", "tcp": "denied", "write": "ok",
	} {
		if parsed.Checks[name] != want {
			t.Fatalf("check %s = %q, want %q (stderr=%s)", name, parsed.Checks[name], want, res.Stderr)
		}
	}
	if parsed.Home != parsed.Cwd || !strings.Contains(parsed.Cwd, "agent-script-") {
		t.Fatalf("HOME=%q cwd=%q", parsed.Home, parsed.Cwd)
	}
	for _, key := range parsed.Env {
		if key == "DEEPSEEK_API_KEY" || key == "TARGET_SSH_KEY" ||
			strings.HasSuffix(key, "_KEY") || strings.HasSuffix(key, "_TOKEN") ||
			strings.HasSuffix(key, "_SECRET") || strings.HasSuffix(key, "_PASSWORD") {
			t.Fatalf("secret env leaked: %s (all=%v)", key, parsed.Env)
		}
	}
	for _, name := range []string{"RLIMIT_CPU", "RLIMIT_AS", "RLIMIT_FSIZE", "RLIMIT_NOFILE", "RLIMIT_CORE", "RLIMIT_NPROC"} {
		rlimit, ok := parsed.Limits[name]
		if !ok || len(rlimit) != 2 {
			t.Fatalf("missing limit %s: %+v", name, rlimit)
		}
		if name == "RLIMIT_CORE" {
			if rlimit[0] != 0 || rlimit[1] != 0 {
				t.Fatalf("RLIMIT_CORE = %v, want [0,0]", rlimit)
			}
			continue
		}
		if rlimit[0] == -1 || rlimit[1] == -1 {
			t.Fatalf("limit %s is unlimited: %v", name, rlimit)
		}
	}
	if parsed.Limits["RLIMIT_AS"][0] != int64(testPolicy().RLimitASBytes) || parsed.Limits["RLIMIT_NOFILE"][0] != int64(testPolicy().RLimitNOFILE) {
		t.Fatalf("limits = %+v", parsed.Limits)
	}
	if _, err := os.Stat(parsed.Cwd); !os.IsNotExist(err) {
		t.Fatalf("workspace still exists after run: %s err=%v", parsed.Cwd, err)
	}
	entries, err := os.ReadDir(launcher.workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("workspace root not clean: %+v", entries)
	}
	logText := logs.String()
	if !strings.Contains(logText, "abi="+strconv.Itoa(abi)) {
		t.Fatalf("ABI not logged: %s", logText)
	}
	if abi < 10 && !strings.Contains(logText, "UDP is not restricted") {
		t.Fatalf("UDP caveat not logged below ABI 10: %s", logText)
	}
}

func TestSandboxTimeoutKillsGroupAndKeepsPartialOutput(t *testing.T) {
	requireLandlock(t)
	launcher, _ := newLinuxLauncher(t)
	script := `import sys, time
print("started", flush=True)
while True:
    time.sleep(0.05)
`
	start := time.Now()
	res, err := launcher.Run(context.Background(), Request{
		Script: script, Timeout: 300 * time.Millisecond, OutputCap: 64 * 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || !strings.Contains(string(res.Stdout), "started") {
		t.Fatalf("timeout result = %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
}

func TestSandboxOutputCapKillsProcess(t *testing.T) {
	requireLandlock(t)
	launcher, _ := newLinuxLauncher(t)
	script := `import sys
while True:
    sys.stdout.write("x" * 4096)
    sys.stdout.flush()
`
	start := time.Now()
	res, err := launcher.Run(context.Background(), Request{
		Script: script, Timeout: 10 * time.Second, OutputCap: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.TimedOut || len(res.Stdout) > 1024 || len(res.Stdout) == 0 {
		t.Fatalf("output cap result len=%d truncated=%v timedOut=%v", len(res.Stdout), res.Truncated, res.TimedOut)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("output cap kill took %v", elapsed)
	}
}

func TestSandboxBridgeTargetReadAndRawJSONL(t *testing.T) {
	requireLandlock(t)
	launcher, _ := newLinuxLauncher(t)
	var mu sync.Mutex
	var commands []string
	handler := func(_ context.Context, command string) (ReadResult, error) {
		mu.Lock()
		commands = append(commands, command)
		mu.Unlock()
		switch command {
		case "read ok":
			return ReadResult{ExitCode: 0, Stdout: []byte("hello\n"), Stderr: []byte("warn"), Truncated: true}, nil
		case "raw":
			return ReadResult{ExitCode: 5, Stdout: []byte("rawout")}, nil
		case "deny":
			return ReadResult{}, errors.New("gate denied")
		default:
			return ReadResult{}, errors.New("unexpected command")
		}
	}
	script := `import json, os
result = target_read("read ok")
print("wrapper", result.exit_code, result.stdout.strip(), result.stderr, result.truncated, result.timed_out)
try:
    target_read("deny")
except RuntimeError as exc:
    print("error", str(exc))
os.write(3, (json.dumps({"id": 99, "op": "target_read", "command": "raw"}) + "\n").encode())
print("rawline", _bridge_in.readline().strip())
`
	res, err := launcher.Run(context.Background(), Request{
		Script: script, Timeout: 10 * time.Second, OutputCap: 64 * 1024, TargetRead: handler,
	})
	if err != nil {
		t.Fatalf("Run failed: %v stderr=%s", err, res.Stderr)
	}
	if res.ExitCode != 0 {
		t.Fatalf("script failed: %q stderr=%s", res.Stdout, res.Stderr)
	}
	stdout := string(res.Stdout)
	if !strings.Contains(stdout, "wrapper 0 hello warn True False") ||
		!strings.Contains(stdout, "error gate denied") {
		t.Fatalf("stdout = %q", stdout)
	}
	var raw structuredRaw
	for _, line := range strings.Split(stdout, "\n") {
		if payload, ok := strings.CutPrefix(line, "rawline "); ok {
			if err := json.Unmarshal([]byte(payload), &raw); err != nil {
				t.Fatalf("raw response %q: %v", payload, err)
			}
		}
	}
	if raw.ID != 99 || raw.ExitCode != 5 || raw.Stdout != "rawout" {
		t.Fatalf("raw response = %+v (stdout=%q)", raw, stdout)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(commands) != 3 || commands[0] != "read ok" || commands[1] != "deny" || commands[2] != "raw" {
		t.Fatalf("bridge commands = %v", commands)
	}
}

type structuredRaw struct {
	ID       int    `json:"id"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
}

func TestSandboxBridgeLimitsRateAndLineSize(t *testing.T) {
	requireLandlock(t)
	launcher, _ := newLinuxLauncher(t)
	var mu sync.Mutex
	calls := 0
	handler := func(context.Context, string) (ReadResult, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return ReadResult{ExitCode: 0, Stdout: []byte("ok")}, nil
	}
	rateScript := `errors = []
for _ in range(25):
    try:
        target_read("cmd")
    except RuntimeError as exc:
        errors.append(str(exc))
print(len(errors), errors[0] if errors else "")
`
	res, err := launcher.Run(context.Background(), Request{
		Script: rateScript, Timeout: 10 * time.Second, OutputCap: 64 * 1024, TargetRead: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(string(res.Stdout), "target_read rate limit exceeded") {
		t.Fatalf("rate result = %q stderr=%s", res.Stdout, res.Stderr)
	}
	mu.Lock()
	if calls != BridgeRateLimit {
		t.Fatalf("handler calls = %d, want %d", calls, BridgeRateLimit)
	}
	mu.Unlock()

	mu.Lock()
	calls = 0
	mu.Unlock()
	largeScript := `import json, os
line = json.dumps({"id": 7, "op": "target_read", "command": "x" * 70000}) + "\n"
os.write(3, line.encode())
print(_bridge_in.readline().strip())
`
	res, err = launcher.Run(context.Background(), Request{
		Script: largeScript, Timeout: 10 * time.Second, OutputCap: 64 * 1024, TargetRead: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 {
		t.Fatalf("oversized request reached handler: %d", calls)
	}
	if !strings.Contains(string(res.Stdout), "bridge request line exceeds maximum size") {
		t.Fatalf("oversized response = %q stderr=%s", res.Stdout, res.Stderr)
	}
}

func TestApplyLandlockFailsClosedOnBadPolicy(t *testing.T) {
	requireLandlock(t)
	root := t.TempDir()
	if err := applyLandlock(root, filepath.Join(root, "missing-python"), testPolicy()); err == nil {
		t.Fatal("missing interpreter accepted by Landlock policy")
	}
	if code := ChildMain([]string{"too", "few", "args"}); code != childExitCode {
		t.Fatalf("ChildMain code = %d", code)
	}
}

func TestSandboxLauncherFailureReturnsError(t *testing.T) {
	requireLandlock(t)
	root := t.TempDir()
	fake := filepath.Join(root, "fake-child")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'sandbox: landlock unavailable: simulated' >&2\nexit 125\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher, err := NewLauncher(LauncherOptions{
		Binary:        fake,
		Interpreter:   "python3",
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           testEnv(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = launcher.Run(context.Background(), Request{Script: "print(1)", Timeout: time.Second, OutputCap: 1024})
	if err == nil || !strings.Contains(err.Error(), "landlock unavailable: simulated") {
		t.Fatalf("launcher failure error = %v", err)
	}
}
