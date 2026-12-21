// memory_test.go: тесты заметок, пулов, пиннинга ключей и повреждённых файлов.
package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNotesFileFormat(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2024, 1, 2, 3, 4, 5, 999, time.UTC)
	err = st.Add(Note{
		Ts:     ts,
		Source: SourceTool,
		Scope:  ScopeServer,
		Host:   "target",
		Task:   domain.TaskID("7"),
		Text:   "restart nginx",
	})
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "notes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &raw); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"ts":     "2024-01-02T03:04:05Z",
		"source": "tool",
		"scope":  "server",
		"host":   "target",
		"task":   "7",
		"text":   "restart nginx",
	}
	if !reflect.DeepEqual(raw, want) {
		t.Fatalf("record = %#v, want %#v", raw, want)
	}
}

func TestNotesTruncationAndDefaults(t *testing.T) {
	st, err := NewStore(t.TempDir(), 5, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Note{Source: SourceTool, Scope: ScopeGlobal, Text: "abcdefgh"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Note{Source: SourceCode, Scope: ScopeGlobal, Text: "абвгд"}); err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 {
		t.Fatalf("notes = %d, want 2", len(notes))
	}
	if notes[0].Text != "аб" || notes[1].Text != "abcde" {
		t.Fatalf("texts = %q, %q", notes[0].Text, notes[1].Text)
	}
	for _, note := range notes {
		if !utf8.ValidString(note.Text) || len(note.Text) > 5 {
			t.Fatalf("text %q exceeds limit or invalid utf8", note.Text)
		}
		if note.Ts.IsZero() {
			t.Fatal("ts was not defaulted")
		}
	}
}

func TestNotesPoolsOrderAndLimit(t *testing.T) {
	st, err := NewStore(t.TempDir(), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	add := func(scope, host, text string) {
		t.Helper()
		if err := st.Add(Note{Source: SourceTool, Scope: scope, Host: host, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	add(ScopeServer, "hostA", "a1")
	add(ScopeGlobal, "", "g1")
	add(ScopeServer, "hostA", "a2")
	add(ScopeServer, "hostB", "b1")
	add(ScopeGlobal, "", "g2")

	notes, err := st.Notes("hostA", 10)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(notes))
	for i, note := range notes {
		got[i] = note.Text
	}
	if want := []string{"a2", "a1", "g2", "g1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hostA notes = %v, want %v", got, want)
	}

	notes, err = st.Notes("hostA", 3)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, note := range notes {
		got = append(got, note.Text)
	}
	if want := []string{"a2", "a1", "g2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("limited notes = %v, want %v", got, want)
	}

	notes, err = st.Notes("hostB", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || notes[0].Text != "b1" || notes[1].Text != "g2" {
		t.Fatalf("hostB notes = %+v", notes)
	}

	notes, err = st.Notes("hostA", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("limit 0 notes = %d, want 0", len(notes))
	}
}

func TestMemoryRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Note{Source: SourceTool, Scope: ScopeServer, Host: "target", Task: "7", Text: "note"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PinHostKeyWithType("target", "SHA256:abc", "ssh-ed25519"); err != nil {
		t.Fatal(err)
	}

	restarted, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	notes, err := restarted.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Text != "note" {
		t.Fatalf("notes after restart = %+v", notes)
	}
	fp, ok, err := restarted.HostKey("target")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || fp != "SHA256:abc" {
		t.Fatalf("host key = %q, %v", fp, ok)
	}
}

func TestNotesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	if err := os.WriteFile(path, []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	st, err := NewStore(dir, 4096, slog.New(slog.NewTextHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %+v, want empty", notes)
	}
	if !strings.Contains(buf.String(), "corrupt") || !strings.Contains(buf.String(), path) {
		t.Fatalf("log = %q, want corrupt warning with path", buf.String())
	}
	if err := st.Add(Note{Source: SourceCode, Scope: ScopeGlobal, Text: "new"}); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	notes, err = restarted.Notes("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Text != "new" {
		t.Fatalf("notes after recovery = %+v", notes)
	}
}

func TestHostKeysPinAndMismatch(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	fp, ok, err := st.HostKey("target")
	if err != nil || ok || fp != "" {
		t.Fatalf("unknown host key = %q, %v, %v", fp, ok, err)
	}
	if err := st.PinHostKeyWithType("target", "SHA256:abc", "ssh-ed25519"); err != nil {
		t.Fatal(err)
	}
	fp, ok, err = st.HostKey("target")
	if err != nil || !ok || fp != "SHA256:abc" {
		t.Fatalf("pinned host key = %q, %v, %v", fp, ok, err)
	}
	if err := st.PinHostKeyWithType("target", "SHA256:abc", "ssh-ed25519"); err != nil {
		t.Fatalf("same fingerprint pin: %v", err)
	}
	if err := st.PinHostKeyWithType("target", "SHA256:other", "ssh-ed25519"); err == nil {
		t.Fatal("expected mismatch error")
	}
	if err := st.PinHostKey("other", "SHA256:def"); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "hostkeys.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("hostkeys lines = %d, want 2", len(lines))
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["host"] != "target" || rec["fingerprint"] != "SHA256:abc" || rec["key_type"] != "ssh-ed25519" {
		t.Fatalf("hostkey record = %#v", rec)
	}
	if pinnedAt, _ := rec["pinned_at"].(string); pinnedAt == "" {
		t.Fatalf("pinned_at missing: %#v", rec)
	}
}

func TestHostKeysCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hostkeys.jsonl"), []byte("{bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	st, err := NewStore(dir, 4096, slog.New(slog.NewTextHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	fp, ok, err := st.HostKey("target")
	if err != nil || ok || fp != "" {
		t.Fatalf("host key = %q, %v, %v", fp, ok, err)
	}
	if !strings.Contains(buf.String(), "corrupt") {
		t.Fatalf("log = %q, want corrupt warning", buf.String())
	}
	if err := st.PinHostKey("target", "SHA256:abc"); err != nil {
		t.Fatal(err)
	}
}

func TestNewStoreRejectsInvalidMaxBytes(t *testing.T) {
	if _, err := NewStore(t.TempDir(), 0, discardLogger()); err == nil {
		t.Fatal("expected error for zero max note bytes")
	}
}

func TestConcurrentAddNotes(t *testing.T) {
	st, err := NewStore(t.TempDir(), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	const n = 16
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			if err := st.Add(Note{Source: SourceTool, Scope: ScopeGlobal, Text: "note"}); err != nil {
				t.Errorf("add: %v", err)
			}
		})
	}
	wg.Wait()
	notes, err := st.Notes("", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != n {
		t.Fatalf("notes = %d, want %d", len(notes), n)
	}
}

func TestAllNotesReturnsAllHostsNewestFirst(t *testing.T) {
	st, err := NewStore(t.TempDir(), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range []Note{
		{Source: SourceTool, Scope: ScopeGlobal, Text: "global"},
		{Source: SourceTool, Scope: ScopeServer, Host: "one", Text: "one"},
		{Source: SourceCode, Scope: ScopeServer, Host: "two", Text: "two"},
	} {
		if err := st.Add(note); err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.AllNotes(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Text != "two" || all[1].Text != "one" || all[2].Text != "global" {
		t.Fatalf("all = %+v", all)
	}
	limited, err := st.AllNotes(2)
	if err != nil || len(limited) != 2 || limited[0].Text != "two" {
		t.Fatalf("limited = %+v err=%v", limited, err)
	}
}
