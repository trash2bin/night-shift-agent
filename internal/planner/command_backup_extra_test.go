// command_backup_extra_test.go: тесты symlink-целей и потокового бэкапа больших файлов.
package planner

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestCommandBackupSymlinkDirectoryEntryAccepted(t *testing.T) {
	t.Run("ln -sf existing symlink", func(t *testing.T) {
		const link = "/etc/nginx/sites-enabled/foo"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", link}, Result: target.Result{Stdout: []byte("symbolic link\n")}},
		})
		draft := tp.planner.StartDraft("enable site")
		addCommand(t, tp, &draft, []string{"ln", "-sf", "/etc/hosts", link}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatalf("finish: %v", err)
		}
		preview := plan.Actions[0].Preview
		if len(preview.Backups) != 0 {
			t.Fatalf("symlink must not have content backups: %+v", preview.Backups)
		}
		if _, err := os.Stat(filepath.Join(tp.backups, "7")); !os.IsNotExist(err) {
			t.Fatalf("symlink created backup dir: %v", err)
		}
	})

	t.Run("rm -f existing symlink", func(t *testing.T) {
		const link = "/etc/nginx/sites-enabled/foo"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"pwd"}, Result: target.Result{Stdout: []byte("/etc/nginx/sites-enabled\n")}},
			{Argv: []string{"stat", "-c", "%F", "--", link}, Result: target.Result{Stdout: []byte("symbolic link\n")}},
		})
		draft := tp.planner.StartDraft("disable site")
		addCommand(t, tp, &draft, []string{"rm", "-f", "foo"}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatalf("finish: %v", err)
		}
		preview := plan.Actions[0].Preview
		if len(preview.Backups) != 0 {
			t.Fatalf("rm symlink must not have content backups: %+v", preview.Backups)
		}
		if _, err := os.Stat(filepath.Join(tp.backups, "7")); !os.IsNotExist(err) {
			t.Fatalf("rm symlink created backup dir: %v", err)
		}
	})
}

func TestCommandBackupSymlinkContentWriteFollowsTarget(t *testing.T) {
	const link = "/etc/nginx/sites-enabled/site.conf"
	const oldContent = "listen 80;\n"
	const newContent = "listen 8080;\n"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", link}, Result: target.Result{Stdout: []byte("symbolic link\n")}},
		{Argv: []string{"stat", "-L", "-c", "%F", "--", link}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", link}, Result: target.Result{Stdout: []byte(oldContent)}},
	})
	draft := tp.planner.StartDraft("write through symlink")
	addCommand(t, tp, &draft, []string{"tee", link}, newContent)
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 1 || preview.Backups[0].Target != link {
		t.Fatalf("backups = %+v", preview.Backups)
	}
	data, err := os.ReadFile(preview.Backups[0].Backup)
	if err != nil || string(data) != oldContent {
		t.Fatalf("backup = %q err=%v", data, err)
	}
	if !strings.Contains(preview.Diff, "-listen 80;") || !strings.Contains(preview.Diff, "+listen 8080;") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	if pre := preconditionsOfKind(preview.Preconditions, "content_sha256"); len(pre) != 1 || pre[0].Target != link || pre[0].Expected != sha256Hex([]byte(oldContent)) {
		t.Fatalf("content_sha256 = %+v", pre)
	}
}

func TestCommandBackupStreamsLargeFile(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/large.conf"
	oldContent := strings.Repeat("a", 300_000) + "\n"
	newContent := "small\n"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte("a"), Truncated: true}},
	})
	tp.stub.SetStreamFunc(func(_ context.Context, _ target.Command, _ io.Reader, stdout, stderr io.Writer) (target.Result, error) {
		_, _ = stdout.Write([]byte(oldContent))
		return target.Result{ExitCode: 0}, nil
	})
	draft := tp.planner.StartDraft("large config")
	addCommand(t, tp, &draft, []string{"tee", filePath}, newContent)
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 1 || preview.Backups[0].SizeBefore != len(oldContent) ||
		preview.Backups[0].SHA256Before != sha256Hex([]byte(oldContent)) {
		t.Fatalf("backups = %+v", preview.Backups)
	}
	data, err := os.ReadFile(preview.Backups[0].Backup)
	if err != nil || string(data) != oldContent {
		t.Fatalf("backup size = %d err=%v", len(data), err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backups[0].Backup)
	if !strings.Contains(preview.Diff, "+small") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	if len(tp.stub.StreamCalls()) != 1 || len(tp.stub.ExecCalls()) != 0 {
		t.Fatalf("stream calls = %+v exec calls = %+v", tp.stub.StreamCalls(), tp.stub.ExecCalls())
	}
	found := false
	for _, ev := range readJournal(t, tp.journal) {
		if ev.Type == journal.TypeCommand && ev.Content == "cat -- "+filePath {
			found = true
		}
	}
	if !found {
		t.Fatal("streamed read not journaled")
	}
}

func TestCommandBackupStreamLargeLimitAndErrors(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/large.conf"
	newPlanner := func(t *testing.T, stream target.StreamFunc) *testPlanner {
		t.Helper()
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte("a"), Truncated: true}},
		})
		tp.stub.SetStreamFunc(stream)
		return tp
	}

	t.Run("exceeds backup limit", func(t *testing.T) {
		tp := newPlanner(t, func(_ context.Context, _ target.Command, _ io.Reader, stdout, _ io.Writer) (target.Result, error) {
			_, _ = stdout.Write([]byte("12345678901234567890"))
			return target.Result{ExitCode: 0}, nil
		})
		tp.planner.backupMaxBytes = 10
		draft := tp.planner.StartDraft("too large")
		addCommand(t, tp, &draft, []string{"tee", filePath}, "x\n")
		_, err := finishPlan(t, tp, &draft, nil)
		if err == nil || !strings.Contains(err.Error(), "precondition_failed: backup "+filePath) ||
			!strings.Contains(err.Error(), "exceeds backup limit 10") {
			t.Fatalf("err = %v, want backup limit failure", err)
		}
		if _, statErr := os.Stat(filepath.Join(tp.backups, "7")); !os.IsNotExist(statErr) {
			t.Fatalf("failed streamed backup left files: %v", statErr)
		}
	})

	t.Run("stream error", func(t *testing.T) {
		tp := newPlanner(t, func(_ context.Context, _ target.Command, _ io.Reader, _, _ io.Writer) (target.Result, error) {
			return target.Result{}, errors.New("stream broke")
		})
		draft := tp.planner.StartDraft("stream error")
		addCommand(t, tp, &draft, []string{"tee", filePath}, "x\n")
		_, err := finishPlan(t, tp, &draft, nil)
		if err == nil || !strings.Contains(err.Error(), "precondition_failed: backup "+filePath) {
			t.Fatalf("err = %v, want fail-closed", err)
		}
	})

	t.Run("no streamer", func(t *testing.T) {
		tp := newPlanner(t, nil)
		tp.planner.reader = readOnlyTarget{Reader: tp.stub}
		draft := tp.planner.StartDraft("no streamer")
		addCommand(t, tp, &draft, []string{"tee", filePath}, "x\n")
		_, err := finishPlan(t, tp, &draft, nil)
		if err == nil || !strings.Contains(err.Error(), "precondition_failed: backup "+filePath) ||
			!strings.Contains(err.Error(), "streaming") {
			t.Fatalf("err = %v, want no streamer failure", err)
		}
	})
}

type readOnlyTarget struct {
	target.Reader
}

func TestCommandBackupStreamedSensitiveRedacted(t *testing.T) {
	const filePath = "/tmp/.env"
	const oldSecret = "TOKEN=old-secret-value\n"
	const newContent = "TOKEN=new\n"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte("partial"), Truncated: true}},
	})
	tp.planner.backupMaxBytes = 1024
	tp.stub.SetStreamFunc(func(_ context.Context, _ target.Command, _ io.Reader, stdout, _ io.Writer) (target.Result, error) {
		_, _ = stdout.Write([]byte(oldSecret))
		return target.Result{ExitCode: 0}, nil
	})
	draft := tp.planner.StartDraft("large secret")
	addCommand(t, tp, &draft, []string{"tee", filePath}, newContent)
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 1 {
		t.Fatalf("backups = %+v", preview.Backups)
	}
	data, err := os.ReadFile(preview.Backups[0].Backup)
	if err != nil || string(data) != oldSecret {
		t.Fatalf("backup = %q err=%v", data, err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backups[0].Backup)
	if strings.Contains(preview.Diff, "old-secret-value") {
		t.Fatalf("secret leaked into diff: %q", preview.Diff)
	}
	for _, ev := range readJournal(t, tp.journal) {
		for _, field := range []string{ev.Content, ev.Output, ev.Text} {
			if strings.Contains(field, "old-secret-value") {
				t.Fatalf("secret leaked into journal: %+v", ev)
			}
		}
		if ev.OutputFile != "" {
			out, readErr := os.ReadFile(ev.OutputFile)
			if readErr == nil && strings.Contains(string(out), "old-secret-value") {
				t.Fatalf("secret leaked into output artifact %s", ev.OutputFile)
			}
		}
	}
}
