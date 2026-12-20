// script_test.go: run_script (лимиты, схема, песочница, мост target_read) и remember.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestRunScriptLineLimitAndSchema(t *testing.T) {
	limits := defaultLimits()
	limits.ScriptMaxLines = 2
	h := newHarnessWith(t, harnessOptions{limits: &limits})
	_, err := h.call(t, "run_script", `{"script":"a\nb\nc"}`)
	if err == nil || !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("line limit error = %v", err)
	}
	if len(h.sandbox.requests()) != 0 {
		t.Fatal("sandbox ran script above line limit")
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)","extra":1}`); err == nil {
		t.Fatal("extra field accepted")
	}
	if _, err := h.call(t, "remember", `{"note":"x","scope":"nowhere"}`); err == nil {
		t.Fatal("invalid scope accepted")
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)","timeout_ms":0}`); err == nil {
		t.Fatal("zero timeout accepted")
	}
}

func TestRunScriptOutputCapTimeoutAndSandboxError(t *testing.T) {
	limits := defaultLimits()
	limits.ScriptOutputCap = 5
	h := newHarnessWith(t, harnessOptions{limits: &limits})
	h.sandbox.result = sandbox.Result{Stdout: []byte("0123456789"), Stderr: []byte("err")}
	out, err := h.call(t, "run_script", `{"script":"print(1)","stdin":"in"}`)
	if err != nil {
		t.Fatal(err)
	}
	var res RunScriptOutput
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "01234" || res.Stderr != "err" || !res.Truncated || res.ExitCode != 0 {
		t.Fatalf("script output = %+v", res)
	}
	requests := h.sandbox.requests()
	if len(requests) != 1 || string(requests[0].Stdin) != "in" || requests[0].OutputCap != 5 {
		t.Fatalf("sandbox requests = %+v", requests)
	}

	if _, err := h.call(t, "run_script", `{"script":"print(1)","timeout_ms":400000}`); err != nil {
		t.Fatalf("run_script timeout above command_timeout_max rejected: %v", err)
	}
	h.sandbox.result = sandbox.Result{TimedOut: true, Stdout: []byte("part")}
	out, err = h.call(t, "run_script", `{"script":"print(1)","timeout_ms":10}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 124 || res.Stdout != "part" {
		t.Fatalf("timeout script result = %+v", res)
	}

	h.sandbox.err = errors.New("landlock unavailable")
	_, err = h.call(t, "run_script", `{"script":"print(1)"}`)
	if err == nil || !strings.Contains(err.Error(), "landlock unavailable") {
		t.Fatalf("sandbox error = %v", err)
	}
	if h.countEvents(t, "command") != 0 {
		t.Fatal("run_script wrote a command journal event")
	}
}

func TestRunScriptTargetReadBridge(t *testing.T) {
	h := newHarness(t, shellEntry("systemctl status nginx", target.Result{Stdout: []byte("active\n")}))
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		read, err := req.TargetRead(ctx, "systemctl status nginx")
		if err != nil {
			return sandbox.Result{}, err
		}
		if _, err := req.TargetRead(ctx, "echo ok; unknown-tool --flag"); err == nil ||
			err.Error() != "command requires a plan: unknown-command: unknown-tool --flag" {
			return sandbox.Result{}, errors.New("mutating target_read was not rejected with cause: " + fmt.Sprint(err))
		}
		if _, err := req.TargetRead(ctx, "ls -la /etc && rm -rf /var/lib/postgresql"); err == nil ||
			err.Error() != "command is forbidden by rule forbidden-rm: rm -rf /var/lib/postgresql" {
			return sandbox.Result{}, errors.New("forbidden target_read was not rejected with cause: " + fmt.Sprint(err))
		}
		return sandbox.Result{Stdout: read.Stdout}, nil
	}
	out, err := h.call(t, "run_script", `{"script":"print(1)"}`)
	if err != nil {
		t.Fatal(err)
	}
	var res RunScriptOutput
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "active\n" {
		t.Fatalf("script stdout = %q", res.Stdout)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].Type != "command" || events[0].Actor != "ops" ||
		events[0].Content != "systemctl status nginx" {
		t.Fatalf("journal after bridge = %+v", events)
	}
	if len(h.scripted.Calls()) != 1 {
		t.Fatalf("target calls = %d, want 1", len(h.scripted.Calls()))
	}
}

func TestRememberScopesAndPromptVisibility(t *testing.T) {
	h := newHarness(t)
	out, err := h.call(t, "remember", `{"note":"nginx logs are in /var/log/nginx"}`)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"stored":true}` {
		t.Fatalf("remember output = %s", out)
	}
	if _, err := h.call(t, "remember", `{"note":"global fact","scope":"global"}`); err != nil {
		t.Fatal(err)
	}
	reloaded, err := memory.NewStore(filepath.Join(h.dir, "memory"), 4096, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	notes, err := reloaded.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !containsNote(notes, "nginx logs are in /var/log/nginx") || !containsNote(notes, "global fact") {
		t.Fatalf("notes for target = %+v", notes)
	}
	otherNotes, err := reloaded.Notes("other-host", 10)
	if err != nil {
		t.Fatal(err)
	}
	if containsNote(otherNotes, "nginx logs are in /var/log/nginx") || !containsNote(otherNotes, "global fact") {
		t.Fatalf("notes for other host = %+v", otherNotes)
	}
	prompt := LoadSystemPrompt(reloaded, "target", 40, false, slog.Default())
	if !strings.Contains(prompt, "nginx logs are in /var/log/nginx") || !strings.Contains(prompt, "global fact") {
		t.Fatalf("prompt does not include notes: %s", prompt)
	}
	otherPrompt := LoadSystemPrompt(reloaded, "other-host", 40, false, slog.Default())
	if strings.Contains(otherPrompt, "nginx logs are in /var/log/nginx") || !strings.Contains(otherPrompt, "global fact") {
		t.Fatalf("other-host prompt notes are wrong: %s", otherPrompt)
	}
}

func containsNote(notes []memory.Note, text string) bool {
	for _, note := range notes {
		if note.Text == text {
			return true
		}
	}
	return false
}

func TestRunScriptTargetReadRefusesSensitiveRead(t *testing.T) {
	h := newHarness(t)
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		if _, err := req.TargetRead(ctx, "cat .env"); err == nil ||
			err.Error() != "command requires a plan: sensitive-read-env: .env" {
			return sandbox.Result{}, errors.New("sensitive target_read was not rejected: " + fmt.Sprint(err))
		}
		if _, err := req.TargetRead(ctx, "sudo -n cat /etc/example/service.env"); err == nil ||
			err.Error() != "command requires a plan: sensitive-read-env: /etc/example/service.env" {
			return sandbox.Result{}, errors.New("sudo sensitive target_read was not rejected: " + fmt.Sprint(err))
		}
		return sandbox.Result{}, nil
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("refused target_read logged: %+v", events)
	}
	if calls := h.scripted.Calls(); len(calls) != 0 {
		t.Fatalf("refused target_read reached target: %+v", calls)
	}
}
