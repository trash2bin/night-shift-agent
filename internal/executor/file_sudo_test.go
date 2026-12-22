// file_sudo_test.go: тесты привилегированного file_write и stale по content_sha256.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func sha256HexString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func privilegedFileAction(index int, path, content, expectedHash string) domain.Action {
	return domain.Action{
		Index:  index,
		Kind:   domain.ActionKindFileWrite,
		File:   &domain.FileAction{Path: path, Content: content, Sudo: true},
		Reason: "root config", Repeat: 1,
		Preview: domain.Preview{
			Diff:          "--- a" + path + "\n+++ b" + path + "\n@@ -1 +1 @@\n-old\n+new\n",
			SizeBefore:    4,
			SHA256Before:  expectedHash,
			Backup:        "/var/lib/agent/backups/7/1/1/original",
			Rollback:      "restore " + path + " from backup /var/lib/agent/backups/7/1/1/original",
			RiskTags:      []string{"file_overwrite", "config_write"},
			Preconditions: []domain.Precondition{{Kind: "content_sha256", Target: path, Expected: expectedHash, OK: true, User: "root"}},
		},
	}
}

func TestExecutePrivilegedFileWriteUsesSudoReadPathWriteAndPreservesHelper(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	const oldContent = "old\n"
	const newContent = "new\n"
	oldHash := sha256HexString(oldContent)
	action := privilegedFileAction(1, filePath, newContent, oldHash)
	pre := action.Preview.Preconditions[0]
	entries := []target.ScriptedEntry{
		{
			Argv:   target.PreconditionCommand(pre).Argv,
			Result: target.Result{Stdout: []byte(oldHash + "  " + filePath + "\n")},
		},
		{
			Argv:   []string{"sudo", "-n", "-u", "root", "readlink", "-f", "--", filePath},
			Result: target.Result{Stdout: []byte(filePath + "\n")},
		},
		{
			Argv:   []string{"sudo", "-n", "-u", "root", "/bin/bash", "-c", `cat > "$1"`, "_", filePath},
			Result: target.Result{ExitCode: 0},
		},
	}
	h := newExecHarness(t, entries)
	task := newApprovedTask(t, "7", []domain.Action{action})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.ExitCode != 0 || res.Kind != domain.ActionKindFileWrite || len(res.WrittenPaths) != 1 || res.WrittenPaths[0] != filePath {
		t.Fatalf("result = %+v", res)
	}
	execCalls := h.stub.ExecCalls()
	if len(execCalls) != 1 {
		t.Fatalf("exec calls = %+v", execCalls)
	}
	wantArgv := []string{"sudo", "-n", "-u", "root", "/bin/bash", "-c", `cat > "$1"`, "_", filePath}
	if strings.Join(execCalls[0].Argv, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("write argv = %v, want %v", execCalls[0].Argv, wantArgv)
	}
	if string(execCalls[0].Stdin) != newContent {
		t.Fatalf("write stdin = %q", execCalls[0].Stdin)
	}
	for _, arg := range execCalls[0].Argv {
		if strings.Contains(arg, newContent) {
			t.Fatalf("file content leaked into argv: %v", execCalls[0].Argv)
		}
	}
	if task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("executions used = %d", task.Pool[0].ExecutionsUsed)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	fw := events[len(events)-1]
	if fw.Type != journal.TypeCommand || fw.Actor != journal.ActorOps || fw.Content != "file_write "+filePath ||
		fw.ExitCode == nil || *fw.ExitCode != 0 || !strings.Contains(fw.Output, "size=4") ||
		!strings.Contains(fw.Output, "sha256_before="+oldHash) || !strings.Contains(fw.Output, "sha256_after="+sha256HexString(newContent)) {
		t.Fatalf("file_write event = %+v", fw)
	}
}

func TestExecuteCommandContentSHA256StaleAndFresh(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	const oldContent = "old\n"
	oldHash := sha256HexString(oldContent)
	pre := domain.Precondition{Kind: "content_sha256", Target: filePath, Expected: oldHash, OK: true}
	t.Run("stale content does not execute", func(t *testing.T) {
		action := commandAction(1, []string{"tee", filePath}, "write", 1, pre)
		action.Command.Stdin = "new\n"
		action.Preview.ResolvedArgv = []string{"/usr/bin/tee", filePath}
		action.Preview.WritePaths = []string{filePath}
		changedHash := sha256HexString("changed externally\n")
		h := newExecHarness(t, []target.ScriptedEntry{{
			Argv:   target.PreconditionCommand(pre).Argv,
			Result: target.Result{Stdout: []byte(changedHash + "  " + filePath + "\n")},
		}})
		task := newApprovedTask(t, "7", []domain.Action{action})
		_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
		if !errors.Is(err, ErrPlanStale) {
			t.Fatalf("err = %v, want ErrPlanStale", err)
		}
		if calls := h.stub.ExecCalls(); len(calls) != 0 {
			t.Fatalf("stale command executed: %+v", calls)
		}
		if task.Pool[0].ExecutionsUsed != 0 {
			t.Fatalf("executions used = %d, want 0", task.Pool[0].ExecutionsUsed)
		}
		if len(task.WrittenPaths) != 0 {
			t.Fatalf("written paths = %v, want empty", task.WrittenPaths)
		}
	})
	t.Run("fresh content executes with resolved argv", func(t *testing.T) {
		action := commandAction(1, []string{"tee", filePath}, "write", 1, pre)
		action.Command.Stdin = "new\n"
		action.Preview.ResolvedArgv = []string{"/usr/bin/tee", filePath}
		action.Preview.WritePaths = []string{filePath}
		h := newExecHarness(t, []target.ScriptedEntry{
			{
				Argv:   target.PreconditionCommand(pre).Argv,
				Result: target.Result{Stdout: []byte(oldHash + "  " + filePath + "\n")},
			},
			{
				Argv:   []string{"/usr/bin/tee", filePath},
				Result: target.Result{ExitCode: 0},
			},
		})
		task := newApprovedTask(t, "7", []domain.Action{action})
		res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if res.ExitCode != 0 || task.Pool[0].ExecutionsUsed != 1 || len(res.WrittenPaths) != 1 || res.WrittenPaths[0] != filePath {
			t.Fatalf("result = %+v pool=%+v", res, task.Pool)
		}
		execCalls := h.stub.ExecCalls()
		if len(execCalls) != 1 || string(execCalls[0].Stdin) != "new\n" {
			t.Fatalf("exec calls = %+v", execCalls)
		}
	})
}

func TestExecutePrivilegedFileWriteStaleContentDoesNotWrite(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	const oldContent = "old\n"
	const newContent = "new\n"
	oldHash := sha256HexString(oldContent)
	changedHash := sha256HexString("changed externally\n")
	action := privilegedFileAction(1, filePath, newContent, oldHash)
	pre := action.Preview.Preconditions[0]
	h := newExecHarness(t, []target.ScriptedEntry{{
		Argv:   target.PreconditionCommand(pre).Argv,
		Result: target.Result{Stdout: []byte(changedHash + "  " + filePath + "\n")},
	}})
	task := newApprovedTask(t, "7", []domain.Action{action})
	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) {
		t.Fatalf("err = %v, want ErrPlanStale", err)
	}
	if calls := h.stub.ExecCalls(); len(calls) != 0 {
		t.Fatalf("stale action wrote: %+v", calls)
	}
	if task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("executions used = %d, want 0", task.Pool[0].ExecutionsUsed)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Content == "file_write "+filePath {
			t.Fatalf("stale file_write journaled: %+v", ev)
		}
	}
}
