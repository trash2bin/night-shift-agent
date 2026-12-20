// outputs.go: файлы полного вывода команд и дайджест для записи command.
package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

const (
	digestMaxLines = 20
	digestMaxBytes = 2048
	stderrMarker   = "\n--stderr--\n"
)

// Артефакт вывода одной команды: номер, абсолютный путь файла и дайджест.
type Output struct {
	Seq    int
	Path   string
	Digest string
}

// Хранилище артефактов вывода с нумерацией в рамках задачи.
type Outputs struct {
	mu  sync.Mutex
	dir string
}

// Создаёт хранилище с абсолютным корневым каталогом артефактов.
func NewOutputs(dir string) (*Outputs, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("outputs dir %s: %w", dir, err)
	}
	return &Outputs{dir: abs}, nil
}

// Сохраняет полный stdout/stderr и возвращает номер, путь и дайджест.
func (o *Outputs) Save(task domain.TaskID, stdout, stderr []byte) (Output, error) {
	return o.save(task, stdout, stderr, 0o644)
}

// SavePrivate сохраняет полный вывод БД в артефакт 0600 (данные строк не попадают в журнал).
func (o *Outputs) SavePrivate(task domain.TaskID, stdout, stderr []byte) (Output, error) {
	return o.save(task, stdout, stderr, 0o600)
}

func (o *Outputs) save(task domain.TaskID, stdout, stderr []byte, mode os.FileMode) (Output, error) {
	if _, err := strconv.ParseUint(string(task), 10, 64); err != nil {
		return Output{}, fmt.Errorf("outputs task %q: must be a decimal string", task)
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	taskDir := filepath.Join(o.dir, string(task))
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		return Output{}, fmt.Errorf("outputs dir %s: %w", taskDir, err)
	}
	seq, err := nextSeq(taskDir)
	if err != nil {
		return Output{}, err
	}

	content := make([]byte, 0, len(stdout)+len(stderrMarker)+len(stderr))
	content = append(content, stdout...)
	content = append(content, stderrMarker...)
	content = append(content, stderr...)

	name := strconv.Itoa(seq) + ".out"
	path := filepath.Join(taskDir, name)
	if err := writeAtomicMode(taskDir, path, content, mode); err != nil {
		return Output{}, err
	}
	return Output{
		Seq:    seq,
		Path:   path,
		Digest: digestStream(stdout) + stderrMarker + digestStream(stderr),
	}, nil
}

func nextSeq(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("outputs dir %s: %w", dir, err)
	}
	maxSeq := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".out") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(name, ".out"))
		if err != nil || n <= maxSeq {
			continue
		}
		maxSeq = n
	}
	return maxSeq + 1, nil
}

func writeAtomicMode(dir, path string, content []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".out-*")
	if err != nil {
		return fmt.Errorf("outputs file %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("outputs file %s: %w", path, err)
	}
	if _, err := tmp.Write(content); err != nil {
		cleanup()
		return fmt.Errorf("outputs file %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("outputs file %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("outputs file %s: %w", path, err)
	}
	return nil
}

// DigestStream возвращает дайджест потока (20 строк или 2048 байт) и признак обрезки.
func DigestStream(b []byte) (string, bool) {
	if len(b) == 0 {
		return "", false
	}
	keep := len(b)
	truncated := false
	lines := 0
	for i, c := range b {
		if c != '\n' {
			continue
		}
		lines++
		if lines == digestMaxLines {
			keep = i + 1
			truncated = keep < len(b)
			break
		}
	}
	if keep > digestMaxBytes {
		keep = digestMaxBytes
		truncated = true
	}
	if truncated {
		return string(b[:keep]) + "…", true
	}
	return string(b[:keep]), false
}

func digestStream(b []byte) string {
	digest, _ := DigestStream(b)
	return digest
}
