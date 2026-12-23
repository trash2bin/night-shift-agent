// launcher_test.go: кросс-платформенные проверки параметров лончера и окружения скрипта.
package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPolicy() Policy {
	return Policy{
		ReadDirs:         []string{"/usr/lib", "/usr/local/lib", "/lib", "/lib64", "/usr/lib64"},
		ReadFiles:        []string{"/dev/urandom", "/dev/zero"},
		ReadWriteFiles:   []string{"/dev/null"},
		LoaderGlobs:      []string{"/lib*/ld-*.so*", "/usr/lib*/ld-*.so*", "/lib/*-linux-gnu/ld-*.so*", "/usr/lib/*-linux-gnu/ld-*.so*"},
		RLimitASBytes:    512 * 1024 * 1024,
		RLimitFSIZEBytes: 16 * 1024 * 1024,
		RLimitNOFILE:     64,
		// RLIMIT_NPROC считается на весь real UID, а под ним живут потоки раннера и
		// параллельных тест-бинарников: маленький предел роняет fork в песочнице.
		RLimitNPROC: 4096,
	}
}

func testEnv() map[string]string {
	return map[string]string{
		"PATH":                    "/usr/local/bin:/usr/bin:/bin",
		"LANG":                    "C.UTF-8",
		"LC_ALL":                  "C.UTF-8",
		"PYTHONDONTWRITEBYTECODE": "1",
	}
}

func TestChildEnvScrubsSecretsAndJailsHome(t *testing.T) {
	workspace := "/tmp/agent-script-test"
	env := childEnv(workspace, testEnv())
	values := map[string]string{}
	for _, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if !ok {
			t.Fatalf("malformed env item %q", item)
		}
		values[key] = value
		upper := strings.ToUpper(key)
		for _, suffix := range []string{"_KEY", "_TOKEN", "_SECRET", "_PASSWORD"} {
			if strings.HasSuffix(upper, suffix) {
				t.Fatalf("secret-like variable %q leaked into child env", key)
			}
		}
	}
	if values["HOME"] != workspace || values["TMPDIR"] != workspace {
		t.Fatalf("home/tmp environment = %+v", values)
	}
	if _, ok := values["DEEPSEEK_API_KEY"]; ok {
		t.Fatal("DEEPSEEK_API_KEY present")
	}
	if _, ok := values["TARGET_SSH_KEY"]; ok {
		t.Fatal("TARGET_SSH_KEY present")
	}
}

func TestNewLauncherValidatesPaths(t *testing.T) {
	root := t.TempDir()
	interpreter := filepath.Join(root, "python3")
	if err := os.WriteFile(interpreter, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   interpreter,
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           testEnv(),
	})
	if err != nil || launcher == nil {
		t.Fatalf("NewLauncher valid = %v, %v", launcher, err)
	}
	if _, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   filepath.Join(root, "missing-python"),
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           testEnv(),
	}); err == nil {
		t.Fatal("missing interpreter accepted")
	}
	notExec := filepath.Join(root, "not-exec")
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   notExec,
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           testEnv(),
	}); err == nil {
		t.Fatal("non-executable interpreter accepted")
	}
	if _, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   interpreter,
		WorkspaceRoot: filepath.Join(root, "missing-dir"),
		Policy:        testPolicy(),
		Env:           testEnv(),
	}); err == nil {
		t.Fatal("missing workspace root accepted")
	}
	if _, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   interpreter,
		WorkspaceRoot: root,
		Policy:        Policy{},
		Env:           testEnv(),
	}); err == nil {
		t.Fatal("empty sandbox policy accepted")
	}
	badEnv := testEnv()
	badEnv["DEEPSEEK_API_KEY"] = "secret"
	if _, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   interpreter,
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           badEnv,
	}); err == nil {
		t.Fatal("secret-like sandbox env accepted")
	}
}
