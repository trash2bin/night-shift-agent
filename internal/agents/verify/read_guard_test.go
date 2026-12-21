// read_guard_test.go: verify-тулы не обходят sensitive_reads через алиасы и procfs.
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func readlinkEntry(path, resolved string) target.ScriptedEntry {
	return target.ScriptedEntry{
		Argv:   []string{"readlink", "-f", "--", path},
		Result: target.Result{Stdout: []byte(resolved + "\n")},
	}
}

func sudoReadlinkEntry(user, path, resolved string) target.ScriptedEntry {
	return target.ScriptedEntry{
		Argv:   []string{"sudo", "-n", "-u", user, "readlink", "-f", "--", path},
		Result: target.Result{Stdout: []byte(resolved + "\n")},
	}
}

func statEntry(path, line string) target.ScriptedEntry {
	return target.ScriptedEntry{
		Argv:   []string{"stat", "-L", "-c", "%F %h %d %i", "--", path},
		Result: target.Result{Stdout: []byte(line + "\n")},
	}
}

func verifyBash(t *testing.T, h *verifyHarness, command string) error {
	t.Helper()
	data, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.call(t, "bash", string(data))
	return err
}

func TestVerifyBashCanonicalReadRefusesAliasesAndRedirects(t *testing.T) {
	cases := []struct {
		name      string
		command   string
		entries   []target.ScriptedEntry
		preflight []string
		wantErr   string
	}{
		{
			name: "symlink alias", command: "cat /tmp/alias",
			entries:   []target.ScriptedEntry{readlinkEntry("/tmp/alias", "/etc/shadow")},
			preflight: []string{"readlink", "-f", "--", "/tmp/alias"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "proc self root", command: "cat /proc/self/root/etc/shadow",
			entries:   []target.ScriptedEntry{readlinkEntry("/proc/self/root/etc/shadow", "/etc/shadow")},
			preflight: []string{"readlink", "-f", "--", "/proc/self/root/etc/shadow"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "proc pid root sudo", command: "sudo -n cat /proc/1/root/etc/shadow",
			entries: []target.ScriptedEntry{
				sudoReadlinkEntry("root", "/proc/1/root/etc/shadow", "/etc/shadow"),
			},
			preflight: []string{"sudo", "-n", "-u", "root", "readlink", "-f", "--", "/proc/1/root/etc/shadow"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "read redirect", command: "cat < /proc/self/root/etc/shadow",
			entries:   []target.ScriptedEntry{readlinkEntry("/proc/self/root/etc/shadow", "/etc/shadow")},
			preflight: []string{"readlink", "-f", "--", "/proc/self/root/etc/shadow"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newVerifyHarness(t, domain.Task{}, tc.entries...)
			err := verifyBash(t, h, tc.command)
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("verify bash %q error = %v, want %q", tc.command, err, tc.wantErr)
			}
			calls := h.scripted.Calls()
			if len(calls) != 1 || target.CommandLine(calls[0].Argv) != target.CommandLine(tc.preflight) {
				t.Fatalf("target calls = %+v, want only preflight %v", calls, tc.preflight)
			}
			events := h.journalEvents(t)
			if len(events) != 1 {
				t.Fatalf("journal events = %+v, want one preflight", events)
			}
			ev := events[0]
			if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorVerify ||
				ev.Content != target.CommandLine(tc.preflight) || ev.ExitCode == nil || *ev.ExitCode != 0 ||
				!ev.Preflight {
				t.Fatalf("preflight event = %+v", ev)
			}
		})
	}
}

func TestVerifyBashHardlinkForbidAndSingleLink(t *testing.T) {
	t.Run("multi link refused", func(t *testing.T) {
		const path = "/tmp/hardlink"
		h := newVerifyHarness(t, domain.Task{},
			readlinkEntry(path, path),
			statEntry(path, "regular file 2 1 4242"),
		)
		err := verifyBash(t, h, "cat "+path)
		const want = "command requires a plan: sensitive-read-hardlink: " + path
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(h.scripted.Calls()) != 2 {
			t.Fatalf("target calls = %+v", h.scripted.Calls())
		}
		events := h.journalEvents(t)
		if len(events) != 2 {
			t.Fatalf("journal events = %+v", events)
		}
		for _, ev := range events {
			if ev.Actor != journal.ActorVerify || ev.ExitCode == nil || *ev.ExitCode != 0 {
				t.Fatalf("preflight event = %+v", ev)
			}
		}
	})

	t.Run("forbid alias", func(t *testing.T) {
		h := newVerifyHarness(t, domain.Task{}, readlinkEntry("/tmp/alias", "/etc/shadow"))
		h.toolbox.classifier = shadowForbidClassifier{}
		err := verifyBash(t, h, "cat /tmp/alias")
		const want = "command is forbidden by rule sensitive-read-system-forbid: /etc/shadow"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(h.scripted.Calls()) != 1 {
			t.Fatalf("calls = %+v, want readlink preflight", h.scripted.Calls())
		}
		events := h.journalEvents(t)
		if len(events) != 1 || events[0].Actor != journal.ActorVerify ||
			events[0].Content != "readlink -f -- /tmp/alias" {
			t.Fatalf("journal = %+v", events)
		}
	})

	t.Run("single link executes", func(t *testing.T) {
		const path = "/tmp/safe"
		h := newVerifyHarness(t, domain.Task{},
			readlinkEntry(path, path),
			statEntry(path, "regular file 1 1 4242"),
			shellEntry("cat "+path, target.Result{Stdout: []byte("ok\n")}),
		)
		if err := verifyBash(t, h, "cat "+path); err != nil {
			t.Fatalf("verify bash error = %v", err)
		}
		var contents []string
		for _, ev := range h.journalEvents(t) {
			if ev.Type == journal.TypeCommand {
				contents = append(contents, ev.Content)
				if ev.Actor != journal.ActorVerify || ev.ExitCode == nil {
					t.Fatalf("command event = %+v", ev)
				}
			}
		}
		want := []string{
			target.CommandLine([]string{"readlink", "-f", "--", path}),
			target.CommandLine([]string{"stat", "-L", "-c", "%F %h %d %i", "--", path}),
			"cat " + path,
		}
		if strings.Join(contents, "\n") != strings.Join(want, "\n") {
			t.Fatalf("journal commands = %v, want %v", contents, want)
		}
	})

	t.Run("readlink failure fails closed", func(t *testing.T) {
		h := newVerifyHarness(t, domain.Task{}, target.ScriptedEntry{
			Argv:   []string{"readlink", "-f", "--", "/tmp/alias"},
			Result: target.Result{ExitCode: 1, Stderr: []byte("permission denied\n")},
		})
		err := verifyBash(t, h, "cat /tmp/alias")
		const want = "command requires a plan: sensitive-read-unresolved: resolve read path /tmp/alias"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		events := h.journalEvents(t)
		if len(events) != 1 || events[0].ExitCode == nil || *events[0].ExitCode != 1 {
			t.Fatalf("journal = %+v", events)
		}
	})
}

func TestVerifyTargetReadBridgeUsesCanonicalAliasGuard(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{},
		readlinkEntry("/tmp/alias", "/etc/shadow"),
	)
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		_, err := req.TargetRead(ctx, "cat /tmp/alias")
		if err == nil || err.Error() != "command requires a plan: sensitive-read-system: /etc/shadow" {
			return sandbox.Result{}, errors.New("target_read alias error = " + fmt.Sprint(err))
		}
		return sandbox.Result{}, nil
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	calls := h.scripted.Calls()
	if len(calls) != 1 || target.CommandLine(calls[0].Argv) != "readlink -f -- /tmp/alias" {
		t.Fatalf("target calls = %+v, want only readlink preflight", calls)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].Actor != journal.ActorVerify ||
		events[0].Content != "readlink -f -- /tmp/alias" || events[0].ExitCode == nil {
		t.Fatalf("journal = %+v", events)
	}
}

type shadowForbidClassifier struct{ defaultClassifier }

func (shadowForbidClassifier) SensitiveReadPath(raw string) gate.Result {
	if raw == "/etc/shadow" {
		return gate.Result{Class: gate.Forbidden, Rule: "sensitive-read-system-forbid", Cause: raw}
	}
	return gate.SensitiveReadPath(raw)
}

func TestVerifyBashRefusesRecursiveGrepWithoutTarget(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	for _, command := range []string{
		"grep -R . /home/ops",
		"grep -r error /home/ops",
		"grep --recursive error /home/ops",
		"grep -d recurse error /home/ops",
	} {
		err := verifyBash(t, h, command)
		if err == nil || !strings.HasPrefix(err.Error(), "command requires a plan:") {
			t.Fatalf("verify bash %q error = %v, want refusal", command, err)
		}
	}
	if calls := h.scripted.Calls(); len(calls) != 0 {
		t.Fatalf("recursive grep reached target: %+v", calls)
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("recursive grep journaled: %+v", events)
	}
}
