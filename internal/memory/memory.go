// memory.go: типы памяти, интерфейс и загрузка файлов при старте.
package memory

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Источник заметки: инструмент модели или код приложения.
const (
	SourceTool = "tool"
	SourceCode = "code"
)

// Пул заметок: общий или привязанный к серверу.
const (
	ScopeGlobal = "global"
	ScopeServer = "server"
)

// Запись заметки из notes.jsonl; name/description задают именованную заметку-скилл.
type Note struct {
	Ts          time.Time     `json:"ts"`
	Source      string        `json:"source"` // tool | code
	Scope       string        `json:"scope"`  // global | server
	Host        string        `json:"host"`   // пусто для global
	Task        domain.TaskID `json:"task"`
	Name        string        `json:"name,omitempty"`
	Description string        `json:"description,omitempty"`
	Text        string        `json:"text"`
	Key         string        `json:"-"` // вычисляется Store для админки и удаления
}

// Контрактный интерфейс памяти для тулов, оркестратора и адаптера target.
type Memory interface {
	Notes(host string, limit int) ([]Note, error)
	Add(note Note) error
	HostKey(host string) (string, bool, error)
	PinHostKey(host, fingerprint string) error
}

// Файловое хранилище заметок и отпечатков ключей хоста.
type Store struct {
	mu           sync.RWMutex
	dir          string
	notesPath    string
	hostKeysPath string
	maxNoteBytes int
	log          *slog.Logger
	notes        []Note
	hostKeys     map[string]hostKeyRecord
}

var _ Memory = (*Store)(nil)

// Открывает память в каталоге состояния; повреждённые файлы игнорируются с предупреждением.
func NewStore(dir string, maxNoteBytes int, logger *slog.Logger) (*Store, error) {
	if maxNoteBytes <= 0 {
		return nil, fmt.Errorf("memory max note bytes %d: must be positive", maxNoteBytes)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("memory dir %s: %w", dir, err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("memory dir %s: %w", abs, err)
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Store{
		dir:          abs,
		notesPath:    filepath.Join(abs, "notes.jsonl"),
		hostKeysPath: filepath.Join(abs, "hostkeys.jsonl"),
		maxNoteBytes: maxNoteBytes,
		log:          logger,
		hostKeys:     make(map[string]hostKeyRecord),
	}
	if err := s.loadNotes(); err != nil {
		s.warnCorrupt("notes", s.notesPath, err)
		s.notes = nil
	}
	if err := s.loadHostKeys(); err != nil {
		s.warnCorrupt("hostkeys", s.hostKeysPath, err)
		s.hostKeys = make(map[string]hostKeyRecord)
	}
	return s, nil
}

func (s *Store) warnCorrupt(kind, path string, err error) {
	s.log.Warn("corrupt memory file, starting without memory",
		"kind", kind, "path", path, "error", err.Error())
	if renameErr := os.Rename(path, path+".corrupt"); renameErr != nil {
		s.log.Warn("failed to quarantine corrupt memory file",
			"kind", kind, "path", path, "error", renameErr.Error())
	}
}

func readJSONLines(path string) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	raw := strings.Split(string(data), "\n")
	lines := make([][]byte, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, []byte(line))
	}
	return lines, nil
}

func appendJSONLine(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("memory file %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("memory file %s: %w", path, err)
	}
	line := append(data, '\n')
	n, err := f.Write(line)
	if err != nil {
		f.Close()
		return fmt.Errorf("memory file %s: %w", path, err)
	}
	if n != len(line) {
		f.Close()
		return fmt.Errorf("memory file %s: short write %d/%d", path, n, len(line))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("memory file %s: %w", path, err)
	}
	return nil
}
