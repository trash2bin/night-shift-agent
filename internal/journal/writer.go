// writer.go: append-only запись журнала, по одной операции write на строку под мьютексом.
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Дописывает события в файл журнала. Файл никогда не перезаписывается и не чинится.
type Writer struct {
	mu sync.Mutex
	f  *os.File
}

// Открывает журнал на дописывание, создавая файл при отсутствии.
func Open(path string) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("journal %s: %w", path, err)
	}
	return &Writer{f: f}, nil
}

// Проверяет событие, приводит ts к UTC с секундами и дописывает одну JSON-строку.
func (w *Writer) Append(ev Event) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	ev.Ts = ev.Ts.UTC().Truncate(time.Second)
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal journal event: %w", err)
	}
	line = append(line, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return errors.New("journal writer is closed")
	}
	n, err := w.f.Write(line)
	if err != nil {
		return fmt.Errorf("write journal: %w", err)
	}
	if n != len(line) {
		return fmt.Errorf("write journal: short write %d/%d", n, len(line))
	}
	return nil
}

// Закрывает файл журнала.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
