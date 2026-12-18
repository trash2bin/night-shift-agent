// record_test.go: тесты журналирования команд вызывающим слоем и обёрток Reader/Executor.
package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func newTestJournal(t *testing.T) (*journal.Writer, *journal.Outputs, string) {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	return writer, outputs, journalPath
}

func TestReaderWithoutWrapperDoesNotWriteJournal(t *testing.T) {
	_, _, journalPath := newTestJournal(t)
	stub := target.NewScripted([]target.ScriptedEntry{
		{Argv: []string{"ls"}, Result: target.Result{ExitCode: 0, Stdout: []byte("ok\n")}},
	})
	if _, err := stub.Read(context.Background(), target.Command{Argv: []string{"ls"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journalPath); err == nil {
		events, err := journal.Read(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 0 {
			t.Fatalf("adapter must not write journal, got %+v", events)
		}
	}
}

func TestJournaledReaderWritesCommandEvent(t *testing.T) {
	writer, outputs, journalPath := newTestJournal(t)
	recorder, err := NewRecorder(writer, outputs)
	if err != nil {
		t.Fatal(err)
	}
	stub := target.NewScripted([]target.ScriptedEntry{
		{Argv: []string{"ls", "-la"}, Result: target.Result{ExitCode: 0, Stdout: []byte("ok\n"), Stderr: []byte("warn\n")}},
	})
	reader := &JournaledReader{Reader: stub, Recorder: recorder, Task: "7", Actor: journal.ActorOps}
	res, err := reader.Read(context.Background(), target.Command{Argv: []string{"ls", "-la"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "ok\n" {
		t.Fatalf("result = %+v", res)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	ev := events[0]
	if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps || ev.Task != "7" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.Content != "ls -la" {
		t.Fatalf("content = %q", ev.Content)
	}
	if ev.ExitCode == nil || *ev.ExitCode != 0 {
		t.Fatalf("exit_code = %v", ev.ExitCode)
	}
	if ev.OutputFile == "" || !strings.HasSuffix(ev.OutputFile, filepath.Join("7", "1.out")) {
		t.Fatalf("output_file = %q", ev.OutputFile)
	}
	data, err := os.ReadFile(ev.OutputFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "ok\n\n--stderr--\nwarn\n"; got != want {
		t.Fatalf("output file = %q, want %q", got, want)
	}
	if !strings.Contains(ev.Output, "ok") {
		t.Fatalf("digest = %q", ev.Output)
	}
}

func TestJournaledReaderLabelsAndErrorExitCodes(t *testing.T) {
	writer, outputs, journalPath := newTestJournal(t)
	recorder, err := NewRecorder(writer, outputs)
	if err != nil {
		t.Fatal(err)
	}
	shellCmd := target.ShellCommand("journalctl -u nginx")
	stub := target.NewScripted([]target.ScriptedEntry{
		{Argv: shellCmd.Argv, Result: target.Result{ExitCode: 0}},
		{Argv: []string{"slow"}, Result: target.Result{TimedOut: true, ExitCode: 124, Stdout: []byte("partial")}},
		{Argv: []string{"down"}, Err: errors.New("ssh down")},
	})
	reader := &JournaledReader{Reader: stub, Recorder: recorder, Task: "8", Actor: journal.ActorVerify}

	if _, err := reader.ReadLabeled(context.Background(),
		shellCmd, "journalctl -u nginx"); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(context.Background(), target.Command{Argv: []string{"slow"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(context.Background(), target.Command{Argv: []string{"down"}}); err == nil {
		t.Fatal("expected transport error")
	}

	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Content != "journalctl -u nginx" {
		t.Fatalf("label content = %q", events[0].Content)
	}
	if events[0].Actor != journal.ActorVerify {
		t.Fatalf("actor = %q", events[0].Actor)
	}
	if *events[1].ExitCode != 124 {
		t.Fatalf("timeout exit = %d", *events[1].ExitCode)
	}
	if *events[2].ExitCode != 255 {
		t.Fatalf("transport exit = %d", *events[2].ExitCode)
	}
	if events[2].OutputFile == "" {
		t.Fatal("transport error must have output artifact")
	}
	if _, err := os.Stat(events[2].OutputFile); err != nil {
		t.Fatalf("transport error artifact missing: %v", err)
	}
}

func TestJournaledExecutorWritesCommandEvent(t *testing.T) {
	writer, outputs, journalPath := newTestJournal(t)
	recorder, err := NewRecorder(writer, outputs)
	if err != nil {
		t.Fatal(err)
	}
	stub := target.NewScripted([]target.ScriptedEntry{
		{Argv: []string{"systemctl", "restart", "nginx"}, Result: target.Result{ExitCode: 0}},
	})
	exec := &JournaledExecutor{Executor: stub, Recorder: recorder, Task: "7", Actor: journal.ActorOps}
	if _, err := exec.Exec(context.Background(), target.Command{Argv: []string{"systemctl", "restart", "nginx"}}); err != nil {
		t.Fatal(err)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Content != "systemctl restart nginx" ||
		events[0].ExitCode == nil || *events[0].ExitCode != 0 {
		t.Fatalf("events = %+v", events)
	}
}

func TestRecorderValidation(t *testing.T) {
	if _, err := NewRecorder(nil, nil); err == nil {
		t.Fatal("expected error for nil writer")
	}
	writer, _, _ := newTestJournal(t)
	if _, err := NewRecorder(writer, nil); err == nil {
		t.Fatal("expected error for nil outputs")
	}
}
