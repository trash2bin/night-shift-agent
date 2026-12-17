// writer_test.go: проверка записи строк, параллельной дописки и чтения с хвостом.
package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestWriterAppendSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	cmd := NewCommandEvent("7", ActorOps, "systemctl status nginx", 3, "ok", "/var/lib/agent/outputs/7/1.out")
	cmd.Ts = time.Date(2026, 12, 10, 15, 0, 0, 987654321, time.FixedZone("MSK", 3*3600))
	if err := w.Append(cmd); err != nil {
		t.Fatal(err)
	}

	task := NewTaskEvent("7", domain.StateInvestigating)
	task.Ts = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := w.Append(task); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d:\n%s", len(lines), data)
	}
	wantCmd := `{"ts":"2026-12-10T12:00:00Z","task":"7","actor":"ops","type":"command","content":"systemctl status nginx","exit_code":3,"output":"ok","output_file":"/var/lib/agent/outputs/7/1.out"}`
	if lines[0] != wantCmd {
		t.Errorf("command line\n got: %s\nwant: %s", lines[0], wantCmd)
	}
	wantTask := `{"ts":"2026-12-10T12:00:00Z","task":"7","actor":"system","type":"task","content":"state=investigating"}`
	if lines[1] != wantTask {
		t.Errorf("task line\n got: %s\nwant: %s", lines[1], wantTask)
	}

	events, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Content != "systemctl status nginx" || *events[0].ExitCode != 3 {
		t.Fatalf("read events = %+v", events)
	}
	if events[1].Type != TypeTask || events[1].ExitCode != nil {
		t.Fatalf("read task event = %+v", events[1])
	}
}

func TestWriterParallelAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	const n = 64
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ev := NewCommandEvent("7", ActorOps, "echo "+string(rune('a'+i%26)), i, "", "")
			ev.Ts = fixedTs()
			if err := w.Append(ev); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rawLines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(rawLines) != n {
		t.Fatalf("expected %d lines, got %d", n, len(rawLines))
	}
	for i, line := range rawLines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("line %d is not valid JSON: %s", i+1, line)
		}
	}
	events, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != n {
		t.Fatalf("read %d events, want %d", len(events), n)
	}
}

func TestReadIgnoresIncompleteTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := NewTaskEvent("7", domain.StateInvestigating)
	ev.Ts = fixedTs()
	if err := w.Append(ev); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"ts":"2026-12-10T12:00:00Z","task":"7","actor":"sys`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	events, err := Read(path)
	if err != nil {
		t.Fatalf("read with incomplete tail: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 complete event, got %d", len(events))
	}
}

func TestReadRejectsCorruptMiddleLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	content := "not json\n" + `{"ts":"2026-12-10T12:00:00Z","task":"7","actor":"system","type":"task","content":"state=done"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("expected error for corrupt middle line")
	}
}

func TestWriterNeverRewritesExistingJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	existing := `{"ts":"2026-12-09T10:00:00Z","task":"6","actor":"system","type":"result","content":"{\"state\":\"done\"}"}` + "\n"
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := NewTaskEvent("7", domain.StateInvestigating)
	ev.Ts = fixedTs()
	if err := w.Append(ev); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), existing) {
		t.Fatalf("existing journal content was changed:\n%s", data)
	}
	events, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
}

func TestWriterRejectsInvalidAndClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Append(Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeTask, Content: "x"}); err == nil {
		t.Fatal("expected validation error")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	ev := NewTaskEvent("7", domain.StateInvestigating)
	ev.Ts = fixedTs()
	if err := w.Append(ev); err == nil {
		t.Fatal("expected error on closed writer")
	}
}
