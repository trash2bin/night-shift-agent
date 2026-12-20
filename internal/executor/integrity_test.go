// integrity_test.go: тесты повторной проверки предусловий write_path/write_identity исполнителем.
package executor

import (
	"context"
	"errors"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func integrityPreConditions(path, expectedPath, expectedIdentity string) []domain.Precondition {
	return []domain.Precondition{
		{Kind: "write_path", Target: path, Expected: expectedPath, OK: true},
		{Kind: "write_identity", Target: path, Expected: expectedIdentity, OK: true},
	}
}

func TestExecuteCommandRechecksWriteIntegrity(t *testing.T) {
	const path = "/tmp/target.conf"
	cases := []struct {
		name      string
		expected  domain.Precondition
		actualOut string
	}{
		{"path mismatch", domain.Precondition{Kind: "write_path", Target: path, Expected: path}, "/etc/shadow\n"},
		{"identity mismatch", domain.Precondition{Kind: "write_identity", Target: path, Expected: "missing"}, "present:regular file:1:42:1\n"},
		{"identity created", domain.Precondition{Kind: "write_identity", Target: path, Expected: "present:regular file:1:42:1"}, "missing\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := target.PreconditionCommand(tc.expected)
			h := newExecHarness(t, []target.ScriptedEntry{
				{Argv: cmd.Argv, Result: target.Result{ExitCode: 0, Stdout: []byte(tc.actualOut)}},
				{Argv: []string{"/usr/bin/tee", path}, Result: target.Result{ExitCode: 0}},
			})
			action := resolvedCommandAction(1, []string{"tee", path}, []string{"/usr/bin/tee", path}, tc.expected)
			task := newApprovedTask(t, "7", []domain.Action{action})
			_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
			if !errors.Is(err, ErrPlanStale) {
				t.Fatalf("err = %v, want ErrPlanStale", err)
			}
			if len(h.stub.ExecCalls()) != 0 || task.Pool[0].ExecutionsUsed != 0 || len(task.WrittenPaths) != 0 {
				t.Fatalf("stale action executed: calls=%+v used=%d written=%v",
					h.stub.ExecCalls(), task.Pool[0].ExecutionsUsed, task.WrittenPaths)
			}
		})
	}
}

func TestExecuteCommandPassesWriteIntegrity(t *testing.T) {
	const path = "/tmp/target.conf"
	pre := append(
		[]domain.Precondition{{Kind: "writable", Target: path, Expected: target.ExpectedWritable, OK: true}},
		integrityPreConditions(path, path, "missing")...)
	entries := []target.ScriptedEntry{
		{Argv: []string{"/usr/bin/tee", path}, Result: target.Result{ExitCode: 0}},
	}
	for _, p := range pre {
		entries = append(entries, target.ScriptedEntry{
			Argv:   target.PreconditionCommand(p).Argv,
			Result: target.Result{ExitCode: 0, Stdout: preconditionOutput(p)},
		})
	}
	h := newExecHarness(t, entries)
	action := resolvedCommandAction(1, []string{"tee", path}, []string{"/usr/bin/tee", path}, pre...)
	task := newApprovedTask(t, "7", []domain.Action{action})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || len(res.WrittenPaths) == 0 || len(h.stub.ExecCalls()) != 1 {
		t.Fatalf("result=%+v exec=%+v", res, h.stub.ExecCalls())
	}
}

func TestExecuteFileWriteRechecksSymlinkIdentity(t *testing.T) {
	const path = "/tmp/link.conf"
	pre := integrityPreConditions(path, path, "missing")
	pathCmd := target.PreconditionCommand(pre[0])
	identityCmd := target.PreconditionCommand(pre[1])
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: pathCmd.Argv, Result: target.Result{ExitCode: 0, Stdout: []byte("/etc/shadow\n")}},
		{Argv: identityCmd.Argv, Result: target.Result{ExitCode: 0, Stdout: []byte("missing\n")}},
		{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", "/etc/shadow"}, Result: target.Result{ExitCode: 0}},
	})
	action := fileAction(1, path, "new\n", pre...)
	action.Preview.WritePaths = []string{path}
	task := newApprovedTask(t, "7", []domain.Action{action})
	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) {
		t.Fatalf("err = %v, want ErrPlanStale", err)
	}
	if len(h.stub.ExecCalls()) != 0 || task.Pool[0].ExecutionsUsed != 0 || len(task.WrittenPaths) != 0 {
		t.Fatalf("stale file_write executed: calls=%+v used=%d written=%v",
			h.stub.ExecCalls(), task.Pool[0].ExecutionsUsed, task.WrittenPaths)
	}
}

func TestExecuteFileWritePassesIntegrity(t *testing.T) {
	const path = "/tmp/plain.conf"
	pre := integrityPreConditions(path, path, "present:regular file:1:42:1")
	entries := []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", path}, Result: target.Result{ExitCode: 0, Stdout: []byte(path + "\n")}},
		{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", path}, Result: target.Result{ExitCode: 0}},
	}
	for _, p := range pre {
		entries = append(entries, target.ScriptedEntry{
			Argv:   target.PreconditionCommand(p).Argv,
			Result: target.Result{ExitCode: 0, Stdout: []byte(p.Expected + "\n")},
		})
	}
	h := newExecHarness(t, entries)
	action := fileAction(1, path, "new\n", pre...)
	task := newApprovedTask(t, "7", []domain.Action{action})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || len(res.WrittenPaths) != 1 || res.WrittenPaths[0] != path {
		t.Fatalf("result = %+v", res)
	}
	if len(h.stub.ExecCalls()) != 1 {
		t.Fatalf("exec calls = %+v", h.stub.ExecCalls())
	}
}
