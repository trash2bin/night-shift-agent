//go:build !linux

// launcher_other_test.go: на не-Linux песочница обязана отказывать, а не деградировать.
package sandbox

import (
	"context"
	"strings"
	"testing"
)

func TestRunFailsClosedOutsideLinux(t *testing.T) {
	root := t.TempDir()
	interpreter := root + "/python3"
	if err := writeExecutable(interpreter); err != nil {
		t.Fatal(err)
	}
	launcher, err := NewLauncher(LauncherOptions{
		Binary:        "/bin/true",
		Interpreter:   interpreter,
		WorkspaceRoot: root,
		Policy:        testPolicy(),
		Env:           testEnv(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := launcher.Run(context.Background(), Request{Script: "print(1)", Timeout: 1e9, OutputCap: 1024}); err == nil ||
		!strings.Contains(err.Error(), "only supported on Linux") {
		t.Fatalf("Run error = %v", err)
	}
	if code := ChildMain(nil); code != 125 {
		t.Fatalf("ChildMain code = %d", code)
	}
}
