// privileged_test.go: тесты file_write с sudo, бэкап/diff и предусловия от root.
package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func preconditionEntry(kind, path, user string, result target.Result) target.ScriptedEntry {
	return target.ScriptedEntry{
		Argv:   target.PreconditionCommand(domain.Precondition{Kind: kind, Target: path, User: user}).Argv,
		Result: result,
	}
}

func TestFinishPrivilegedFileWriteExistingBackupDiffAndRootPreconditions(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/site.conf"
	const oldContent = "listen 80;\n"
	const newContent = "listen 8080;\n"
	wantHashBytes := sha256.Sum256([]byte(oldContent))
	wantHash := hex.EncodeToString(wantHashBytes[:])

	tp := newTestPlanner(t, []target.ScriptedEntry{
		preconditionEntry("write_path", filePath, "root", target.Result{Stdout: []byte(filePath + "\n")}),
		preconditionEntry("write_identity", filePath, "root", target.Result{Stdout: []byte("present:regular file:1:101:1\n")}),
		preconditionEntry("file", filePath, "root", target.Result{Stdout: []byte("regular file\n")}),
		{Argv: []string{"sudo", "-n", "-u", "root", "cat", "--", filePath}, Result: target.Result{Stdout: []byte(oldContent)}},
		preconditionEntry("dir", "/etc/nginx/conf.d", "root", target.Result{Stdout: []byte("directory\n")}),
		preconditionEntry("writable", filePath, "root", target.Result{Stdout: []byte("writable\n")}),
	}, defaultLimits())
	draft := tp.planner.StartDraft("root config")
	args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind":   "file_write",
		"file":   map[string]any{"path": filePath, "content": newContent, "sudo": true},
		"reason": "update nginx",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addActions(t, tp, &draft, nil, string(args)); err != nil {
		t.Fatalf("add: %v", err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	action := plan.Actions[0]
	if action.File == nil || !action.File.Sudo {
		t.Fatalf("file action = %+v", action.File)
	}
	preview := action.Preview
	if preview.SizeBefore != len(oldContent) || preview.SHA256Before != wantHash {
		t.Fatalf("preview size/hash = %d %s", preview.SizeBefore, preview.SHA256Before)
	}
	if !strings.Contains(preview.Diff, "-listen 80;") || !strings.Contains(preview.Diff, "+listen 8080;") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	wantBackup := filepath.Join(tp.backups, "7", "1", "1", "original")
	if preview.Backup != wantBackup {
		t.Fatalf("backup = %q, want %q", preview.Backup, wantBackup)
	}
	data, err := os.ReadFile(preview.Backup)
	if err != nil || string(data) != oldContent {
		t.Fatalf("backup content = %q err=%v", data, err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backup)
	if !strings.Contains(preview.Rollback, "restore "+filePath+" from backup "+preview.Backup) {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	for _, kind := range []string{"content_sha256", "dir", "writable", "write_path", "write_identity"} {
		items := preconditionsOfKind(preview.Preconditions, kind)
		if len(items) == 0 {
			t.Fatalf("missing %s precondition: %+v", kind, preview.Preconditions)
		}
		for _, item := range items {
			if item.User != "root" || !item.OK {
				t.Fatalf("%s precondition = %+v, want User root OK", kind, item)
			}
		}
	}
	if writable := preconditionsOfKind(preview.Preconditions, "writable"); writable[0].Target != filePath {
		t.Fatalf("writable = %+v", writable)
	}
}

func TestFinishPrivilegedFileWriteNewRootFile(t *testing.T) {
	const filePath = "/etc/nginx/conf.d/new.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		preconditionEntry("write_path", filePath, "root", target.Result{Stdout: []byte(filePath + "\n")}),
		preconditionEntry("write_identity", filePath, "root", target.Result{Stdout: []byte(target.WriteIdentityMissing + "\n")}),
		preconditionEntry("file", filePath, "root", target.Result{ExitCode: 1, Stderr: []byte("stat: cannot stat '" + filePath + "': No such file or directory\n")}),
		preconditionEntry("dir", "/etc/nginx/conf.d", "root", target.Result{Stdout: []byte("directory\n")}),
		preconditionEntry("writable", filePath, "root", target.Result{Stdout: []byte("writable\n")}),
	}, defaultLimits())
	draft := tp.planner.StartDraft("new root file")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"server {}\n","sudo":true}}]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if !preview.NewFile || preview.Backup != "" || len(preview.Backups) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.Rollback != "remove created file "+filePath {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	if !strings.Contains(preview.Diff, "+server {}") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	for _, kind := range []string{"file", "dir", "writable", "write_path", "write_identity"} {
		for _, item := range preconditionsOfKind(preview.Preconditions, kind) {
			if item.User != "root" || !item.OK {
				t.Fatalf("%s precondition = %+v", kind, item)
			}
		}
	}
}

func TestPrivilegedFileWriteSudoUnavailableAndForbidden(t *testing.T) {
	t.Run("writable sudo error", func(t *testing.T) {
		const filePath = "/etc/nginx/conf.d/site.conf"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			preconditionEntry("writable", filePath, "root", target.Result{
				ExitCode: 1, Stderr: []byte("sudo: a password is required\n"),
			}),
		}, defaultLimits())
		draft := tp.planner.StartDraft("")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x\n","sudo":true}}]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("err = %v, want precondition_failed", err)
		}
		if _, ok := errors.AsType[*PreconditionError](err); !ok {
			t.Fatalf("err = %T, want *PreconditionError", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})

	t.Run("stat sudo error at finish", func(t *testing.T) {
		const filePath = "/etc/nginx/conf.d/site.conf"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			preconditionEntry("write_path", filePath, "root", target.Result{Stdout: []byte(filePath + "\n")}),
			preconditionEntry("write_identity", filePath, "root", target.Result{Stdout: []byte("present:regular file:1:101:1\n")}),
			preconditionEntry("writable", filePath, "root", target.Result{Stdout: []byte("writable\n")}),
			preconditionEntry("file", filePath, "root", target.Result{
				ExitCode: 1, Stderr: []byte("sudo: a password is required\n"),
			}),
		}, defaultLimits())
		draft := tp.planner.StartDraft("")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x\n","sudo":true}}]}`); err != nil {
			t.Fatal(err)
		}
		_, err := finishPlan(t, tp, &draft, nil)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("err = %v, want precondition_failed", err)
		}
	})

	t.Run("forbidden paths with sudo", func(t *testing.T) {
		for _, path := range []string{"/etc/sudoers", "/etc/shadow", "/home/ops/.ssh/authorized_keys"} {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("")
			_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+path+`","content":"x","sudo":true}}]}`)
			if err == nil || !strings.HasPrefix(err.Error(), "forbidden_action:") {
				t.Fatalf("%s err = %v, want forbidden_action", path, err)
			}
			if calls := tp.stub.Calls(); len(calls) != 0 {
				t.Fatalf("%s touched target before refusal: %+v", path, calls)
			}
			if len(draft.Actions) != 0 {
				t.Fatalf("%s draft changed: %+v", path, draft)
			}
		}
	})

	t.Run("without sudo rejected", func(t *testing.T) {
		const filePath = "/etc/nginx/conf.d/site.conf"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			preconditionEntry("writable", filePath, "", target.Result{Stdout: []byte("not-writable\n")}),
		}, defaultLimits())
		draft := tp.planner.StartDraft("")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x\n"}}]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("err = %v, want precondition_failed", err)
		}
	})
}
