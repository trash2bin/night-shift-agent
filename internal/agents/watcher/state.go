// state.go: персистентное состояние watcher: последние срабатывания по отпечаткам.
package watcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type watcherState struct {
	Fingerprints map[string]time.Time `json:"fingerprints"`
}

func loadState(path string) (watcherState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return watcherState{Fingerprints: map[string]time.Time{}}, nil
	}
	if err != nil {
		return watcherState{}, fmt.Errorf("watcher state %s: %w", path, err)
	}
	var state watcherState
	if err := json.Unmarshal(data, &state); err != nil {
		return watcherState{}, fmt.Errorf("watcher state %s: %w", path, err)
	}
	if state.Fingerprints == nil {
		state.Fingerprints = map[string]time.Time{}
	}
	for key, ts := range state.Fingerprints {
		if strings.TrimSpace(key) == "" || ts.IsZero() {
			return watcherState{}, fmt.Errorf("watcher state %s: invalid fingerprint entry %q", path, key)
		}
	}
	return state, nil
}

func saveState(path string, state watcherState) error {
	if state.Fingerprints == nil {
		state.Fingerprints = map[string]time.Time{}
	}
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
