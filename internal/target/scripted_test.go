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
