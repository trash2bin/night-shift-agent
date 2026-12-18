// words_test.go: тесты декодирования статических слов AST.
package gate

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func parseArgs(t *testing.T, script string) []arg {
	t.Helper()
	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		t.Fatalf("parse %q: %v", script, err)
	}
	call, ok := file.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		t.Fatalf("parse %q: expected call expression", script)
	}
	return argsFromWords(call.Args[1:])
}

func TestWordValueStatic(t *testing.T) {
	cases := []struct {
		script string
		want   string
	}{
		{`echo a\ b`, "a b"},
		{"echo a\\\nb", "ab"},
		{`echo "a\$b"`, "a$b"},
		{`echo "a\n"`, `a\n`},
		{`echo $'a\x41\u0042\101'`, "aABA"},
		{`echo a''b`, "ab"},
	}
	for _, tc := range cases {
		args := parseArgs(t, tc.script)
		if len(args) != 1 || !args[0].static || args[0].value != tc.want {
			t.Errorf("%q: got %+v; want static %q", tc.script, args, tc.want)
		}
	}
}

func TestWordValueDynamic(t *testing.T) {
	cases := []struct {
		script       string
		substitution bool
	}{
		{`echo $'a\q'`, false},
		{`echo $"hi"`, false},
		{`echo "$(cat file)"`, true},
		{`echo $HOME`, false},
	}
	for _, tc := range cases {
		args := parseArgs(t, tc.script)
		if len(args) != 1 || args[0].static {
			t.Errorf("%q: got %+v; want dynamic", tc.script, args)
			continue
		}
		if args[0].substitution != tc.substitution {
			t.Errorf("%q: substitution = %v; want %v", tc.script, args[0].substitution, tc.substitution)
		}
	}
}
