// cause_test.go: причина отказа, вложенные конструкции и границы длины Cause.
package gate

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResultCause(t *testing.T) {
	cases := []struct {
		name     string
		command  string
		class    Class
		rule     string
		cause    string
		contains string
	}{
		{name: "read has no cause", command: "cat /etc/hosts", class: Read, rule: "read-cat"},
		{name: "unknown command", command: "unknown-tool --flag", class: Mutate, rule: "unknown-command", cause: "unknown-tool --flag"},
		{name: "nested unknown", command: "echo ok; unknown-tool --flag", class: Mutate, rule: "unknown-command", cause: "unknown-tool --flag"},
		{name: "forbidden atom", command: "ls -la /etc && rm -rf /", class: Forbidden, rule: "forbidden-rm", cause: "rm -rf /"},
		{name: "protected redirect", command: "cat /etc/nginx/nginx.conf > /etc/sudoers", class: Forbidden, rule: "forbidden-write-sudoers", cause: "redirect > /etc/sudoers"},
		{name: "write redirect", command: "cat /etc/hosts > /tmp/out", class: Mutate, rule: "redirect-write", cause: "redirect > /tmp/out"},
		{name: "syntax", command: "cat 'unterminated", class: Forbidden, rule: "syntax", cause: "syntax"},
		{name: "empty", command: "   ", class: Mutate, rule: "empty", cause: "empty"},
		{name: "subshell read", command: "(ss -ltnp || netstat -ltnp) | head -20", class: Read},
		{name: "if test read", command: "if test -f /etc/nginx/nginx.conf; then cat /etc/nginx/nginx.conf; fi", class: Read},
		{name: "nested awk", command: "echo ok; if true; then awk '{print}' /etc/hosts; fi", class: Forbidden, rule: "unprovable-interpreter", contains: "awk"},
		{name: "nested forbidden", command: "(cat /etc/hosts && rm -rf /)", class: Forbidden, rule: "forbidden-rm", cause: "rm -rf /"},
		{name: "assignment cause", command: `for f in a b; do echo "$f"; done; x=1`, class: Mutate, rule: "assignment", cause: "x=1"},
		{name: "background cause", command: "cat /etc/hosts &", class: Mutate, rule: "background", cause: "background"},
		{name: "function cause", command: "f() { cat /etc/hosts; }", class: Mutate, rule: "shell-construct", cause: "function f"},
		{name: "arithmetic cause", command: "((x=1))", class: Mutate, rule: "shell-construct", cause: "arithmetic"},
		{name: "select cause", command: `select x in a; do cat "$x"; done`, class: Forbidden, rule: "forbidden-stdin", cause: "select"},
		{name: "journal follow cause", command: "journalctl -f --no-pager", class: Forbidden, rule: "forbidden-journal-follow", cause: "journalctl -f --no-pager"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.command)
			if got.Class != tc.class {
				t.Fatalf("Classify(%q) class = %s, want %s (%+v)", tc.command, got.Class, tc.class, got)
			}
			if tc.rule != "" && got.Rule != tc.rule {
				t.Fatalf("Classify(%q) rule = %q, want %q (%+v)", tc.command, got.Rule, tc.rule, got)
			}
			if tc.class == Read {
				if got.Cause != "" {
					t.Fatalf("Classify(%q) read cause = %q, want empty", tc.command, got.Cause)
				}
				return
			}
			if got.Cause == "" {
				t.Fatalf("Classify(%q) cause is empty: %+v", tc.command, got)
			}
			if tc.cause != "" && got.Cause != tc.cause {
				t.Fatalf("Classify(%q) cause = %q, want %q", tc.command, got.Cause, tc.cause)
			}
			if tc.contains != "" && !strings.Contains(got.Cause, tc.contains) {
				t.Fatalf("Classify(%q) cause = %q, want containing %q", tc.command, got.Cause, tc.contains)
			}
		})
	}
}

func TestCauseWrappersAndDeterminism(t *testing.T) {
	if got := Classify("sudo rm -rf /"); got.Rule != "forbidden-rm" || got.Cause != "rm -rf /" {
		t.Fatalf("sudo rm cause = %+v", got)
	}
	if got := Classify("sudo unknown-tool --flag"); got.Rule != "unknown-command" || got.Cause != "unknown-tool --flag" {
		t.Fatalf("sudo unknown cause = %+v", got)
	}
	first := Classify("foo; bar")
	if first.Rule != "unknown-command" || first.Cause != "foo" {
		t.Fatalf("equal rank kept %+v, want first unknown atom", first)
	}
	if again := Classify("foo; bar"); again != first {
		t.Fatalf("non-deterministic result: %+v vs %+v", first, again)
	}
}

func TestCauseBoundedOneLine(t *testing.T) {
	long := "unknown-tool " + strings.Repeat("x", 300)
	got := Classify(long)
	if got.Class != Mutate || got.Rule != "unknown-command" {
		t.Fatalf("long command = %+v", got)
	}
	checkCauseShape(t, long, got)
	if again := Classify(long); again != got {
		t.Fatalf("non-deterministic long cause: %+v vs %+v", got, again)
	}

	unicodeLong := "unknown-tool " + strings.Repeat("я", 200)
	got = Classify(unicodeLong)
	checkCauseShape(t, unicodeLong, got)
	if !utf8.ValidString(got.Cause) {
		t.Fatalf("cause is not valid UTF-8: %q", got.Cause)
	}

	multiline := "unknown-tool $'line1\nline2'"
	got = Classify(multiline)
	checkCauseShape(t, multiline, got)
}

func checkCauseShape(t *testing.T, command string, got Result) {
	t.Helper()
	if got.Cause == "" {
		t.Fatalf("Classify(%q): empty cause", command)
	}
	if n := utf8.RuneCountInString(got.Cause); n > causeMaxRunes {
		t.Fatalf("Classify(%q): cause has %d runes: %q", command, n, got.Cause)
	}
	if strings.ContainsAny(got.Cause, "\r\n\t") {
		t.Fatalf("Classify(%q): cause is not one line: %q", command, got.Cause)
	}
	if !utf8.ValidString(got.Cause) {
		t.Fatalf("Classify(%q): invalid UTF-8 cause: %q", command, got.Cause)
	}
}
