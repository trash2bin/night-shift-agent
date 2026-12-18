// sandbox_test.go: перенос политики песочницы из конфига в лончер.
package orchestrator

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

func TestSandboxLauncherOptionsCopyConfigWithoutAliasing(t *testing.T) {
	root := t.TempDir()
	interpreter := filepath.Join(root, "python3")
	if err := os.WriteFile(interpreter, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Sandbox.Python = interpreter
	cfg.Sandbox.WorkspaceRoot = root
	cfg.Sandbox.ReadDirs = []string{root}
	cfg.Sandbox.ReadFiles = []string{"/dev/null"}
	cfg.Sandbox.ReadWriteFiles = []string{"/dev/null"}
	cfg.Sandbox.LoaderGlobs = []string{filepath.Join(root, "ld-*")}
	cfg.Sandbox.Env = map[string]string{"LANG": "C.UTF-8"}
	opts := SandboxLauncherOptions(cfg, nil)
	if opts.Interpreter != interpreter || opts.WorkspaceRoot != root ||
		opts.Policy.RLimitASBytes != cfg.Sandbox.RLimitASBytes ||
		opts.Policy.RLimitNOFILE != cfg.Sandbox.RLimitNOFILE ||
		opts.Env["LANG"] != "C.UTF-8" {
		t.Fatalf("options = %+v", opts)
	}
	cfg.Sandbox.ReadDirs[0] = "/changed"
	cfg.Sandbox.Env["LANG"] = "changed"
	if opts.Policy.ReadDirs[0] != root || opts.Env["LANG"] != "C.UTF-8" {
		t.Fatalf("options alias config: %+v env=%+v", opts.Policy, opts.Env)
	}
	launcher, err := NewSandboxLauncher(cfg, nil)
	if err != nil || launcher == nil {
		t.Fatalf("NewSandboxLauncher = %v, %v", launcher, err)
	}
}
