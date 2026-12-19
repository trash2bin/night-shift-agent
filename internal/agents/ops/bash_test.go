// bash_test.go: классы команд, журнал только исполненных чтений, таймауты и лимит вывода.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type deadlineReader struct {
	mu       sync.Mutex
	timeouts []time.Duration
	calls    int
	block    bool
	result   target.Result
	err      error
	lastArgv []string
}

func (r *deadlineReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	r.mu.Lock()
	r.calls++
	r.lastArgv = append([]string(nil), cmd.Argv...)
	if deadline, ok := ctx.Deadline(); ok {
		r.timeouts = append(r.timeouts, time.Until(deadline))
	}
	r.mu.Unlock()
	if r.block {
		<-ctx.Done()
	}
	return r.result, r.err
}

func TestBashReadExecutesAndJournals(t *testing.T) {
	h := newHarness(t, shellEntry("systemctl status nginx", target.Result{Stdout: []byte("active\n")}))
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	output, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out BashOutput
	if err := json.Unmarshal(output, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.Stdout != "active\n" || out.Source != "systemctl status nginx" || out.Truncated || out.TimedOut {
		t.Fatalf("output = %+v", out)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].Type != "command" || events[0].Content != "systemctl status nginx" ||
		events[0].ExitCode == nil || *events[0].ExitCode != 0 || events[0].Actor != "ops" {
		t.Fatalf("journal = %+v", events)
	}
}

func TestBashRefusesMutateAndForbiddenWithoutJournal(t *testing.T) {
	h := newHarness(t)
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"echo ok; unknown-tool --flag"}`))
	if err == nil || err.Error() != "command requires a plan: unknown-command: unknown-tool --flag" {
		t.Fatalf("mutate refusal = %v", err)
	}
	_, err = provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"ls -la /etc && rm -rf /var/lib/postgresql"}`))
	if err == nil || err.Error() != "command is forbidden by rule forbidden-rm: rm -rf /var/lib/postgresql" {
		t.Fatalf("forbidden refusal = %v", err)
	}
	if !containsAll(h.logBuf.String(), "unknown-command", "unknown-tool --flag", "forbidden-rm", "rm -rf /var/lib/postgresql") {
		t.Fatalf("slog has no refusal rule/cause: %s", h.logBuf.String())
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("journal after refusals = %+v, want empty", events)
	}
	if len(h.scripted.Calls()) != 0 {
		t.Fatalf("target called after refusals: %+v", h.scripted.Calls())
	}
	notes, err := h.mem.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, note := range notes {
		if note.Source == "code" && strings.Contains(note.Text, "forbidden-rm: rm -rf /var/lib/postgresql") &&
			strings.Contains(note.Text, "postgresql") {
			found = true
		}
	}
	if !found {
		t.Fatalf("gate refusal was not remembered as a code note: %+v", notes)
	}
}

func TestBashSchemaRejectsExtraFieldBeforeExecution(t *testing.T) {
	h := newHarness(t, shellEntry("systemctl status nginx", target.Result{}))
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx","extra":1}`)); err == nil {
		t.Fatal("extra field accepted")
	}
	if len(h.scripted.Calls()) != 0 || len(h.journalEvents(t)) != 0 {
		t.Fatal("command ran or journaled after schema rejection")
	}
}

func TestBashTimeoutBounds(t *testing.T) {
	h := newHarness(t)
	reader := &deadlineReader{result: target.Result{Stdout: []byte("ok")}}
	h.toolbox.reader = reader
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx"}`)); err != nil {
		t.Fatal(err)
	}
	reader.mu.Lock()
	defaultTimeout := reader.timeouts[0]
	reader.mu.Unlock()
	if defaultTimeout < 29*time.Second || defaultTimeout > 30*time.Second {
		t.Fatalf("default timeout = %s, want ~30s", defaultTimeout)
	}
	if _, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx","timeout_ms":500}`)); err != nil {
		t.Fatal(err)
	}
	reader.mu.Lock()
	explicitTimeout := reader.timeouts[1]
	reader.mu.Unlock()
	if explicitTimeout < 400*time.Millisecond || explicitTimeout > 500*time.Millisecond {
		t.Fatalf("explicit timeout = %s, want ~500ms", explicitTimeout)
	}
	callsBefore := reader.calls
	if _, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx","timeout_ms":300001}`)); err == nil || !containsAll(err.Error(), "300001", "300000") {
		t.Fatalf("above max error = %v", err)
	}
	if reader.calls != callsBefore {
		t.Fatal("reader called for timeout above max")
	}
	if _, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx","timeout_ms":0}`)); err == nil {
		t.Fatal("zero timeout accepted")
	}
}

func TestBashTimeoutReturnsPartialOutputAndExit124(t *testing.T) {
	h := newHarness(t)
	h.toolbox.reader = &deadlineReader{
		block:  true,
		result: target.Result{Stdout: []byte("partial output"), TimedOut: true},
	}
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	output, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx","timeout_ms":20}`))
	if err != nil {
		t.Fatal(err)
	}
	var out BashOutput
	if err := json.Unmarshal(output, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 124 || !out.TimedOut || out.Stdout != "partial output" {
		t.Fatalf("timeout output = %+v", out)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].ExitCode == nil || *events[0].ExitCode != 124 {
		t.Fatalf("journal = %+v, want exit 124", events)
	}
	if !containsAll(h.logBuf.String(), "timed out", "truncated") {
		t.Fatalf("slog has no timeout/truncation fact: %s", h.logBuf.String())
	}
}

func TestBashTransportErrorIsJournaledAs255(t *testing.T) {
	h := newHarness(t)
	h.toolbox.reader = &deadlineReader{err: errors.New("connection reset")}
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	output, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out BashOutput
	if err := json.Unmarshal(output, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 255 || out.TimedOut || !containsAll(out.Stderr, "connection reset") {
		t.Fatalf("transport output = %+v", out)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].ExitCode == nil || *events[0].ExitCode != 255 {
		t.Fatalf("journal = %+v, want exit 255", events)
	}
}

func TestBashOutputCapMarksTruncated(t *testing.T) {
	limits := defaultLimits()
	limits.ReadOutputCap = 5
	h := newHarnessWith(t, harnessOptions{limits: &limits, entries: []target.ScriptedEntry{
		shellEntry("systemctl status nginx", target.Result{Stdout: []byte("0123456789")}),
	}})
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	output, err := provider.Execute(context.Background(), "bash", json.RawMessage(`{"command":"systemctl status nginx"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out BashOutput
	if err := json.Unmarshal(output, &out); err != nil {
		t.Fatal(err)
	}
	if out.Stdout != "01234" || !out.Truncated {
		t.Fatalf("output cap result = %+v", out)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(s, part) {
			return false
		}
	}
	return true
}

func TestCapBytesKeepsUTF8Boundary(t *testing.T) {
	// "привет" = 2 bytes per Cyrillic letter; limit 3 keeps one rune, limit 4 keeps two.
	got, truncated := shared.CapBytes([]byte("привет"), 3, false)
	if !truncated || string(got) != "п" {
		t.Fatalf("shared.CapBytes(3) = %q, %v; want %q, true", string(got), truncated, "п")
	}
	got, truncated = shared.CapBytes([]byte("привет"), 4, false)
	if !truncated || string(got) != "пр" {
		t.Fatalf("shared.CapBytes(4) = %q, %v; want %q, true", string(got), truncated, "пр")
	}
	if s, tr := shared.CapString("abc", 5, false); s != "abc" || tr {
		t.Fatalf("capString short = %q, %v", s, tr)
	}
	if s, tr := shared.CapString("abcdef", 4, true); s != "abcd" || !tr {
		t.Fatalf("capString long = %q, %v", s, tr)
	}
}
