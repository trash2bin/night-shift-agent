//go:build linux

// runscript_sandbox_linux_test.go: реальный прогон run_script через Landlock-песочницу.
package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/sandbox"
)

func TestRunScriptUsesSandboxAndKeepsJournalClean(t *testing.T) {
	abi, err := sandbox.LandlockABI()
	if err != nil || abi < 4 {
		t.Skipf("Landlock unavailable: abi=%d err=%v", abi, err)
	}
	root := t.TempDir()
	launcher, err := sandbox.NewLauncher(sandbox.LauncherOptions{
		Binary:        os.Args[0],
		Interpreter:   "python3",
		WorkspaceRoot: root,
		Policy: sandbox.Policy{
			ReadDirs:         []string{"/usr/lib", "/usr/local/lib", "/lib", "/lib64", "/usr/lib64"},
			ReadFiles:        []string{"/dev/urandom", "/dev/zero"},
			ReadWriteFiles:   []string{"/dev/null"},
			LoaderGlobs:      []string{"/lib*/ld-*.so*", "/usr/lib*/ld-*.so*", "/lib/*-linux-gnu/ld-*.so*", "/usr/lib/*-linux-gnu/ld-*.so*"},
			RLimitASBytes:    512 * 1024 * 1024,
			RLimitFSIZEBytes: 16 * 1024 * 1024,
			RLimitNOFILE:     64,
			RLimitNPROC:      64,
		},
		Env: map[string]string{
			"PATH":                    "/usr/local/bin:/usr/bin:/bin",
			"LANG":                    "C.UTF-8",
			"LC_ALL":                  "C.UTF-8",
			"PYTHONDONTWRITEBYTECODE": "1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	limits := defaultLimits()
	limits.CommandTimeout = 10 * time.Second
	h := newHarnessWith(t, harnessOptions{limits: &limits, sandboxRunner: launcher})
	script := `import os
print("cwd=" + os.getcwd())
open("marker.txt", "w").write("ok")
`
	args, err := json.Marshal(map[string]any{"script": script})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := h.call(t, "run_script", string(args))
	if err != nil {
		t.Fatal(err)
	}
	var out RunScriptOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.Truncated || !strings.Contains(out.Stdout, "cwd=") {
		t.Fatalf("run_script output = %+v", out)
	}
	cwd := ""
	for line := range strings.SplitSeq(out.Stdout, "\n") {
		if path, ok := strings.CutPrefix(line, "cwd="); ok {
			cwd = strings.TrimSpace(path)
		}
	}
	if cwd == "" || filepath.Dir(cwd) != root {
		t.Fatalf("workspace path = %q root=%q", cwd, root)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("workspace not removed: %s err=%v", cwd, err)
	}
	if h.countEvents(t, "command") != 0 {
		t.Fatalf("run_script wrote journal events: %+v", h.journalEvents(t))
	}
	if !strings.Contains(h.logBuf.String(), "run_script completed") {
		t.Fatalf("run_script not logged: %s", h.logBuf.String())
	}
}
