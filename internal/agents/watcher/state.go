// state.go: персистентное состояние watcher: cooldown, диалог и последний вердикт.
package watcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// StoredVerdict последний принятый вердикт watcher с временем проверки.
type StoredVerdict struct {
	OK      bool      `json:"ok"`
	Summary string    `json:"summary"`
	Task    string    `json:"task,omitempty"`
	At      time.Time `json:"at"`
}

type watcherState struct {
	CooldownUntil  time.Time      `json:"cooldown_until"`
	ConversationID string         `json:"conversation_id,omitempty"`
	LastVerdict    *StoredVerdict `json:"last_verdict,omitempty"`
	LastCheckAt    time.Time      `json:"last_check_at"`
}

func loadState(path string) (watcherState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return watcherState{}, nil
	}
	if err != nil {
		return watcherState{}, fmt.Errorf("watcher state %s: %w", path, err)
	}
	var state watcherState
	if err := json.Unmarshal(data, &state); err != nil {
		return watcherState{}, fmt.Errorf("watcher state %s: %w", path, err)
	}
	if state.LastVerdict != nil && state.LastVerdict.At.IsZero() {
		return watcherState{}, fmt.Errorf("watcher state %s: invalid last_verdict", path)
	}
	return state, nil
}

func saveState(path string, state watcherState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("watcher state dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".watcher-state-*")
	if err != nil {
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("watcher state %s: %w", path, err)
	}
	return nil
}
