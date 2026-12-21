// notes.go: добавление, чтение, upsert и удаление заметок из notes.jsonl.
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxNoteDescriptionRunes предел длины описания именованной заметки.
const MaxNoteDescriptionRunes = 255

// ErrNoteNotFound возвращается удалением, когда заметка не найдена.
var ErrNoteNotFound = errors.New("memory note not found")

// DeleteRequest выбирает заметку для удаления: key для любой записи или ключ (scope, host, name).
type DeleteRequest struct {
	Key   string `json:"key,omitempty"`
	Scope string `json:"scope,omitempty"`
	Host  string `json:"host,omitempty"`
	Name  string `json:"name,omitempty"`
}

var noteNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidNoteName проверяет slug имени заметки.
func ValidNoteName(name string) bool {
	return noteNameRE.MatchString(name)
}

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

// AllNotes возвращает эффективные заметки всех хостов и global от новых к старым; limit <= 0 — без ограничения.
func (s *Store) AllNotes(limit int) ([]Note, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]Note, 0, len(s.notes))
	seen := make(map[string]bool)
	for _, note := range slices.Backward(s.notes) {
		if limit > 0 && len(result) >= limit {
			break
		}
		key := noteKey(note)
		if note.Name != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		note.Key = key
		result = append(result, note)
	}
	return result, nil
}

// Возвращает новейшие заметки: сначала пул сервера, затем общий, не больше limit.
func (s *Store) Notes(host string, limit int) ([]Note, error) {
	if limit <= 0 {
		return []Note{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]Note, 0, limit)
	seen := make(map[string]bool)
	for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
		note := s.notes[i]
		if note.Scope == ScopeServer && note.Host == host {
			if appendEffectiveNote(&result, seen, note, limit) {
				break
			}
		}
	}
	for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
		note := s.notes[i]
		if note.Scope == ScopeGlobal {
			if appendEffectiveNote(&result, seen, note, limit) {
				break
			}
		}
	}
	return result, nil
}

// NoteIndex возвращает индекс именованных заметок: сервер, затем global; scope сужает пул.
func (s *Store) NoteIndex(host, scope string, limit int) ([]Note, error) {
	if scope != "" && scope != ScopeServer && scope != ScopeGlobal {
		return nil, fmt.Errorf("memory note scope %q: must be %q or %q", scope, ScopeGlobal, ScopeServer)
	}
	if limit <= 0 {
		return []Note{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]Note, 0, limit)
	seen := make(map[string]bool)
	if scope == "" || scope == ScopeServer {
		for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
			note := s.notes[i]
			if note.Name != "" && note.Scope == ScopeServer && note.Host == host {
				if appendEffectiveNote(&result, seen, note, limit) {
					break
				}
			}
		}
	}
	if scope == "" || scope == ScopeGlobal {
		for i := len(s.notes) - 1; i >= 0 && len(result) < limit; i-- {
			note := s.notes[i]
			if note.Name != "" && note.Scope == ScopeGlobal {
				if appendEffectiveNote(&result, seen, note, limit) {
					break
				}
			}
		}
	}
	return result, nil
}

// ReadNote читает последнюю версию именованной заметки; пустой scope ищет server, затем global.
func (s *Store) ReadNote(host, name, scope string) (Note, bool, error) {
	if !ValidNoteName(name) {
		return Note{}, false, fmt.Errorf("memory note name %q: invalid", name)
	}
	if scope != "" && scope != ScopeServer && scope != ScopeGlobal {
		return Note{}, false, fmt.Errorf("memory note scope %q: must be %q or %q", scope, ScopeGlobal, ScopeServer)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if scope == "" || scope == ScopeServer {
		for _, note := range slices.Backward(s.notes) {
			if note.Name == name && note.Scope == ScopeServer && note.Host == host {
				note.Key = noteKey(note)
				return note, true, nil
			}
		}
	}
	if scope == "" || scope == ScopeGlobal {
		for _, note := range slices.Backward(s.notes) {
			if note.Name == name && note.Scope == ScopeGlobal {
				note.Key = noteKey(note)
				return note, true, nil
			}
		}
	}
	return Note{}, false, nil
}

// DeleteNotes удаляет именованную заметку со всеми версиями или анонимную запись по key.
func (s *Store) DeleteNotes(req DeleteRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	match, err := deleteMatcher(req)
	if err != nil {
		return err
	}
	remaining := make([]Note, 0, len(s.notes))
	removed := 0
	for _, note := range s.notes {
		if match(note) {
			removed++
			continue
		}
		remaining = append(remaining, note)
	}
	if removed == 0 {
		return ErrNoteNotFound
	}
	if err := s.writeNotesLocked(remaining); err != nil {
		return err
	}
	s.notes = remaining
	return nil
}

func deleteMatcher(req DeleteRequest) (func(Note) bool, error) {
	if key := strings.TrimSpace(req.Key); key != "" {
		return func(note Note) bool { return noteKey(note) == key }, nil
	}
	if req.Name == "" {
		return nil, errors.New("memory note delete: name or key is required")
	}
	if !ValidNoteName(req.Name) {
		return nil, fmt.Errorf("memory note name %q: invalid", req.Name)
	}
	scope := req.Scope
	if scope == "" {
		scope = ScopeServer
	}
	if scope != ScopeGlobal && scope != ScopeServer {
		return nil, fmt.Errorf("memory note scope %q: must be %q or %q", scope, ScopeGlobal, ScopeServer)
	}
	if scope == ScopeServer && req.Host == "" {
		return nil, fmt.Errorf("memory note scope %q requires host", ScopeServer)
	}
	return func(note Note) bool {
		if note.Name != req.Name || note.Scope != scope {
			return false
		}
		return scope == ScopeGlobal || note.Host == req.Host
	}, nil
}

func (s *Store) writeNotesLocked(notes []Note) error {
	var data []byte
	for _, note := range notes {
		line, err := json.Marshal(note)
		if err != nil {
			return fmt.Errorf("memory note: marshal: %w", err)
		}
		data = append(data, line...)
		data = append(data, '\n')
	}
	dir := filepath.Dir(s.notesPath)
	tmp, err := os.CreateTemp(dir, ".notes-*")
	if err != nil {
		return fmt.Errorf("memory file %s: %w", s.notesPath, err)
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("memory file %s: %w", s.notesPath, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("memory file %s: %w", s.notesPath, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("memory file %s: %w", s.notesPath, err)
	}
	if err := os.Rename(name, s.notesPath); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("memory file %s: %w", s.notesPath, err)
	}
	return nil
}

func appendEffectiveNote(result *[]Note, seen map[string]bool, note Note, limit int) bool {
	key := noteKey(note)
	if note.Name != "" {
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	note.Key = key
	*result = append(*result, note)
	return len(*result) >= limit
}

func noteKey(note Note) string {
	if note.Name != "" {
		return namedNoteKey(note.Scope, note.Host, note.Name)
	}
	parts := []string{
		"anon", note.Ts.UTC().Format(time.RFC3339), note.Source, note.Scope,
		note.Host, string(note.Task), note.Text,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "anon:" + hex.EncodeToString(sum[:])
}

func namedNoteKey(scope, host, name string) string {
	sum := sha256.Sum256([]byte("named\x00" + scope + "\x00" + host + "\x00" + name))
	return "named:" + hex.EncodeToString(sum[:])
}

// PromptLine строка заметки для системного промпта ops: именованная несёт метаданные и время.
func (n Note) PromptLine() string {
	if n.Name == "" {
		return n.Text
	}
	var meta []string
	meta = append(meta, n.Scope)
	if n.Host != "" {
		meta = append(meta, n.Host)
	}
	meta = append(meta, "updated "+n.Ts.UTC().Format(time.RFC3339))
	header := fmt.Sprintf("[%s] (%s)", n.Name, strings.Join(meta, ", "))
	if n.Description != "" {
		header += ": " + n.Description
	}
	if strings.TrimSpace(n.Text) == "" {
		return header
	}
	return header + "\n" + n.Text
}

// IndexLine строка индекса именованной заметки для промпта watcher и note_list.
func (n Note) IndexLine() string {
	meta := []string{n.Scope}
	if n.Host != "" {
		meta = append(meta, n.Host)
	}
	meta = append(meta, "updated "+n.Ts.UTC().Format(time.RFC3339))
	line := fmt.Sprintf("[%s] (%s)", n.Name, strings.Join(meta, ", "))
	if n.Description != "" {
		line += ": " + n.Description
	}
	return line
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
	if note.Name != "" {
		if !ValidNoteName(note.Name) {
			return fmt.Errorf("memory note name %q: invalid slug", note.Name)
		}
		note.Description = strings.Join(strings.Fields(note.Description), " ")
		if utf8.RuneCountInString(note.Description) > MaxNoteDescriptionRunes {
			return fmt.Errorf("memory note description: exceeds %d characters", MaxNoteDescriptionRunes)
		}
	} else if strings.TrimSpace(note.Description) != "" {
		return errors.New("memory note description requires name")
	}
	if note.Ts.IsZero() {
		note.Ts = time.Now().UTC().Truncate(time.Second)
	} else {
		note.Ts = note.Ts.UTC().Truncate(time.Second)
	}
	note.Text = truncateUTF8(note.Text, maxBytes)
	note.Key = ""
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
	if note.Name != "" {
		if !ValidNoteName(note.Name) {
			return fmt.Errorf("name %q: invalid slug", note.Name)
		}
		if strings.ContainsAny(note.Description, "\r\n") {
			return fmt.Errorf("description: must be a single line")
		}
		if utf8.RuneCountInString(note.Description) > MaxNoteDescriptionRunes {
			return fmt.Errorf("description: exceeds %d characters", MaxNoteDescriptionRunes)
		}
	} else if note.Description != "" {
		return fmt.Errorf("description requires name")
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
