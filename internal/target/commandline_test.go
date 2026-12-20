// commandline_test.go: тесты квотирования argv для login-shell транспорта.
package target

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func runBashLine(t *testing.T, line string) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	cmd := exec.Command(bash, "-c", line)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("bash -c %q: %v (stderr=%s)", line, err, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("bash -c %q wrote stderr: %s", line, stderr.String())
	}
	return stdout.String()
}

func TestCommandLineRoundTripMetacharacters(t *testing.T) {
	args := []string{
		"arg with space", ";", "$HOME", "`id`", "a'b", `a"b`, "", "*", "?",
		"line1\nline2", "$(echo hi)", "#comment", "~user", "{a,b}", "!bang",
	}
	line := "printf '%s\\0' " + CommandLine(args)
	out := runBashLine(t, line)
	got := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(got) != len(args) {
		t.Fatalf("round-trip args = %q, want %q", got, args)
	}
	for i := range args {
		if got[i] != args[i] {
			t.Fatalf("arg %d = %q, want %q", i, got[i], args[i])
		}
	}
}

func TestCommandLineAbsolutePathAndShellMarkers(t *testing.T) {
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skip("true binary is not available")
	}
	if !strings.HasPrefix(truePath, "/") {
		t.Fatalf("true path = %q, want absolute", truePath)
	}
	// Аргумент с подстановкой обязан прийти данными; абсолютный ELF исполняется первым словом.
	line := CommandLine([]string{truePath, "space arg", ";", "$(echo MARKER >&2)"}) + "; printf ok"
	out := runBashLine(t, line)
	if out != "ok" {
		t.Fatalf("output = %q, want ok", out)
	}
	if strings.Contains(out, "MARKER") {
		t.Fatal("shell expanded command substitution from quoted argument")
	}
	// Проверка, что argv с let/printf -v не становится безопасным от одного квотирования:
	// планировщик отклоняет такие argv, поэтому маркер в тесте не должен исполняться.
	for _, argv := range [][]string{
		{"let", "x[$(echo MARKER >&2)]=1"},
		{"declare", "-a", "a[$(echo MARKER >&2)]=1"},
		{"printf", "-v", "a[$(echo MARKER >&2)]", "x"},
	} {
		if !strings.Contains(CommandLine(argv), "'") {
			t.Fatalf("CommandLine(%v) must quote substitution argument: %q", argv, CommandLine(argv))
		}
	}
}
