// runs.go: архив прогонов watcher (проверки и сжатие) для разбора в админке.
package watcher

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"
)

// ErrRunNotFound прогон с указанным id отсутствует в архиве.
var ErrRunNotFound = errors.New("watcher run not found")

// RunPart часть сообщения транскрипта прогона.
type RunPart struct {
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
}

// RunMessage сообщение транскрипта прогона.
type RunMessage struct {
	Role  string    `json:"role"`
	Parts []RunPart `json:"parts"`
}

// RunSummary краткая запись прогона для списка в админке.
type RunSummary struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	Trigger        string    `json:"trigger"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	Status         string    `json:"status"`
	StopReason     string    `json:"stop_reason,omitempty"`
	Error          string    `json:"error,omitempty"`
	VerdictOK      *bool     `json:"verdict_ok,omitempty"`
	VerdictSummary string    `json:"verdict_summary,omitempty"`
	VerdictTask    string    `json:"verdict_task,omitempty"`
	TaskID         string    `json:"task_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	Turns          int       `json:"turns"`
	ToolCalls      int       `json:"tool_calls"`
	CostUSD        float64   `json:"cost_usd"`
	Currency       string    `json:"currency,omitempty"`
	InputTokens    int64     `json:"input_tokens"`
	OutputTokens   int64     `json:"output_tokens"`
	NotesWritten   int       `json:"notes_written"`
}

// RunRecord полный прогон: сводка, промпты и транскрипт.
type RunRecord struct {
	RunSummary
	SystemPrompt string       `json:"system_prompt,omitempty"`
	Prompt       string       `json:"prompt,omitempty"`
	Messages     []RunMessage `json:"messages"`
}

// RunStore архив прогонов watcher.
type RunStore interface {
	Record(RunRecord) error
	List() ([]RunSummary, error)
	Load(id string) (RunRecord, error)
}

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// FileRunStore хранит сводки в index.json и полные прогоны отдельными JSON-файлами.
type FileRunStore struct {
	mu      sync.Mutex
	root    string
	runsDir string
	max     int
	index   []RunSummary
	loaded  bool
}

// NewFileRunStore открывает или создаёт каталог архива прогонов.
func NewFileRunStore(root string, max int) (*FileRunStore, error) {
	if root == "" {
		return nil, errors.New("watcher run store: root is required")
	}
	if max <= 0 {
		return nil, errors.New("watcher run store: max runs must be positive")
	}
	store := &FileRunStore{root: root, runsDir: filepath.Join(root, "runs"), max: max}
	if err := store.ensureDirs(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *FileRunStore) ensureDirs() error {
	if err := os.MkdirAll(s.runsDir, 0o700); err != nil {
		return fmt.Errorf("watcher run store %s: %w", s.root, err)
	}
	return nil
}

func (s *FileRunStore) indexPath() string { return filepath.Join(s.root, "index.json") }

func (s *FileRunStore) loadLocked() error {
	if s.loaded {
		return nil
	}
	raw, err := os.ReadFile(s.indexPath())
	if errors.Is(err, os.ErrNotExist) {
		s.index = []RunSummary{}
		s.loaded = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("watcher run store %s: %w", s.indexPath(), err)
	}
	var items []RunSummary
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("watcher run store %s: %w", s.indexPath(), err)
	}
	if len(items) > s.max {
		items = items[len(items)-s.max:]
	}
	s.index = items
	s.loaded = true
	return nil
}

// Record сохраняет полный прогон и обновляет сводный индекс с ограничением размера.
func (s *FileRunStore) Record(record RunRecord) error {
	if !runIDPattern.MatchString(record.ID) || record.ID == "index" {
		return fmt.Errorf("watcher run store: invalid run id %q", record.ID)
	}
	if record.Kind == "" || record.StartedAt.IsZero() {
		return errors.New("watcher run store: kind and started_at are required")
	}
	detail, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("watcher run store: encode run: %w", err)
	}
	detail = append(detail, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDirs(); err != nil {
		return err
	}
	if err := writeRunFile(filepath.Join(s.runsDir, record.ID+".json"), detail); err != nil {
		return err
	}
	if err := s.loadLocked(); err != nil {
		return err
	}
	s.index = append(s.index, record.RunSummary)
	pruned := []RunSummary{}
	if len(s.index) > s.max {
		cut := len(s.index) - s.max
		pruned = append(pruned, s.index[:cut]...)
		s.index = append([]RunSummary(nil), s.index[cut:]...)
	}
	index, err := json.MarshalIndent(s.index, "", "  ")
	if err != nil {
		return fmt.Errorf("watcher run store: encode index: %w", err)
	}
	index = append(index, '\n')
	if err := writeRunFile(s.indexPath(), index); err != nil {
		return err
	}
	for _, old := range pruned {
		_ = os.Remove(filepath.Join(s.runsDir, old.ID+".json"))
	}
	return nil
}

// List возвращает сводки прогонов от новых к старым.
func (s *FileRunStore) List() ([]RunSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	out := slices.Clone(s.index)
	slices.Reverse(out)
	if out == nil {
		out = []RunSummary{}
	}
	return out, nil
}

// Load читает полный прогон по id.
func (s *FileRunStore) Load(id string) (RunRecord, error) {
	if !runIDPattern.MatchString(id) || id == "index" {
		return RunRecord{}, ErrRunNotFound
	}
	s.mu.Lock()
	err := s.loadLocked()
	s.mu.Unlock()
	if err != nil {
		return RunRecord{}, err
	}
	raw, err := os.ReadFile(filepath.Join(s.runsDir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return RunRecord{}, ErrRunNotFound
	}
	if err != nil {
		return RunRecord{}, fmt.Errorf("watcher run store %s: %w", id, err)
	}
	var record RunRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return RunRecord{}, fmt.Errorf("watcher run store %s: %w", id, err)
	}
	return record, nil
}

func writeRunFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".watcher-run-*")
	if err != nil {
		return fmt.Errorf("watcher run store %s: %w", path, err)
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("watcher run store %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("watcher run store %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("watcher run store %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("watcher run store %s: %w", path, err)
	}
	return nil
}

func newRunID(now time.Time, kind string) string {
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Sprintf("%s-%s-%d", now.UTC().Format("20060102T150405.000Z"), kind, now.UnixNano())
	}
	return fmt.Sprintf("%s-%s-%s", now.UTC().Format("20060102T150405.000Z"), kind, hex.EncodeToString(random[:]))
}
