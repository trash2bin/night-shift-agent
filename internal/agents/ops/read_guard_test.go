// read_guard_test.go: отказы read-only тулов на симлинк-, procfs- и hardlink-алиасах.
package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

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

func bashCommand(t *testing.T, h *testHarness, command string) error {
	t.Helper()
	_, err := h.call(t, "bash", `{"command":`+jsonQuote(command)+`}`)
	return err
}

func TestBashCanonicalReadRefusesAliasesProcfsAndRedirects(t *testing.T) {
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
			name: "proc self cwd", command: "cat /proc/self/cwd/alias",
			entries:   []target.ScriptedEntry{readlinkEntry("/proc/self/cwd/alias", "/etc/shadow")},
			preflight: []string{"readlink", "-f", "--", "/proc/self/cwd/alias"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "sudo user", command: "sudo -n -u app cat /tmp/alias",
			entries:   []target.ScriptedEntry{sudoReadlinkEntry("app", "/tmp/alias", "/etc/shadow")},
			preflight: []string{"sudo", "-n", "-u", "app", "readlink", "-f", "--", "/tmp/alias"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "sudo chdir", command: "sudo -n -D /tmp cat alias",
			entries:   []target.ScriptedEntry{sudoReadlinkEntry("root", "/tmp/alias", "/etc/shadow")},
			preflight: []string{"sudo", "-n", "-u", "root", "readlink", "-f", "--", "/tmp/alias"},
			wantErr:   "command requires a plan: sensitive-read-system: /etc/shadow",
		},
		{
			name: "absolute dotdot", command: "cat /tmp/sub/../alias",
			entries:   []target.ScriptedEntry{readlinkEntry("/tmp/alias", "/etc/shadow")},
			preflight: []string{"readlink", "-f", "--", "/tmp/alias"},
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
			h := newHarness(t, tc.entries...)
			err := bashCommand(t, h, tc.command)
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("bash %q error = %v, want %q", tc.command, err, tc.wantErr)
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
			if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps ||
				ev.Content != target.CommandLine(tc.preflight) || ev.ExitCode == nil || *ev.ExitCode != 0 ||
				!ev.Preflight {
				t.Fatalf("preflight event = %+v", ev)
			}
		})
	}
}

func TestBashRefusesHardlinkAliasAndAllowsSingleLink(t *testing.T) {
	t.Run("multi link refused", func(t *testing.T) {
		const path = "/tmp/hardlink"
		h := newHarness(t,
			readlinkEntry(path, path),
			statEntry(path, "regular file 2 1 4242"),
		)
		err := bashCommand(t, h, "cat "+path)
		const want = "command requires a plan: sensitive-read-hardlink: " + path
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		calls := h.scripted.Calls()
		if len(calls) != 2 {
			t.Fatalf("target calls = %+v, want readlink and stat only", calls)
		}
		events := h.journalEvents(t)
		if len(events) != 2 {
			t.Fatalf("journal events = %+v, want two preflights", events)
		}
		wantContents := []string{
			target.CommandLine([]string{"readlink", "-f", "--", path}),
			target.CommandLine([]string{"stat", "-L", "-c", "%F %h %d %i", "--", path}),
		}
		for i, ev := range events {
			if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps ||
				ev.Content != wantContents[i] || ev.ExitCode == nil || *ev.ExitCode != 0 {
				t.Fatalf("preflight %d = %+v", i, ev)
			}
		}
	})

	t.Run("single link executes", func(t *testing.T) {
		const path = "/tmp/safe"
		h := newHarness(t,
			readlinkEntry(path, path),
			statEntry(path, "regular file 1 1 4242"),
			shellEntry("cat "+path, target.Result{Stdout: []byte("ok\n")}),
		)
		if err := bashCommand(t, h, "cat "+path); err != nil {
			t.Fatalf("bash error = %v", err)
		}
		var contents []string
		for _, ev := range h.journalEvents(t) {
			if ev.Type == journal.TypeCommand {
				contents = append(contents, ev.Content)
				if ev.Actor != journal.ActorOps || ev.ExitCode == nil {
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
		calls := h.scripted.Calls()
		if len(calls) != 3 || target.CommandLine(calls[2].Argv) != target.CommandLine(target.ShellCommand("cat "+path).Argv) {
			t.Fatalf("target calls = %+v", calls)
		}
	})
}

func TestBashReadGuardForbidModeAndResolveFailure(t *testing.T) {
	t.Run("forbid policy", func(t *testing.T) {
		h := newHarness(t, readlinkEntry("/tmp/alias", "/etc/shadow"))
		policyPath := writeForbidSensitivePolicy(t, h.dir)
		reloader, _, err := gate.NewReloader(policyPath, "")
		if err != nil {
			t.Fatal(err)
		}
		h.toolbox.classifier = reloader
		err = bashCommand(t, h, "cat /tmp/alias")
		const want = "command is forbidden by rule sensitive-read-system-forbid: /etc/shadow"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if calls := h.scripted.Calls(); len(calls) != 1 {
			t.Fatalf("calls = %+v, want readlink preflight", calls)
		}
		events := h.journalEvents(t)
		if len(events) != 1 || events[0].Content != "readlink -f -- /tmp/alias" || events[0].Actor != journal.ActorOps {
			t.Fatalf("journal = %+v", events)
		}
	})

	t.Run("readlink failure fails closed", func(t *testing.T) {
		entry := target.ScriptedEntry{
			Argv:   []string{"readlink", "-f", "--", "/tmp/alias"},
			Result: target.Result{ExitCode: 1, Stderr: []byte("permission denied\n")},
		}
		h := newHarness(t, entry)
		err := bashCommand(t, h, "cat /tmp/alias")
		const want = "command requires a plan: sensitive-read-unresolved: resolve read path /tmp/alias"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		events := h.journalEvents(t)
		if len(events) != 1 || events[0].ExitCode == nil || *events[0].ExitCode != 1 {
			t.Fatalf("journal = %+v, want failed preflight exit 1", events)
		}
		if len(h.scripted.Calls()) != 1 {
			t.Fatalf("original command reached target: %+v", h.scripted.Calls())
		}
	})

	t.Run("relative alias resolves cwd preflight", func(t *testing.T) {
		const alias = "/home/ops/alias"
		h := newHarness(t,
			target.ScriptedEntry{Argv: []string{"pwd"}, Result: target.Result{Stdout: []byte("/home/ops\n")}},
			readlinkEntry(alias, "/etc/shadow"),
		)
		err := bashCommand(t, h, "cat alias")
		const want = "command requires a plan: sensitive-read-system: /etc/shadow"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		calls := h.scripted.Calls()
		if len(calls) != 2 || target.CommandLine(calls[0].Argv) != "pwd" ||
			target.CommandLine(calls[1].Argv) != "readlink -f -- "+alias {
			t.Fatalf("target calls = %+v", calls)
		}
		events := h.journalEvents(t)
		if len(events) != 2 || events[0].Content != "pwd" || events[1].Content != "readlink -f -- "+alias {
			t.Fatalf("journal = %+v", events)
		}
	})

	t.Run("pwd failure fails closed", func(t *testing.T) {
		h := newHarness(t, target.ScriptedEntry{
			Argv:   []string{"pwd"},
			Result: target.Result{ExitCode: 1, Stderr: []byte("boom\n")},
		})
		err := bashCommand(t, h, "cat alias")
		const want = "command requires a plan: sensitive-read-unresolved: resolve target cwd"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(h.scripted.Calls()) != 1 || len(h.journalEvents(t)) != 1 {
			t.Fatalf("calls=%+v events=%+v", h.scripted.Calls(), h.journalEvents(t))
		}
	})

	t.Run("dynamic path refused without target", func(t *testing.T) {
		h := newHarness(t)
		err := bashCommand(t, h, "cat /tmp/$FILE")
		if err == nil || !strings.HasPrefix(err.Error(), "command requires a plan: sensitive-read-dynamic:") {
			t.Fatalf("error = %v", err)
		}
		if len(h.scripted.Calls()) != 0 || len(h.journalEvents(t)) != 0 {
			t.Fatalf("dynamic read touched target: calls=%+v events=%+v", h.scripted.Calls(), h.journalEvents(t))
		}
	})
}

func TestTargetReadBridgeUsesCanonicalAliasGuard(t *testing.T) {
	h := newHarness(t,
		readlinkEntry("/tmp/alias", "/etc/shadow"),
		readlinkEntry("/proc/self/root/etc/shadow", "/etc/shadow"),
	)
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		_, err := req.TargetRead(ctx, "cat /tmp/alias")
		if err == nil || err.Error() != "command requires a plan: sensitive-read-system: /etc/shadow" {
			return sandbox.Result{}, errors.New("target_read alias error = " + fmt.Sprint(err))
		}
		_, err = req.TargetRead(ctx, "cat < /proc/self/root/etc/shadow")
		if err == nil || err.Error() != "command requires a plan: sensitive-read-system: /etc/shadow" {
			return sandbox.Result{}, errors.New("target_read redirect error = " + fmt.Sprint(err))
		}
		return sandbox.Result{}, nil
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	calls := h.scripted.Calls()
	if len(calls) != 2 {
		t.Fatalf("target calls = %+v, want two preflight readlinks only", calls)
	}
	for _, call := range calls {
		line := target.CommandLine(call.Argv)
		if !strings.HasPrefix(line, "readlink -f -- ") {
			t.Fatalf("non-preflight call reached target: %s", line)
		}
	}
	events := h.journalEvents(t)
	if len(events) != 2 {
		t.Fatalf("journal events = %+v, want two preflight reads", events)
	}
	for _, ev := range events {
		if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps || ev.ExitCode == nil {
			t.Fatalf("journal event = %+v", ev)
		}
		if strings.HasPrefix(ev.Content, "cat ") || strings.Contains(ev.Content, "/bin/bash") {
			t.Fatalf("original command journaled: %+v", ev)
		}
	}
}

func TestBashRefusesRecursiveGrepWithoutTarget(t *testing.T) {
	h := newHarness(t)
	for _, command := range []string{
		"grep -R . /home/ops",
		"grep -r error /home/ops",
		"grep --recursive error /home/ops",
		"grep -d recurse error /home/ops",
	} {
		err := bashCommand(t, h, command)
		if err == nil || !strings.HasPrefix(err.Error(), "command requires a plan:") {
			t.Fatalf("bash %q error = %v, want refusal", command, err)
		}
	}
	if calls := h.scripted.Calls(); len(calls) != 0 {
		t.Fatalf("recursive grep reached target: %+v", calls)
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("recursive grep journaled: %+v", events)
	}
}

func TestBashRefusesDynamicRecursiveGrepWithoutTarget(t *testing.T) {
	h := newHarness(t)
	err := bashCommand(t, h, "grep ${NIGHT_SHIFT_FLAGS:--R .} /home/ops")
	if err == nil || !strings.HasPrefix(err.Error(), "command requires a plan:") {
		t.Fatalf("dynamic recursive grep error = %v, want refusal", err)
	}
	if calls := h.scripted.Calls(); len(calls) != 0 {
		t.Fatalf("dynamic recursive grep reached target: %+v", calls)
	}
}

func TestBashRefusesCommandSubstitutionRecursiveGrepWithoutTarget(t *testing.T) {
	for _, tc := range []struct{ name, command string }{
		{name: "standalone", command: "grep $(echo -R .) /home/ops"},
		{name: "mixed_argument", command: "grep foo$(echo ' -R') /home/ops"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			err := bashCommand(t, h, tc.command)
			calls := h.scripted.Calls()
			if err == nil || !strings.HasPrefix(err.Error(), "command requires a plan:") {
				t.Fatalf("recursive grep command %q error = %v, target calls = %+v, want refusal before execution", tc.command, err, calls)
			}
			if len(calls) != 0 {
				t.Fatalf("recursive grep command %q reached target: %+v", tc.command, calls)
			}
		})
	}
}

func TestBashRefusesReadPathSwappedAfterPreflight(t *testing.T) {
	const alias = "/tmp/alias"
	const safeTarget = "/tmp/safe"
	h := newHarness(t,
		readlinkEntry(alias, safeTarget),
		statEntry(safeTarget, "regular file 1 1 4242"),
		// Model the alias changing after stat and before cat opens it.
		shellEntry("cat "+alias, target.Result{Stdout: []byte("secret\n")}),
	)

	err := bashCommand(t, h, "cat "+alias)
	if err == nil {
		t.Fatal("bash returned output from a path changed after preflight")
	}
	for _, call := range h.scripted.Calls() {
		if target.CommandLine(call.Argv) == target.CommandLine(target.ShellCommand("cat "+alias).Argv) {
			t.Fatalf("original command reached target after preflight: %+v", call)
		}
	}
}

func TestBashRefusesPrivilegedProcEnvironmentRead(t *testing.T) {
	const procPath = "/proc/123/environ"
	h := newHarness(t,
		sudoReadlinkEntry("root", procPath, procPath),
		target.ScriptedEntry{
			Argv: []string{
				"sudo", "-n", "-u", "root", "stat", "-L", "-c", "%F %h %d %i", "--", procPath,
			},
			Result: target.Result{Stdout: []byte("regular file 1 1 4242\n")},
		},
		shellEntry("sudo -n cat "+procPath, target.Result{Stdout: []byte("DB_PASSWORD=secret\n")}),
	)

	err := bashCommand(t, h, "sudo -n cat "+procPath)
	if err == nil {
		t.Fatal("bash returned a privileged process environment")
	}
	for _, call := range h.scripted.Calls() {
		if target.CommandLine(call.Argv) == target.CommandLine(target.ShellCommand("sudo -n cat "+procPath).Argv) {
			t.Fatalf("privileged proc environment read reached target: %+v", call)
		}
	}
}
