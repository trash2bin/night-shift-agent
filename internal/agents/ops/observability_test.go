// observability_test.go: события шагов в slog/потоке, замок окна изменения и неизменная схема журнала.
package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestControlToolStepsVisibleInEventsAndLog(t *testing.T) {
	h := newHarness(t, target.ScriptedEntry{
		Argv: []string{"touch", "/tmp/x"},
		Result: target.Result{
			Stdout: []byte("exec-out\n"), Stderr: []byte("exec-err\n"),
		},
	})
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
	approveTask(t, h, task, false)
	if _, err := h.call(t, "execute_plan_action", `{"plan_id":"7-1","index":1}`); err != nil {
		t.Fatal(err)
	}
	if err := h.toolbox.ReleaseLock(); err != nil {
		t.Fatal(err)
	}
	events := h.events.snapshot()
	started := map[string]bool{}
	finished := map[string]bool{}
	phases := map[string]bool{}
	for _, ev := range events {
		if ev.Kind == "command" && ev.Status == "ok" && (ev.Command == "" || ev.ExitCode == nil) {
			t.Fatalf("command event without command/exit_code: %+v", ev)
		}
		if ev.Kind == "command" && ev.Phase == "executed" &&
			(ev.Stdout != "exec-out\n" || ev.Stderr != "exec-err\n") {
			t.Fatalf("command event without stdout/stderr: %+v", ev)
		}
		if ev.Kind == "tool" && ev.Phase == "started" {
			started[ev.Tool] = true
		}
		if ev.Kind == "tool" && ev.Phase == "finished" {
			finished[ev.Tool] = true
		}
		if ev.Phase != "" {
			phases[ev.Phase] = true
		}
		if ev.Tool == "execute_plan_action" && ev.ExecutionsLimit != 0 {
			if ev.ExecutionsUsed != 1 || ev.ExecutionsLimit != 1 {
				t.Fatalf("execution counter event = %+v", ev)
			}
		}
	}
	for _, name := range []string{"start_plan", "add_actions", "finish_plan", "execute_plan_action"} {
		if !started[name] || !finished[name] {
			t.Errorf("tool %s steps missing: started=%v finished=%v events=%+v", name, started, finished, events)
		}
	}
	for _, phase := range []string{"lock_acquired", "lock_released"} {
		if !phases[phase] {
			t.Errorf("event phase %s missing: %+v", phase, events)
		}
	}
	logText := h.logBuf.String()
	for _, marker := range []string{
		"start_plan", "add_actions", "finish_plan", "execute_plan_action",
		"change lock acquired", "change lock released",
	} {
		if !strings.Contains(logText, marker) {
			t.Errorf("slog has no marker %q:\n%s", marker, logText)
		}
	}
	assertJournalSchemaUnchanged(t, h.journalPath)
}

func TestChangeLockWaitVisible(t *testing.T) {
	h := newHarness(t, target.ScriptedEntry{Argv: []string{"touch", "/tmp/x"}, Result: target.Result{}})
	task := preparePlan(t, h, `[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]`)
	approveTask(t, h, task, false)
	if err := h.lock.Acquire(context.Background(), "target", "8"); err != nil {
		t.Fatal(err)
	}
	provider := h.provider(t)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := provider.Execute(ctx, "execute_plan_action", json.RawMessage(`{"plan_id":"7-1","index":1}`))
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	waited := false
	logged := false
	for time.Now().Before(deadline) {
		for _, ev := range h.events.snapshot() {
			if ev.Phase == "lock_wait" {
				waited = true
			}
		}
		// Ждём не только событие ops-тула, но и лог исполнителя: только после него
		// ExecuteAction действительно стоит в Acquire, иначе освобождение замка
		// гоняет тест с логом «change lock wait».
		logged = strings.Contains(h.logBuf.String(), "change lock wait")
		if waited && logged {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !waited {
		t.Fatal("lock wait event not emitted")
	}
	if !logged {
		t.Fatal("executor did not log change lock wait before release")
	}
	if err := h.lock.Release("target", "8"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("execute after lock release = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("execute did not finish after lock release")
	}
	if !strings.Contains(h.logBuf.String(), "change lock wait") {
		t.Fatalf("slog has no change lock wait: %s", h.logBuf.String())
	}
	if err := h.toolbox.ReleaseLock(); err != nil {
		t.Fatal(err)
	}
}

func assertJournalSchemaUnchanged(t *testing.T, path string) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	allowed := map[string]bool{
		"ts": true, "task": true, "actor": true, "type": true, "content": true,
		"text": true, "preflight": true,
		"exit_code": true, "output": true, "output_file": true,
	}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var raw map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		for key := range raw {
			if !allowed[key] {
				t.Fatalf("journal schema extended with key %q: %s", key, scanner.Text())
			}
		}
		var ev journal.Event
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if !ev.Type.Valid() || ev.Type == "tool" {
			t.Fatalf("journal event type = %q", ev.Type)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestPoolResetAndVerifyRestartEvents(t *testing.T) {
	sink := &eventCapture{}
	logger := slog.New(slog.NewTextHandler(&strings.Builder{}, nil))
	EmitPoolReset(sink, logger, "7", true)
	EmitVerifyRestart(sink, logger, "7", "llm_error")
	events := sink.snapshot()
	if len(events) != 2 {
		t.Fatalf("external events = %+v", events)
	}
	if events[0].Phase != "pool_reset" || !strings.Contains(events[0].Detail, "true") {
		t.Fatalf("pool reset event = %+v", events[0])
	}
	if events[1].Phase != "verify_restart" || events[1].Detail != "llm_error" {
		t.Fatalf("verify restart event = %+v", events[1])
	}
}
