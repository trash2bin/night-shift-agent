// admin_store.go: маленькое JSON-хранилище админки в state_dir (настройки и история метрик).
package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/watcher"
)

const adminStoreVersion = 1

// AdminSettings настройки, которыми управляет админка.
type AdminSettings struct {
	WatcherPaused   bool   `json:"watcher_paused"`
	WatcherInterval string `json:"watcher_interval,omitempty"`
}

type adminDocument struct {
	Version   int                `json:"version"`
	UpdatedAt time.Time          `json:"updated_at"`
	Settings  AdminSettings      `json:"settings"`
	Metrics   []AdminObservation `json:"metrics"`
}

// AdminStore атомарно хранит admin.json в закрытом state_dir.
type AdminStore struct {
	mu           sync.Mutex
	path         string
	historyLimit int
	data         adminDocument
}

// OpenAdminStore читает admin.json или создаёт пустой документ в памяти.
func OpenAdminStore(path string, historyLimit int) (*AdminStore, error) {
	if path == "" {
		return nil, errors.New("admin store: path is required")
	}
	if historyLimit <= 0 {
		return nil, errors.New("admin store: history limit must be positive")
	}
	store := &AdminStore{
		path: path, historyLimit: historyLimit,
		data: adminDocument{Version: adminStoreVersion, Metrics: []AdminObservation{}},
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("admin store %s: %w", path, err)
	}
	var doc adminDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("admin store %s: %w", path, err)
	}
	if doc.Version == 0 {
		doc.Version = adminStoreVersion
	}
	if doc.Version != adminStoreVersion {
		return nil, fmt.Errorf("admin store %s: unsupported version %d", path, doc.Version)
	}
	if doc.Metrics == nil {
		doc.Metrics = []AdminObservation{}
	}
	if len(doc.Metrics) > historyLimit {
		doc.Metrics = doc.Metrics[len(doc.Metrics)-historyLimit:]
	}
	if doc.Settings.WatcherInterval != "" {
		interval, parseErr := time.ParseDuration(doc.Settings.WatcherInterval)
		if parseErr != nil {
			return nil, fmt.Errorf("admin store %s: settings.watcher_interval: %w", path, parseErr)
		}
		if err := watcher.ValidateInterval(interval); err != nil {
			return nil, fmt.Errorf("admin store %s: settings.watcher_interval: %w", path, err)
		}
	}
	store.data = doc
	return store, nil
}

// HistoryLimit возвращает предел истории наблюдений.
func (s *AdminStore) HistoryLimit() int { return s.historyLimit }

// Settings возвращает копию настроек админки.
func (s *AdminStore) Settings() AdminSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

// Snapshot возвращает настройки и копию истории наблюдений.
func (s *AdminStore) Snapshot() (AdminSettings, []AdminObservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	history := append([]AdminObservation{}, s.data.Metrics...)
	return s.data.Settings, history
}

// SetWatcherPaused сохраняет настройку паузы watcher.
func (s *AdminStore) SetWatcherPaused(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings.WatcherPaused = paused
	s.data.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

// SetWatcherInterval сохраняет админский override интервала watcher.
func (s *AdminStore) SetWatcherInterval(interval time.Duration) error {
	if err := watcher.ValidateInterval(interval); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings.WatcherInterval = interval.String()
	s.data.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

// ResetWatcherInterval убирает override интервала watcher.
func (s *AdminStore) ResetWatcherInterval() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings.WatcherInterval = ""
	s.data.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

// RecordObservation добавляет наблюдение в историю и сохраняет файл.
func (s *AdminStore) RecordObservation(obs watcher.TargetMetrics) error {
	sample := adminObservation(obs)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Metrics = append(s.data.Metrics, sample)
	if len(s.data.Metrics) > s.historyLimit {
		s.data.Metrics = s.data.Metrics[len(s.data.Metrics)-s.historyLimit:]
	}
	s.data.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

func (s *AdminStore) saveLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("admin store dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".admin-store-*")
	if err != nil {
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("admin store %s: %w", s.path, err)
	}
	return nil
}
