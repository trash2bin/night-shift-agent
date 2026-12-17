// tasks.go: хранение задач одним JSON-файлом с атомарной заменой и числовой сортировкой.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Файловое хранилище задач в каталоге состояния.
type TaskStore struct {
	mu  sync.RWMutex
	dir string
}

// Создаёт хранилище с абсолютным путём каталога задач.
func NewTaskStore(dir string) (*TaskStore, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("task store dir %s: %w", dir, err)
	}
	return &TaskStore{dir: abs}, nil
}

// Заменяет файл задачи через временный файл и rename.
func (s *TaskStore) Save(task domain.Task) error {
	if err := validateTaskID(task.ID); err != nil {
		return err
	}
	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return fmt.Errorf("task %s: marshal: %w", task.ID, err)
	}
	data = append(data, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("task store dir %s: %w", s.dir, err)
	}
	path := filepath.Join(s.dir, string(task.ID)+".json")
	if err := writeTaskFile(s.dir, path, data); err != nil {
		return err
	}
	return nil
}

// Читает задачу по id; отсутствие файла даёт ошибку, совместимую с os.ErrNotExist.
func (s *TaskStore) Get(id domain.TaskID) (domain.Task, error) {
	if err := validateTaskID(id); err != nil {
		return domain.Task{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	path := filepath.Join(s.dir, string(id)+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	var task domain.Task
	if err := json.Unmarshal(data, &task); err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	if task.ID != id {
		return domain.Task{}, fmt.Errorf("task %s: file contains id %q", id, task.ID)
	}
	return task, nil
}

// Возвращает задачи, отсортированные по числовому id; отсутствие каталога это пустой список.
func (s *TaskStore) List() ([]domain.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []domain.Task{}, nil
		}
		return nil, fmt.Errorf("task store dir %s: %w", s.dir, err)
	}

	type item struct {
		num  uint64
		task domain.Task
	}
	items := make([]item, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".json")
		num, err := strconv.ParseUint(base, 10, 64)
		if err != nil {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", base, err)
		}
		var task domain.Task
		if err := json.Unmarshal(data, &task); err != nil {
			return nil, fmt.Errorf("task %s: %w", base, err)
		}
		if task.ID != domain.TaskID(base) {
			return nil, fmt.Errorf("task %s: file contains id %q", base, task.ID)
		}
		items = append(items, item{num: num, task: task})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].num < items[j].num })
	tasks := make([]domain.Task, len(items))
	for i, it := range items {
		tasks[i] = it.task
	}
	return tasks, nil
}

func validateTaskID(id domain.TaskID) error {
	if _, err := strconv.ParseUint(string(id), 10, 64); err != nil {
		return fmt.Errorf("task %q: must be a decimal string", id)
	}
	return nil
}

func writeTaskFile(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".task-*")
	if err != nil {
		return fmt.Errorf("task file %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("task file %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("task file %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("task file %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("task file %s: %w", path, err)
	}
	return nil
}
