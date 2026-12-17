// notes.go: добавление, чтение и загрузка заметок из notes.jsonl.
package memory

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"
)

// Добавляет заметку в файл и память; text обрезается до memory_note_max_bytes.
func (s *Store) Add(note Note) error {
	if err := normalizeNote(&note, s.maxNoteBytes); err != nil {
		return err
	}
	data, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("memory note: marshal: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := appendJSONLine(s.notesPath, data); err != nil {
		return err
	}
	s.notes = append(s.notes, note)
	return nil
}

// Возвращает новейшие заметки: сначала пул сервера, затем общий, не больше limit.
func (s *Store) Notes(host string, limit int) ([]Note, error) {
	if limit <= 0 {
		return []Note{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]Note, 0, limit)
	for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
		note := s.notes[i]
		if note.Scope == ScopeServer && note.Host == host {
			result = append(result, note)
		}
	}
	for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
		note := s.notes[i]
		if note.Scope == ScopeGlobal {
			result = append(result, note)
		}
	}
	return result, nil
}

func (s *Store) loadNotes() error {
	lines, err := readJSONLines(s.notesPath)
	if err != nil {
		return err
	}
	notes := make([]Note, 0, len(lines))
	for i, line := range lines {
		var note Note
		if err := json.Unmarshal(line, &note); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		if err := validateStoredNote(note); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		notes = append(notes, note)
	}
	s.notes = notes
	return nil
}

func normalizeNote(note *Note, maxBytes int) error {
	if note.Source != SourceTool && note.Source != SourceCode {
		return fmt.Errorf("memory note source %q: must be %q or %q", note.Source, SourceTool, SourceCode)
	}
	if note.Scope != ScopeGlobal && note.Scope != ScopeServer {
		return fmt.Errorf("memory note scope %q: must be %q or %q", note.Scope, ScopeGlobal, ScopeServer)
	}
	if note.Scope == ScopeGlobal {
		note.Host = ""
	} else if note.Host == "" {
		return fmt.Errorf("memory note scope %q requires host", ScopeServer)
	}
	if note.Task != "" {
		if _, err := strconv.ParseUint(string(note.Task), 10, 64); err != nil {
			return fmt.Errorf("memory note task %q: must be a decimal string", note.Task)
		}
	}
	if note.Ts.IsZero() {
		note.Ts = time.Now().UTC().Truncate(time.Second)
	} else {
		note.Ts = note.Ts.UTC().Truncate(time.Second)
	}
	note.Text = truncateUTF8(note.Text, maxBytes)
	return nil
}

func validateStoredNote(note Note) error {
	if note.Source != SourceTool && note.Source != SourceCode {
		return fmt.Errorf("source %q: unknown", note.Source)
	}
	if note.Scope != ScopeGlobal && note.Scope != ScopeServer {
		return fmt.Errorf("scope %q: unknown", note.Scope)
	}
	if note.Scope == ScopeGlobal && note.Host != "" {
		return fmt.Errorf("global note has host %q", note.Host)
	}
	if note.Scope == ScopeServer && note.Host == "" {
		return fmt.Errorf("server note has empty host")
	}
	if note.Ts.IsZero() {
		return fmt.Errorf("ts is required")
	}
	if note.Task != "" {
		if _, err := strconv.ParseUint(string(note.Task), 10, 64); err != nil {
			return fmt.Errorf("task %q: must be a decimal string", note.Task)
		}
	}
	return nil
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
