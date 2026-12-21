// named_test.go: тесты именованных заметок-скиллов, upsert, индекса, чтения и удаления.
package memory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNamedNotesUpsertAndRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	if err := st.Add(Note{Ts: t1, Source: SourceTool, Scope: ScopeServer, Host: "target", Task: "0",
		Name: "server-profile", Description: "first", Text: "old body"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Note{Ts: t2, Source: SourceTool, Scope: ScopeServer, Host: "target", Task: "0",
		Name: "server-profile", Description: "second", Text: "new body"}); err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Text != "new body" || !notes[0].Ts.Equal(t2) || notes[0].Description != "second" {
		t.Fatalf("effective notes = %+v", notes)
	}
	all, err := st.AllNotes(0)
	if err != nil || len(all) != 1 || !all[0].Ts.Equal(t2) {
		t.Fatalf("all notes = %+v err=%v", all, err)
	}
	index, err := st.NoteIndex("target", "", 10)
	if err != nil || len(index) != 1 || index[0].Name != "server-profile" || !index[0].Ts.Equal(t2) {
		t.Fatalf("index = %+v err=%v", index, err)
	}
	read, ok, err := st.ReadNote("target", "server-profile", "")
	if err != nil || !ok || read.Text != "new body" || !read.Ts.Equal(t2) {
		t.Fatalf("read = %+v ok=%v err=%v", read, ok, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "notes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; lines != 2 {
		t.Fatalf("upsert must append versions, lines = %d data=%s", lines, data)
	}
	restarted, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	index, err = restarted.NoteIndex("target", "", 10)
	if err != nil || len(index) != 1 || !index[0].Ts.Equal(t2) || index[0].Description != "second" {
		t.Fatalf("index after restart = %+v err=%v", index, err)
	}
}

func TestNamedNotesPoolsPriorityAndIndexOrder(t *testing.T) {
	st, err := NewStore(t.TempDir(), 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	add := func(note Note) {
		t.Helper()
		if err := st.Add(note); err != nil {
			t.Fatal(err)
		}
	}
	add(Note{Source: SourceTool, Scope: ScopeServer, Host: "hostA", Name: "shared", Description: "a", Text: "a body"})
	add(Note{Source: SourceTool, Scope: ScopeGlobal, Name: "shared", Description: "g", Text: "g body"})
	add(Note{Source: SourceTool, Scope: ScopeGlobal, Name: "global-only", Description: "g2", Text: "g2 body"})
	add(Note{Source: SourceTool, Scope: ScopeServer, Host: "hostA", Text: "anonymous target"})
	add(Note{Source: SourceTool, Scope: ScopeServer, Host: "hostB", Name: "shared", Description: "b", Text: "b body"})
	read, ok, err := st.ReadNote("hostA", "shared", "")
	if err != nil || !ok || read.Text != "a body" || read.Scope != ScopeServer {
		t.Fatalf("server priority read = %+v ok=%v err=%v", read, ok, err)
	}
	read, ok, err = st.ReadNote("hostA", "shared", ScopeGlobal)
	if err != nil || !ok || read.Text != "g body" || read.Scope != ScopeGlobal {
		t.Fatalf("explicit global read = %+v ok=%v err=%v", read, ok, err)
	}
	read, ok, err = st.ReadNote("hostB", "shared", "")
	if err != nil || !ok || read.Text != "b body" {
		t.Fatalf("hostB read = %+v ok=%v err=%v", read, ok, err)
	}
	if _, ok, err := st.ReadNote("hostC", "shared", ScopeServer); err != nil || ok {
		t.Fatalf("hostC server read ok=%v err=%v", ok, err)
	}
	index, err := st.NoteIndex("hostA", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(index) != 3 || index[0].Name != "shared" || index[0].Scope != ScopeServer ||
		index[1].Name != "global-only" || index[1].Scope != ScopeGlobal ||
		index[2].Name != "shared" || index[2].Scope != ScopeGlobal {
		t.Fatalf("index order = %+v", index)
	}
	serverOnly, err := st.NoteIndex("hostA", ScopeServer, 10)
	if err != nil || len(serverOnly) != 1 || serverOnly[0].Host != "hostA" {
		t.Fatalf("server index = %+v err=%v", serverOnly, err)
	}
	globalOnly, err := st.NoteIndex("hostA", ScopeGlobal, 10)
	if err != nil || len(globalOnly) != 2 || globalOnly[0].Scope != ScopeGlobal {
		t.Fatalf("global index = %+v err=%v", globalOnly, err)
	}
	limited, err := st.NoteIndex("hostA", "", 2)
	if err != nil || len(limited) != 2 || limited[1].Scope != ScopeGlobal {
		t.Fatalf("limited index = %+v err=%v", limited, err)
	}
	notes, err := st.Notes("hostA", 10)
	if err != nil {
		t.Fatal(err)
	}
	texts := make([]string, 0, len(notes))
	for _, note := range notes {
		texts = append(texts, note.Text)
	}
	want := []string{"anonymous target", "a body", "g2 body", "g body"}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Fatalf("hostA notes = %v, want %v", texts, want)
	}
}

func TestNamedNoteValidationAndLegacyFile(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"ts":"2024-01-02T03:04:05Z","source":"tool","scope":"global","host":"","task":"7","text":"legacy note"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "notes.jsonl"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes("target", 10)
	if err != nil || len(notes) != 1 || notes[0].Text != "legacy note" || notes[0].PromptLine() != "legacy note" {
		t.Fatalf("legacy notes = %+v err=%v", notes, err)
	}
	for _, bad := range []Note{
		{Source: SourceTool, Scope: ScopeGlobal, Name: "Bad Name", Description: "d", Text: "x"},
		{Source: SourceTool, Scope: ScopeGlobal, Name: "", Description: "orphan", Text: "x"},
		{Source: SourceTool, Scope: ScopeGlobal, Name: "ok", Description: strings.Repeat("d", MaxNoteDescriptionRunes+1), Text: "x"},
	} {
		if err := st.Add(bad); err == nil {
			t.Fatalf("invalid note accepted: %+v", bad)
		}
	}
	if err := st.Add(Note{Source: SourceTool, Scope: ScopeGlobal, Name: "about-host", Description: "what this host runs", Text: "body"}); err != nil {
		t.Fatal(err)
	}
	notes, err = st.Notes("", 10)
	if err != nil || len(notes) != 2 {
		t.Fatalf("notes after named add = %+v err=%v", notes, err)
	}
	named := notes[0]
	if named.Name != "about-host" || !strings.Contains(named.PromptLine(), "about-host") ||
		!strings.Contains(named.PromptLine(), "what this host runs") || !strings.Contains(named.PromptLine(), "updated ") {
		t.Fatalf("named prompt line = %q", named.PromptLine())
	}
	if !strings.Contains(named.IndexLine(), "about-host") || !strings.Contains(named.IndexLine(), "updated ") ||
		strings.Contains(named.IndexLine(), "body") {
		t.Fatalf("named index line = %q", named.IndexLine())
	}
}

func TestDeleteNotesNamedAnonymousAndNotFound(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for _, note := range []Note{
		{Ts: t1, Source: SourceTool, Scope: ScopeServer, Host: "target", Name: "profile", Description: "d1", Text: "v1"},
		{Ts: t1.Add(time.Minute), Source: SourceTool, Scope: ScopeServer, Host: "target", Name: "profile", Description: "d2", Text: "v2"},
		{Ts: t1, Source: SourceTool, Scope: ScopeGlobal, Name: "profile", Description: "g", Text: "global"},
		{Ts: t1, Source: SourceTool, Scope: ScopeServer, Host: "target", Task: "7", Text: "anonymous keep"},
		{Ts: t1, Source: SourceTool, Scope: ScopeServer, Host: "target", Task: "8", Text: "anonymous delete"},
	} {
		if err := st.Add(note); err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.AllNotes(0)
	if err != nil {
		t.Fatal(err)
	}
	var anonKey string
	for _, note := range all {
		if note.Text == "anonymous delete" {
			anonKey = note.Key
		}
	}
	if anonKey == "" {
		t.Fatalf("anonymous key missing: %+v", all)
	}
	if err := st.DeleteNotes(DeleteRequest{Scope: ScopeServer, Host: "target", Name: "profile"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ReadNote("target", "profile", ScopeServer); err != nil || ok {
		t.Fatalf("deleted named note still readable: ok=%v err=%v", ok, err)
	}
	if note, ok, err := st.ReadNote("target", "profile", ScopeGlobal); err != nil || !ok || note.Text != "global" {
		t.Fatalf("global note must survive: %+v ok=%v err=%v", note, ok, err)
	}
	info, err := os.Stat(filepath.Join(dir, "notes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("rewritten notes mode = %o, want 600", info.Mode().Perm())
	}
	if err := st.DeleteNotes(DeleteRequest{Key: anonKey}); err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes("target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || notes[0].Text != "anonymous keep" || notes[1].Name != "profile" {
		t.Fatalf("remaining notes = %+v", notes)
	}
	if err := st.DeleteNotes(DeleteRequest{Key: "anon:missing"}); !errors.Is(err, ErrNoteNotFound) {
		t.Fatalf("unknown key err = %v, want ErrNoteNotFound", err)
	}
	if err := st.DeleteNotes(DeleteRequest{Scope: ScopeServer, Host: "target", Name: "missing"}); !errors.Is(err, ErrNoteNotFound) {
		t.Fatalf("missing named err = %v, want ErrNoteNotFound", err)
	}
	if err := st.DeleteNotes(DeleteRequest{}); err == nil {
		t.Fatal("empty delete request accepted")
	}
	restarted, err := NewStore(dir, 4096, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	notes, err = restarted.Notes("target", 10)
	if err != nil || len(notes) != 2 {
		t.Fatalf("notes after restart = %+v err=%v", notes, err)
	}
}
