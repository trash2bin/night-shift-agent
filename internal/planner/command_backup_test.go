// command_backup_test.go: тесты бэкапов, diff, rollback и fail-closed для файловых command.
package planner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func newCmdPlanner(t *testing.T, entries []target.ScriptedEntry) *testPlanner {
	t.Helper()
	return newTestPlanner(t, entries, defaultLimits())
}

func addCommand(t *testing.T, tp *testPlanner, draft *domain.Draft, argv []string, stdin string) {
	t.Helper()
	args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind":    "command",
		"command": map[string]any{"argv": argv, "stdin": stdin},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addActions(t, tp, draft, nil, string(args)); err != nil {
		t.Fatalf("add %v: %v", argv, err)
	}
}

func TestCommandBackupTeeSudoRootConfig(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	const oldContent = "listen 80;\n"
	const newContent = "listen 8080;\n"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"sudo", "-n", "-u", "root", "stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"sudo", "-n", "-u", "root", "cat", "--", filePath}, Result: target.Result{Stdout: []byte(oldContent)}},
	})
	draft := tp.planner.StartDraft("tee root config")
	addCommand(t, tp, &draft, []string{"sudo", "-n", "tee", filePath}, newContent)
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 1 {
		t.Fatalf("backups = %+v", preview.Backups)
	}
	backup := preview.Backups[0]
	wantPath := commandBackupPath(tp.backups, "7", 1, 1, 1)
	if backup.Target != filePath || backup.Backup != wantPath || backup.SizeBefore != len(oldContent) || backup.SHA256Before != sha256Hex([]byte(oldContent)) {
		t.Fatalf("backup preview = %+v, want path %s", backup, wantPath)
	}
	data, err := os.ReadFile(backup.Backup)
	if err != nil || string(data) != oldContent {
		t.Fatalf("backup content = %q err=%v", data, err)
	}
	assertPrivateBackup(t, tp.backups, backup.Backup)
	if !strings.Contains(preview.Diff, "-listen 80;") || !strings.Contains(preview.Diff, "+listen 8080;") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	if !strings.Contains(preview.Rollback, "restore "+filePath+" from backup "+backup.Backup) {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	if strings.Contains(preview.Rollback, "diff unavailable") {
		t.Fatalf("tee diff must be available: %q", preview.Rollback)
	}
	pre := preconditionsOfKind(preview.Preconditions, "content_sha256")
	if len(pre) != 1 || pre[0].Target != filePath || pre[0].Expected != backup.SHA256Before || pre[0].User != "root" || !pre[0].OK {
		t.Fatalf("content_sha256 = %+v", pre)
	}
	events := readJournal(t, tp.journal)
	foundBackup := false
	for _, ev := range events {
		if ev.Type == journal.TypeCommand && ev.Content == "backup "+backup.Backup {
			foundBackup = true
			if ev.ExitCode == nil || *ev.ExitCode != 0 || ev.Output != "size="+strconvItoa(len(oldContent))+" sha256="+backup.SHA256Before {
				t.Fatalf("backup event = %+v", ev)
			}
		}
	}
	if !foundBackup {
		t.Fatalf("journal has no backup event: %+v", events)
	}
}

func strconvItoa(v int) string {
	return jsonInt(v)
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestCommandBackupRMAndMultipleTeeTargets(t *testing.T) {
	t.Run("rm existing file", func(t *testing.T) {
		const filePath = "/etc/nginx/conf.d/old.conf"
		const oldContent = "server {}\n"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"pwd"}, Result: target.Result{Stdout: []byte("/etc/nginx/conf.d\n")}},
			{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte(oldContent)}},
		})
		draft := tp.planner.StartDraft("rm old config")
		addCommand(t, tp, &draft, []string{"rm", "-f", "old.conf"}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if len(preview.Backups) != 1 || preview.Backups[0].Target != filePath {
			t.Fatalf("backups = %+v", preview.Backups)
		}
		data, err := os.ReadFile(preview.Backups[0].Backup)
		if err != nil || string(data) != oldContent {
			t.Fatalf("backup content = %q err=%v", data, err)
		}
		if !strings.Contains(preview.Diff, "-server {}") || strings.Contains(preview.Diff, "+server {}") {
			t.Fatalf("rm diff = %q", preview.Diff)
		}
		if !strings.Contains(preview.Rollback, "restore "+filePath+" from backup ") {
			t.Fatalf("rollback = %q", preview.Rollback)
		}
	})

	t.Run("multiple tee targets", func(t *testing.T) {
		const a = "/etc/a"
		const b = "/etc/b"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"sudo", "-n", "-u", "root", "stat", "-c", "%F", "--", a}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"sudo", "-n", "-u", "root", "cat", "--", a}, Result: target.Result{Stdout: []byte("old-a\n")}},
			{Argv: []string{"sudo", "-n", "-u", "root", "stat", "-c", "%F", "--", b}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"sudo", "-n", "-u", "root", "cat", "--", b}, Result: target.Result{Stdout: []byte("old-b\n")}},
		})
		draft := tp.planner.StartDraft("tee two")
		addCommand(t, tp, &draft, []string{"sudo", "-n", "tee", a, b}, "new\n")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if len(preview.Backups) != 2 {
			t.Fatalf("backups = %+v", preview.Backups)
		}
		if preview.Backups[0].Backup == preview.Backups[1].Backup {
			t.Fatalf("backup paths must differ: %+v", preview.Backups)
		}
		for _, backup := range preview.Backups {
			if !strings.Contains(preview.Rollback, "restore "+backup.Target+" from backup "+backup.Backup) {
				t.Fatalf("rollback missing %s: %q", backup.Target, preview.Rollback)
			}
		}
		if !strings.Contains(preview.Diff, "-old-a\n") || !strings.Contains(preview.Diff, "-old-b\n") ||
			!strings.Contains(preview.Diff, "+new\n") {
			t.Fatalf("multi diff = %q", preview.Diff)
		}
	})
}

func TestCommandBackupNewFileAndChmodNoBackup(t *testing.T) {
	const newPath = "/etc/nginx/conf.d/new.conf"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", newPath}, Result: target.Result{ExitCode: 1, Stderr: []byte("No such file or directory\n")}},
	})
	draft := tp.planner.StartDraft("new file")
	addCommand(t, tp, &draft, []string{"tee", newPath}, "server {}\n")
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 0 {
		t.Fatalf("new file must not have backups: %+v", preview.Backups)
	}
	if !strings.Contains(preview.Rollback, "remove created file "+newPath) {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	if !strings.Contains(preview.Diff, "+server {}") {
		t.Fatalf("new file diff = %q", preview.Diff)
	}
	if _, err := os.Stat(filepath.Join(tp.backups, "7")); !os.IsNotExist(err) {
		t.Fatalf("new file created backup dir: %v", err)
	}

	const chmodPath = "/etc/nginx/nginx.conf"
	tp2 := newCmdPlanner(t, nil)
	draft2 := tp2.planner.StartDraft("chmod")
	addCommand(t, tp2, &draft2, []string{"chmod", "0644", chmodPath}, "")
	plan2, err := finishPlan(t, tp2, &draft2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Actions[0].Preview.Backups) != 0 {
		t.Fatalf("chmod backups = %+v", plan2.Actions[0].Preview.Backups)
	}
	for _, call := range tp2.stub.ReadCalls() {
		if call.Argv[0] == "cat" {
			t.Fatalf("chmod read file content: %+v", call.Argv)
		}
	}
	if _, err := os.Stat(filepath.Join(tp2.backups, "7")); !os.IsNotExist(err) {
		t.Fatalf("chmod created backup dir: %v", err)
	}
}

func TestCommandBackupFailClosed(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		argv    []string
		entries []target.ScriptedEntry
	}{
		{
			name: "directory target",
			path: "/etc/nginx/conf.d",
			argv: []string{"rm", "-r", "conf.d"},
			entries: []target.ScriptedEntry{
				{Argv: []string{"pwd"}, Result: target.Result{Stdout: []byte("/etc/nginx\n")}},
				{Argv: []string{"stat", "-c", "%F", "--", "/etc/nginx/conf.d"}, Result: target.Result{Stdout: []byte("directory\n")}},
			},
		},
		{
			name: "unreadable target",
			path: "/etc/nginx/conf.d/site.conf",
			argv: []string{"sed", "-i", "s/a/b/", "/etc/nginx/conf.d/site.conf"},
			entries: []target.ScriptedEntry{
				{Argv: []string{"stat", "-c", "%F", "--", "/etc/nginx/conf.d/site.conf"}, Result: target.Result{Stdout: []byte("regular file\n")}},
				{Argv: []string{"cat", "--", "/etc/nginx/conf.d/site.conf"}, Result: target.Result{ExitCode: 1, Stderr: []byte("permission denied\n")}},
			},
		},
		{
			name: "truncated target",
			path: "/etc/nginx/conf.d/site.conf",
			argv: []string{"sed", "-i", "s/a/b/", "/etc/nginx/conf.d/site.conf"},
			entries: []target.ScriptedEntry{
				{Argv: []string{"stat", "-c", "%F", "--", "/etc/nginx/conf.d/site.conf"}, Result: target.Result{Stdout: []byte("regular file\n")}},
				{Argv: []string{"cat", "--", "/etc/nginx/conf.d/site.conf"}, Result: target.Result{Stdout: []byte("partial"), Truncated: true}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newCmdPlanner(t, tc.entries)
			if tc.name == "truncated target" {
				tp.stub.SetStreamFunc(func(_ context.Context, _ target.Command, _ io.Reader, stdout, stderr io.Writer) (target.Result, error) {
					_, _ = stdout.Write([]byte("partial"))
					return target.Result{Truncated: true}, nil
				})
			}
			draft := tp.planner.StartDraft(tc.name)
			addCommand(t, tp, &draft, tc.argv, "")
			_, err := finishPlan(t, tp, &draft, nil)
			if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed: backup ") {
				t.Fatalf("err = %v, want precondition_failed: backup ...", err)
			}
			if calls := tp.stub.ExecCalls(); len(calls) != 0 {
				t.Fatalf("planning executed command: %+v", calls)
			}
			if _, statErr := os.Stat(filepath.Join(tp.backups, "7")); !os.IsNotExist(statErr) {
				t.Fatalf("failed backup left files: %v", statErr)
			}
			if len(draft.Actions) != 1 {
				t.Fatal("refusal must not change draft")
			}
		})
	}
}

func TestCommandBackupSedDiffUnavailableAndMvCp(t *testing.T) {
	t.Run("sed -i diff unavailable", func(t *testing.T) {
		const filePath = "/etc/nginx/conf.d/site.conf"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte("old\n")}},
		})
		draft := tp.planner.StartDraft("sed")
		addCommand(t, tp, &draft, []string{"sed", "-i", "s/old/new/", filePath}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if preview.Diff != "" {
			t.Fatalf("sed diff = %q, want empty", preview.Diff)
		}
		if !strings.Contains(preview.Rollback, "diff unavailable without executing the command") ||
			!strings.Contains(preview.Rollback, "restore "+filePath+" from backup "+preview.Backups[0].Backup) {
			t.Fatalf("sed rollback = %q", preview.Rollback)
		}
		if len(preview.Backups) != 1 {
			t.Fatalf("sed backups = %+v", preview.Backups)
		}
	})

	t.Run("cp readable source diff", func(t *testing.T) {
		const source = "/tmp/source.conf"
		const dest = "/etc/nginx/conf.d/dest.conf"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", dest}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", dest}, Result: target.Result{Stdout: []byte("old\n")}},
			{Argv: []string{"cat", "--", source}, Result: target.Result{Stdout: []byte("new\n")}},
		})
		draft := tp.planner.StartDraft("cp")
		addCommand(t, tp, &draft, []string{"cp", source, dest}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if !strings.Contains(preview.Diff, "-old\n") || !strings.Contains(preview.Diff, "+new\n") {
			t.Fatalf("cp diff = %q", preview.Diff)
		}
		if len(preview.Backups) != 1 || preview.Backups[0].Target != dest {
			t.Fatalf("cp backups = %+v", preview.Backups)
		}
	})

	t.Run("mv backs up source and existing dest", func(t *testing.T) {
		const source = "/tmp/source.conf"
		const dest = "/etc/dest.conf"
		tp := newCmdPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", source}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", source}, Result: target.Result{Stdout: []byte("source\n")}},
			{Argv: []string{"stat", "-c", "%F", "--", dest}, Result: target.Result{Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", dest}, Result: target.Result{Stdout: []byte("dest\n")}},
		})
		draft := tp.planner.StartDraft("mv")
		addCommand(t, tp, &draft, []string{"mv", source, dest}, "")
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if len(preview.Backups) != 2 {
			t.Fatalf("mv backups = %+v", preview.Backups)
		}
		targets := map[string]bool{}
		for _, b := range preview.Backups {
			targets[b.Target] = true
		}
		if !targets[source] || !targets[dest] {
			t.Fatalf("mv backup targets = %+v", targets)
		}
		if !strings.Contains(preview.Rollback, "diff unavailable") {
			t.Fatalf("mv rollback = %q", preview.Rollback)
		}
	})
}

func TestCommandBackupSensitiveTargetRedacted(t *testing.T) {
	const filePath = "/tmp/.env"
	const oldSecret = "TOKEN=old-secret\n"
	const newContent = "TOKEN=new\n"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{Stdout: []byte(oldSecret)}},
	})
	draft := tp.planner.StartDraft("secret env")
	addCommand(t, tp, &draft, []string{"tee", filePath}, newContent)
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if len(preview.Backups) != 1 || preview.Backups[0].Target != filePath {
		t.Fatalf("backups = %+v", preview.Backups)
	}
	if len(preview.SensitiveReads) == 0 || !containsString(preview.SensitiveReads, filePath) {
		t.Fatalf("sensitive reads = %+v", preview.SensitiveReads)
	}
	if strings.Contains(preview.Diff, oldSecret) || strings.Contains(preview.Diff, "old-secret") {
		t.Fatalf("old secret leaked into diff: %q", preview.Diff)
	}
	if !strings.Contains(preview.Diff, "+TOKEN=new") {
		t.Fatalf("redacted diff missing new content: %q", preview.Diff)
	}
	backupData, err := os.ReadFile(preview.Backups[0].Backup)
	if err != nil || string(backupData) != oldSecret {
		t.Fatalf("backup content = %q err=%v", backupData, err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backups[0].Backup)
	for _, ev := range readJournal(t, tp.journal) {
		fields := []string{ev.Content, ev.Output, ev.Text}
		for _, field := range fields {
			if strings.Contains(field, oldSecret) || strings.Contains(field, "old-secret") {
				t.Fatalf("secret leaked into journal: %+v", ev)
			}
		}
	}
	if !containsString(preview.RiskTags, "secret_read") || plan.Risk != domain.RiskHigh {
		t.Fatalf("risk/tags = %s/%v", plan.Risk, preview.RiskTags)
	}
}

func TestCommandBackupSensitiveForbidRejectedBeforeReads(t *testing.T) {
	policy := fullPolicyWithSensitiveReads(t, `"rules": [
		{"rule": "sensitive-read-env-forbid", "basenames": [".env", "*.env"], "mode": "forbid"}
	]`)
	tp := newTestPlannerPolicy(t, policy, nil, defaultLimits())
	draft := tp.planner.StartDraft("forbid env")
	before, _ := json.Marshal(draft)
	_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"command","command":{"argv":["tee","/tmp/.env"],"stdin":"x"}}]}`)
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden_action:") ||
		!strings.Contains(err.Error(), "sensitive-read-env-forbid") {
		t.Fatalf("err = %v, want forbidden_action sensitive-read-env-forbid", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("forbid command touched target: %+v", calls)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed: %s", after)
	}
}

func TestCommandBackupUnexpectedReadErrorFailsClosed(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	tp := newCmdPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Err: errors.New("ssh down")},
	})
	draft := tp.planner.StartDraft("read error")
	addCommand(t, tp, &draft, []string{"tee", filePath}, "x\n")
	_, err := finishPlan(t, tp, &draft, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed: backup "+filePath) {
		t.Fatalf("err = %v, want precondition_failed backup", err)
	}
}
