// scripted_test.go: тесты scripted-фейка target: транскрипт, промах, запись вызовов.
package target

import (
	"context"
	"errors"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestScriptedTranscript(t *testing.T) {
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"ls", "-la"}, Result: Result{ExitCode: 0, Stdout: []byte("ok\n")}},
		{Argv: []string{"fail"}, Err: errors.New("ssh down")},
	})
	res, err := s.Read(context.Background(), Command{Argv: []string{"ls", "-la"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || string(res.Stdout) != "ok\n" {
		t.Fatalf("result = %+v", res)
	}
	if _, err := s.Exec(context.Background(), Command{Argv: []string{"fail"}}); err == nil || err.Error() != "ssh down" {
		t.Fatalf("exec err = %v", err)
	}
	calls := s.Calls()
	if len(calls) != 2 || calls[0].Argv[1] != "-la" || calls[1].Argv[0] != "fail" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestScriptedUnexpectedCommandIsError(t *testing.T) {
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"true"}, Result: Result{ExitCode: 0}},
	})
	res, err := s.Read(context.Background(), Command{Argv: []string{"rm", "-rf", "/"}})
	if !errors.Is(err, ErrScriptedMiss) {
		t.Fatalf("err = %v, want ErrScriptedMiss", err)
	}
	if res.ExitCode != 0 || len(res.Stdout) != 0 || len(res.Stderr) != 0 {
		t.Fatalf("result must be empty on miss: %+v", res)
	}
}

func TestScriptedRespectsContext(t *testing.T) {
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"true"}, Result: Result{ExitCode: 0}},
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Read(ctx, Command{Argv: []string{"true"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestEvaluatePreconditionsEmptyFileAndTruncatedHash(t *testing.T) {
	path := "/etc/app/empty.conf"
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", path}, Result: Result{ExitCode: 0, Stdout: []byte("regular empty file\n")}},
		{Argv: []string{"cat", "--", path}, Result: Result{ExitCode: 0, Stdout: []byte("x"), Truncated: true}},
	})
	pre := []domain.Precondition{{Kind: "file", Target: path, Expected: ExpectedRegularFile}}
	got, err := EvaluatePreconditions(context.Background(), s, pre)
	if err != nil {
		t.Fatalf("empty file precondition: %v", err)
	}
	if !got[0].OK {
		t.Fatalf("regular empty file must match %q: %+v", ExpectedRegularFile, got[0])
	}
	_, err = EvaluatePreconditions(context.Background(), s, []domain.Precondition{
		{Kind: "content_sha256", Target: path, Expected: "deadbeef"},
	})
	if err == nil {
		t.Fatal("truncated content must not be hashed silently")
	}
}

func TestEvaluatePreconditionsExecutable(t *testing.T) {
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"command", "-v", "bash"}, Result: Result{ExitCode: 0, Stdout: []byte("/usr/bin/bash\n")}},
		{Argv: []string{"command", "-v", "python3"}, Result: Result{ExitCode: 1}},
	})
	pre := []domain.Precondition{
		{Kind: "executable", Target: "bash", Expected: ExpectedExists},
		{Kind: "executable", Target: "python3", Expected: ExpectedExists},
	}
	got, err := EvaluatePreconditions(context.Background(), s, pre)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].OK || got[1].OK {
		t.Fatalf("executable preconditions = %+v", got)
	}
}

func TestEvaluatePreconditionsExecutableErrorsAreNotMissing(t *testing.T) {
	pre := []domain.Precondition{{Kind: "executable", Target: "bash", Expected: ExpectedExists}}
	for _, tc := range []struct {
		name string
		res  Result
		err  error
	}{
		{"timeout", Result{TimedOut: true, ExitCode: TimeoutExitCode}, nil},
		{"transport error", Result{}, errors.New("ssh down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewScripted([]ScriptedEntry{{Argv: []string{"command", "-v", "bash"}, Result: tc.res, Err: tc.err}})
			if _, err := EvaluatePreconditions(context.Background(), s, pre); err == nil {
				t.Fatalf("executable %s must fail the precondition, not report missing", tc.name)
			}
		})
	}

	blank := NewScripted([]ScriptedEntry{{
		Argv: []string{"command", "-v", "bash"}, Result: Result{ExitCode: 0, Stdout: []byte("  \n")},
	}})
	got, err := EvaluatePreconditions(context.Background(), blank, pre)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].OK {
		t.Fatalf("blank interpreter path must not count as executable: %+v", got[0])
	}

	missing := NewScripted([]ScriptedEntry{{
		Argv: []string{"command", "-v", "python3"}, Result: Result{ExitCode: 1},
	}})
	got, err = EvaluatePreconditions(context.Background(), missing, []domain.Precondition{{
		Kind: "executable", Target: "python3", Expected: ExpectedMissing,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].OK {
		t.Fatalf("missing interpreter precondition = %+v", got[0])
	}
}

func TestEvaluatePreconditionsTimeoutIsNotMissing(t *testing.T) {
	path := "/opt/app/new.conf"
	s := NewScripted([]ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", path}, Result: Result{TimedOut: true, ExitCode: TimeoutExitCode}},
	})
	_, err := EvaluatePreconditions(context.Background(), s, []domain.Precondition{
		{Kind: "file", Target: path, Expected: ExpectedMissing},
	})
	if err == nil {
		t.Fatal("timed out stat must fail the precondition, not report missing")
	}
}
