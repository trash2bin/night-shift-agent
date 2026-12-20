// identity_test.go: тесты предусловий write_path/write_identity, их команд и разбора.
package target

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestWriteIdentityScriptContract(t *testing.T) {
	for _, want := range []string{
		"readlink -f -- \"$p\"",
		`[ ! -e "$r" ]`,
		"printf '%s\\n' missing",
		"stat -L -c '%F:%d:%i:%h' -- \"$p\"",
		`printf 'present:%s\n'`,
		"exit 2",
	} {
		if !strings.Contains(writeIdentityScript, want) {
			t.Fatalf("write_identity script missing %q: %s", want, writeIdentityScript)
		}
	}
}

func TestWritePreconditionCommands(t *testing.T) {
	path := domain.Precondition{Kind: "write_path", Target: "/tmp/link"}
	if got := PreconditionCommand(path).Argv; strings.Join(got, " ") != "readlink -f -- /tmp/link" {
		t.Fatalf("write_path argv = %v", got)
	}
	sudoPath := domain.Precondition{Kind: "write_path", Target: "/tmp/link", User: "root"}
	if got := PreconditionCommand(sudoPath).Argv; strings.Join(got, " ") != "sudo -n -u root readlink -f -- /tmp/link" {
		t.Fatalf("sudo write_path argv = %v", got)
	}
	identity := domain.Precondition{Kind: "write_identity", Target: "/tmp/link"}
	got := PreconditionCommand(identity).Argv
	if len(got) != 5 || got[0] != "sh" || got[1] != "-c" || got[3] != "_" || got[4] != "/tmp/link" {
		t.Fatalf("write_identity argv = %v", got)
	}
	sudoIdentity := domain.Precondition{Kind: "write_identity", Target: "/tmp/link", User: "postgres"}
	got = PreconditionCommand(sudoIdentity).Argv
	if strings.Join(got[:5], " ") != "sudo -n -u postgres sh" || got[5] != "-c" {
		t.Fatalf("sudo write_identity argv = %v", got)
	}
}

func TestParseWriteIdentity(t *testing.T) {
	cases := []struct {
		value   string
		ok      bool
		missing bool
		multi   bool
		canon   string
	}{
		{"missing", true, true, false, "missing"},
		{"present:regular file:1:42:1", true, false, false, "present:regular file:1:42:1"},
		{"present:regular empty file:1:42:1", true, false, false, "present:regular file:1:42:1"},
		{"present:regular file:1:42:2", true, false, true, "present:regular file:1:42:2"},
		{"present:directory:1:42:3", true, false, false, "present:directory:1:42:3"},
		{"present:regular:1:42:x", false, false, false, ""},
		{"present::1:42:1", false, false, false, ""},
		{"present:regular file:1:42", false, false, false, ""},
		{"other", false, false, false, ""},
	}
	for _, tc := range cases {
		got, ok := ParseWriteIdentity(tc.value)
		if ok != tc.ok {
			t.Errorf("ParseWriteIdentity(%q) ok = %v, want %v", tc.value, ok, tc.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.Missing != tc.missing || got.MultiLink() != tc.multi || got.String() != tc.canon {
			t.Errorf("ParseWriteIdentity(%q) = %+v, multi=%v, canon=%q", tc.value, got, got.MultiLink(), got.String())
		}
	}
}

func TestWritePreconditionEvaluation(t *testing.T) {
	path := domain.Precondition{Kind: "write_path", Target: "/tmp/link", Expected: "/opt/real"}
	identity := domain.Precondition{Kind: "write_identity", Target: "/tmp/link", Expected: "missing"}

	cases := []struct {
		name string
		pre  domain.Precondition
		res  Result
		err  error
		ok   bool
	}{
		{"write_path same", path, Result{Stdout: []byte("/opt/real\n")}, nil, true},
		{"write_path changed", path, Result{Stdout: []byte("/opt/other\n")}, nil, false},
		{"write_identity missing", identity, Result{Stdout: []byte("missing\n")}, nil, true},
		{"write_identity present", identity, Result{Stdout: []byte("present:regular file:1:2:1\n")}, nil, false},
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

	if got, err := ReadPreconditionValue(context.Background(), NewScripted([]ScriptedEntry{{
		Argv: PreconditionCommand(identity).Argv, Result: Result{Stdout: []byte("present:regular empty file:2:7:1\n")},
	}}), identity); err != nil || got != "present:regular file:2:7:1" {
		t.Fatalf("ReadPreconditionValue = %q, err=%v", got, err)
	}

	for _, tc := range []struct {
		name string
		pre  domain.Precondition
		res  Result
		err  error
	}{
		{"write_path timeout", path, Result{TimedOut: true, ExitCode: TimeoutExitCode}, nil},
		{"write_path transport", path, Result{}, errors.New("ssh down")},
		{"write_path unresolved", path, Result{ExitCode: 1}, nil},
		{"write_path malformed", path, Result{Stdout: []byte("relative\n")}, nil},
		{"write_path truncated", path, Result{Stdout: []byte("/opt/real\n"), Truncated: true}, nil},
		{"write_identity timeout", identity, Result{TimedOut: true, ExitCode: TimeoutExitCode}, nil},
		{"write_identity transport", identity, Result{}, errors.New("ssh down")},
		{"write_identity exit", identity, Result{ExitCode: 2, Stderr: []byte("fail")}, nil},
		{"write_identity malformed", identity, Result{Stdout: []byte("maybe\n")}, nil},
		{"write_identity malformed fields", identity, Result{Stdout: []byte("present:x:1:2\n")}, nil},
		{"write_identity truncated", identity, Result{Stdout: []byte("present:regular file:1:2:1\n"), Truncated: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := PreconditionCommand(tc.pre)
			if _, err := evalOne(t, tc.pre, ScriptedEntry{Argv: cmd.Argv, Result: tc.res, Err: tc.err}); err == nil {
				t.Fatal("expected fail-closed error")
			}
		})
	}
}

func TestWritePathPreconditionUserAndNonZeroError(t *testing.T) {
	pre := domain.Precondition{Kind: "write_path", Target: "/root/link", Expected: "/etc/hosts", User: "root"}
	cmd := PreconditionCommand(pre)
	got, err := ReadPreconditionValue(context.Background(), NewScripted([]ScriptedEntry{
		{Argv: cmd.Argv, Result: Result{ExitCode: 0, Stdout: []byte("/etc/hosts\n")}},
	}), pre)
	if err != nil || got != "/etc/hosts" {
		t.Fatalf("ReadPreconditionValue = %q, err=%v", got, err)
	}
	_, err = ReadPreconditionValue(context.Background(), NewScripted([]ScriptedEntry{
		{Argv: cmd.Argv, Result: Result{ExitCode: 1, Stderr: []byte("permission denied\n")}},
	}), pre)
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("non-zero readlink must fail closed with cause: %v", err)
	}
}
