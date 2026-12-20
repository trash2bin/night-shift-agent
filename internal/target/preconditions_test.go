// preconditions_test.go: тесты новых предусловий (binary_*, writable) и их команд чтения.
package target

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func evalOne(t *testing.T, pre domain.Precondition, entries ...ScriptedEntry) (domain.Precondition, error) {
	t.Helper()
	s := NewScripted(entries)
	got, err := EvaluatePreconditions(context.Background(), s, []domain.Precondition{pre})
	if err != nil {
		return domain.Precondition{}, err
	}
	return got[0], nil
}

func TestBinaryPreconditions(t *testing.T) {
	const path = "/usr/bin/tool"
	const canonical = "/opt/real/tool"
	sum := sha256.Sum256([]byte("ELF"))
	hexSum := hex.EncodeToString(sum[:])

	cases := []struct {
		name string
		pre  domain.Precondition
		res  Result
		err  error
		ok   bool
	}{
		{
			name: "binary_path ok",
			pre:  domain.Precondition{Kind: "binary_path", Target: path, Expected: canonical},
			res:  Result{ExitCode: 0, Stdout: []byte(canonical + "\n")},
			ok:   true,
		},
		{
			name: "binary_path mismatch",
			pre:  domain.Precondition{Kind: "binary_path", Target: path, Expected: canonical},
			res:  Result{ExitCode: 0, Stdout: []byte("/other/tool\n")},
			ok:   false,
		},
		{
			name: "binary_path missing",
			pre:  domain.Precondition{Kind: "binary_path", Target: path, Expected: "missing"},
			res:  Result{ExitCode: 1},
			ok:   true,
		},
		{
			name: "binary_sha256 ok",
			pre:  domain.Precondition{Kind: "binary_sha256", Target: path, Expected: hexSum},
			res:  Result{ExitCode: 0, Stdout: []byte(hexSum + "  " + path + "\n")},
			ok:   true,
		},
		{
			name: "binary_sha256 mismatch",
			pre:  domain.Precondition{Kind: "binary_sha256", Target: path, Expected: hexSum},
			res:  Result{ExitCode: 0, Stdout: []byte(strings.Repeat("0", 64) + "  " + path + "\n")},
			ok:   false,
		},
		{
			name: "binary_sha256 missing",
			pre:  domain.Precondition{Kind: "binary_sha256", Target: path, Expected: "missing"},
			res:  Result{ExitCode: 1},
			ok:   true,
		},
		{
			name: "binary_inode ok",
			pre:  domain.Precondition{Kind: "binary_inode", Target: path, Expected: "1:42"},
			res:  Result{ExitCode: 0, Stdout: []byte("1:42\n")},
			ok:   true,
		},
		{
			name: "binary_inode changed",
			pre:  domain.Precondition{Kind: "binary_inode", Target: path, Expected: "1:42"},
			res:  Result{ExitCode: 0, Stdout: []byte("1:43\n")},
			ok:   false,
		},
		{
			name: "binary_mode ok",
			pre:  domain.Precondition{Kind: "binary_mode", Target: path, Expected: "755"},
			res:  Result{ExitCode: 0, Stdout: []byte("755\n")},
			ok:   true,
		},
		{
			name: "binary_mode changed",
			pre:  domain.Precondition{Kind: "binary_mode", Target: path, Expected: "755"},
			res:  Result{ExitCode: 0, Stdout: []byte("644\n")},
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := PreconditionCommand(tc.pre)
			got, err := evalOne(t, tc.pre, ScriptedEntry{Argv: cmd.Argv, Result: tc.res, Err: tc.err})
			if err != nil {
				t.Fatal(err)
			}
			if got.OK != tc.ok {
				t.Fatalf("OK = %v, want %v (%+v)", got.OK, tc.ok, got)
			}
		})
	}

	for _, kind := range []string{"binary_path", "binary_sha256", "binary_inode", "binary_mode"} {
		t.Run(kind+" errors", func(t *testing.T) {
			pre := domain.Precondition{Kind: kind, Target: path, Expected: "x"}
			cmd := PreconditionCommand(pre)
			for _, tc := range []struct {
				name string
				res  Result
				err  error
			}{
				{"timeout", Result{TimedOut: true, ExitCode: TimeoutExitCode}, nil},
				{"transport", Result{}, errors.New("ssh down")},
			} {
				if _, err := evalOne(t, pre, ScriptedEntry{Argv: cmd.Argv, Result: tc.res, Err: tc.err}); err == nil {
					t.Fatalf("%s %s must be an error", kind, tc.name)
				}
			}
		})
	}

	malformed := domain.Precondition{Kind: "binary_sha256", Target: path, Expected: "x"}
	if _, err := evalOne(t, malformed, ScriptedEntry{
		Argv: PreconditionCommand(malformed).Argv, Result: Result{ExitCode: 0, Stdout: []byte("not-a-hash\n")},
	}); err == nil {
		t.Fatal("malformed sha256sum output must be an error")
	}
	content := domain.Precondition{Kind: "content_sha256", Target: path, Expected: hexSum}
	contentCmd := PreconditionCommand(content)
	if len(contentCmd.Argv) != 3 || contentCmd.Argv[0] != "sha256sum" || contentCmd.Argv[1] != "--" ||
		contentCmd.Argv[2] != path {
		t.Fatalf("content_sha256 command = %v, want sha256sum -- %s", contentCmd.Argv, path)
	}
	if got, err := evalOne(t, content, ScriptedEntry{
		Argv: contentCmd.Argv, Result: Result{ExitCode: 0, Stdout: []byte(hexSum + "  " + path + "\n")},
	}); err != nil || !got.OK {
		t.Fatalf("content_sha256 evaluation = %+v err=%v", got, err)
	}
}

func TestWritableScriptContract(t *testing.T) {
	for _, want := range []string{
		`if [ -L "$p" ]`,
		`readlink -f -- "$p"`,
		`if [ -e "$p" ]`,
		`dirname -- "$p"`,
		`[ -d "$d" ]`,
		`[ -w "$d" ]`,
		`[ -x "$d" ]`,
		`printf '%s\n' writable`,
		`printf '%s\n' not-writable`,
		"exit 0",
	} {
		if !strings.Contains(writableScript, want) {
			t.Fatalf("writable script missing %q: %s", want, writableScript)
		}
	}
}

func TestParseSHA256Sum(t *testing.T) {
	sum := sha256.Sum256([]byte("payload"))
	hexSum := hex.EncodeToString(sum[:])
	cases := []struct {
		name string
		out  string
		want string
		ok   bool
	}{
		{"lowercase with filename", hexSum + "  /usr/bin/tool\n", hexSum, true},
		{"uppercase normalized", strings.ToUpper(hexSum) + "  /usr/bin/tool\n", hexSum, true},
		{"extra whitespace", "  " + hexSum + "\tfile\n", hexSum, true},
		{"empty", " \n", "", false},
		{"short", hexSum[:63], "", false},
		{"long", hexSum + "0", "", false},
		{"non-hex", strings.Repeat("g", 64), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseSHA256Sum(tc.out)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("parseSHA256Sum(%q) = %q, %v; want %q, %v", tc.out, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestWritablePrecondition(t *testing.T) {
	const path = "/tmp/target"
	pre := domain.Precondition{Kind: "writable", Target: path, Expected: ExpectedWritable}
	cmd := PreconditionCommand(pre)
	if cmd.Argv[0] != "sh" || cmd.Argv[1] != "-c" || cmd.Argv[len(cmd.Argv)-1] != path {
		t.Fatalf("writable command = %v", cmd.Argv)
	}
	script := cmd.Argv[2]
	for _, want := range []string{"readlink -f", "-L", "-e", "-d", "-w", "not-writable"} {
		if !strings.Contains(script, want) {
			t.Fatalf("writable script missing %q: %s", want, script)
		}
	}
	got, err := evalOne(t, pre, ScriptedEntry{Argv: cmd.Argv, Result: Result{Stdout: []byte("writable\n")}})
	if err != nil || !got.OK {
		t.Fatalf("writable ok = %+v, err=%v", got, err)
	}
	got, err = evalOne(t, pre, ScriptedEntry{Argv: cmd.Argv, Result: Result{Stdout: []byte("not-writable\n")}})
	if err != nil || got.OK {
		t.Fatalf("not-writable = %+v, err=%v", got, err)
	}

	userPre := domain.Precondition{Kind: "writable", Target: path, Expected: ExpectedWritable, User: "postgres"}
	userCmd := PreconditionCommand(userPre)
	prefix := strings.Join(userCmd.Argv[:5], " ")
	if prefix != "sudo -n -u postgres sh" || userCmd.Argv[5] != "-c" {
		t.Fatalf("sudo -u writable command = %v", userCmd.Argv)
	}
	got, err = evalOne(t, userPre, ScriptedEntry{Argv: userCmd.Argv, Result: Result{Stdout: []byte("not-writable\n")}})
	if err != nil || got.OK {
		t.Fatalf("sudo -u not-writable = %+v, err=%v", got, err)
	}

	for _, tc := range []struct {
		name string
		res  Result
		err  error
	}{
		{"timeout", Result{TimedOut: true, ExitCode: TimeoutExitCode}, nil},
		{"exit", Result{ExitCode: 1, Stderr: []byte("sudo: no password")}, nil},
		{"transport", Result{}, errors.New("ssh down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := evalOne(t, pre, ScriptedEntry{Argv: cmd.Argv, Result: tc.res, Err: tc.err}); err == nil {
				t.Fatalf("writable %s must be an error, not ok", tc.name)
			}
		})
	}
	if _, err := evalOne(t, pre, ScriptedEntry{Argv: cmd.Argv, Result: Result{Stdout: []byte("maybe\n")}}); err == nil {
		t.Fatal("unexpected writable output must be an error")
	}
	badUser := domain.Precondition{Kind: "writable", Target: path, Expected: ExpectedWritable, User: "-oops"}
	if _, err := EvaluatePreconditions(context.Background(), NewScripted(nil), []domain.Precondition{badUser}); err == nil {
		t.Fatal("invalid user must be rejected")
	}
}
