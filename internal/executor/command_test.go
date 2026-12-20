// command_test.go: тесты исполнения command по ResolvedArgv, предусловий и путей записи.
package executor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func resolvedCommandAction(index int, original, resolved []string, pre ...domain.Precondition) domain.Action {
	return domain.Action{
		Index:   index,
		Kind:    domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: original},
		Reason:  "resolved command",
		Repeat:  1,
		Preview: domain.Preview{
			ResolvedArgv:  resolved,
			WritePaths:    []string{"/tmp/a", "/tmp/b"},
			Preconditions: pre,
			RiskTags:      []string{},
		},
	}
}

func TestExecuteCommandUsesResolvedArgvAndKeepsOriginalEcho(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"/usr/bin/touch", "/tmp/x"}, Result: target.Result{ExitCode: 0, Stdout: []byte("done\n")}},
	})
	action := resolvedCommandAction(1, []string{"touch", "/tmp/x"}, []string{"/usr/bin/touch", "/tmp/x"})
	task := newApprovedTask(t, "7", []domain.Action{action})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Kind != domain.ActionKindCommand || res.Action.Command == nil ||
		strings.Join(res.Action.Command.Argv, " ") != "touch /tmp/x" {
		t.Fatalf("result echo = %+v", res)
	}
	if len(res.WrittenPaths) != 2 || res.WrittenPaths[0] != "/tmp/a" || res.WrittenPaths[1] != "/tmp/b" {
		t.Fatalf("written paths = %v", res.WrittenPaths)
	}
	execCalls := h.stub.ExecCalls()
	if len(execCalls) != 1 || strings.Join(execCalls[0].Argv, " ") != "/usr/bin/touch /tmp/x" {
		t.Fatalf("target exec calls = %+v", execCalls)
	}
	events := journalCommands(t, h.journalPath)
	if len(events) != 1 || events[0].Content != "touch /tmp/x" {
		t.Fatalf("journal commands = %+v", events)
	}
}

func TestExecuteCommandMissingResolvedArgvIsPlanStale(t *testing.T) {
	h := newExecHarness(t, nil)
	action := domain.Action{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"/usr/bin/true"}}, Repeat: 1,
	}
	task := newApprovedTask(t, "7", []domain.Action{action})
	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) {
		t.Fatalf("err = %v, want ErrPlanStale", err)
	}
	if len(h.stub.ExecCalls()) != 0 || task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("stale command executed: calls=%+v used=%d", h.stub.ExecCalls(), task.Pool[0].ExecutionsUsed)
	}
}

func TestExecuteCommandRechecksBinaryAndWritablePreconditions(t *testing.T) {
	const tool = "/usr/bin/tool"
	cases := []struct {
		name string
		pre  domain.Precondition
		res  target.Result
	}{
		{
			name: "binary path changed",
			pre:  domain.Precondition{Kind: "binary_path", Target: tool, Expected: tool, OK: true},
			res:  target.Result{ExitCode: 0, Stdout: []byte("/opt/other\n")},
		},
		{
			name: "binary sha changed",
			pre:  domain.Precondition{Kind: "binary_sha256", Target: tool, Expected: strings.Repeat("a", 64), OK: true},
			res:  target.Result{ExitCode: 0, Stdout: []byte(strings.Repeat("b", 64) + "  " + tool + "\n")},
		},
		{
			name: "binary inode changed",
			pre:  domain.Precondition{Kind: "binary_inode", Target: tool, Expected: "1:42", OK: true},
			res:  target.Result{ExitCode: 0, Stdout: []byte("1:43\n")},
		},
		{
			name: "binary mode changed",
			pre:  domain.Precondition{Kind: "binary_mode", Target: tool, Expected: "755", OK: true},
			res:  target.Result{ExitCode: 0, Stdout: []byte("700\n")},
		},
		{
			name: "writable lost",
			pre:  domain.Precondition{Kind: "writable", Target: "/tmp/x", Expected: target.ExpectedWritable, OK: true},
			res:  target.Result{ExitCode: 0, Stdout: []byte("not-writable\n")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := target.PreconditionCommand(tc.pre)
			h := newExecHarness(t, []target.ScriptedEntry{
				{Argv: cmd.Argv, Result: tc.res},
				{Argv: []string{tool}, Result: target.Result{ExitCode: 0}},
			})
			action := resolvedCommandAction(1, []string{tool}, []string{tool}, tc.pre)
			task := newApprovedTask(t, "7", []domain.Action{action})
			_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
			if !errors.Is(err, ErrPlanStale) {
				t.Fatalf("err = %v, want ErrPlanStale", err)
			}
			if len(h.stub.ExecCalls()) != 0 || task.Pool[0].ExecutionsUsed != 0 {
				t.Fatalf("stale action executed: calls=%+v used=%d", h.stub.ExecCalls(), task.Pool[0].ExecutionsUsed)
			}
		})
	}
}

func TestExecuteCommandPreconditionsPassThenExec(t *testing.T) {
	const tool = "/usr/bin/tool"
	pre := []domain.Precondition{
		{Kind: "binary_path", Target: tool, Expected: tool, OK: true},
		{Kind: "binary_sha256", Target: tool, Expected: strings.Repeat("a", 64), OK: true},
		{Kind: "binary_inode", Target: tool, Expected: "1:42", OK: true},
		{Kind: "binary_mode", Target: tool, Expected: "755", OK: true},
		{Kind: "writable", Target: "/tmp/a", Expected: target.ExpectedWritable, OK: true, User: "postgres"},
	}
	entries := []target.ScriptedEntry{
		{Argv: []string{tool}, Result: target.Result{ExitCode: 0}},
	}
	for _, p := range pre {
		entries = append(entries, target.ScriptedEntry{
			Argv:   target.PreconditionCommand(p).Argv,
			Result: target.Result{ExitCode: 0, Stdout: preconditionOutput(p)},
		})
	}
	h := newExecHarness(t, entries)
	action := resolvedCommandAction(1, []string{"true"}, []string{tool}, pre...)
	task := newApprovedTask(t, "7", []domain.Action{action})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.ExitCode != 0 || len(h.stub.ExecCalls()) != 1 || task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("result=%+v calls=%+v", res, h.stub.ExecCalls())
	}
}

func preconditionOutput(p domain.Precondition) []byte {
	switch p.Kind {
	case "binary_path":
		return []byte(p.Expected + "\n")
	case "binary_sha256":
		return []byte(p.Expected + "  " + p.Target + "\n")
	default:
		return []byte(p.Expected + "\n")
	}
}

func TestExecuteCommandWrittenPathsOnPartialAndTransportError(t *testing.T) {
	action := resolvedCommandAction(1, []string{"tee", "/tmp/a", "/tmp/b"}, []string{"/usr/bin/tee", "/tmp/a", "/tmp/b"})

	t.Run("partial non-zero keeps paths", func(t *testing.T) {
		h := newExecHarness(t, []target.ScriptedEntry{
			{Argv: []string{"/usr/bin/tee", "/tmp/a", "/tmp/b"}, Result: target.Result{ExitCode: 1, Stdout: []byte("partial")}},
		})
		task := newApprovedTask(t, "7", []domain.Action{action})
		res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
		if err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != 1 || len(res.WrittenPaths) != 2 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("timeout keeps paths", func(t *testing.T) {
		h := newExecHarness(t, []target.ScriptedEntry{
			{Argv: []string{"/usr/bin/tee", "/tmp/a", "/tmp/b"}, Result: target.Result{TimedOut: true, ExitCode: target.TimeoutExitCode}},
		})
		task := newApprovedTask(t, "7", []domain.Action{action})
		res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
		if err != nil {
			t.Fatal(err)
		}
		if !res.TimedOut || len(res.WrittenPaths) != 2 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("transport error drops paths", func(t *testing.T) {
		h := newExecHarness(t, []target.ScriptedEntry{
			{Argv: []string{"/usr/bin/tee", "/tmp/a", "/tmp/b"}, Err: errors.New("ssh down")},
		})
		task := newApprovedTask(t, "7", []domain.Action{action})
		res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
		if err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != target.TransportExitCode || len(res.WrittenPaths) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
}

func journalCommands(t *testing.T, path string) []journal.Event {
	t.Helper()
	events, err := journal.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []journal.Event
	for _, ev := range events {
		if ev.Type == journal.TypeCommand {
			out = append(out, ev)
		}
	}
	return out
}
