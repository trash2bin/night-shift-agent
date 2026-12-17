// hostkeys.go: пиннинг и чтение отпечатков ключей хоста из hostkeys.jsonl.
package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type hostKeyRecord struct {
	Host        string    `json:"host"`
	Fingerprint string    `json:"fingerprint"`
	KeyType     string    `json:"key_type"`
	PinnedAt    time.Time `json:"pinned_at"`
}

// Возвращает пришпиленный отпечаток ключа хоста.
func (s *Store) HostKey(host string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.hostKeys[host]
	if !ok {
		return "", false, nil
	}
	return rec.Fingerprint, true, nil
}

// Пиннит отпечаток без типа ключа для контрактного интерфейса.
func (s *Store) PinHostKey(host, fingerprint string) error {
	return s.PinHostKeyWithType(host, fingerprint, "")
}

// Пиннит отпечаток с типом ключа; уже существующий другой отпечаток не перезаписывается.
func (s *Store) PinHostKeyWithType(host, fingerprint, keyType string) error {
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("memory host key: host is required")
	}
	if strings.TrimSpace(fingerprint) == "" {
		return fmt.Errorf("memory host key %q: fingerprint is required", host)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.hostKeys[host]; ok {
		if existing.Fingerprint != fingerprint {
			return fmt.Errorf("memory host key %q: fingerprint mismatch", host)
		}
		return nil
	}
	rec := hostKeyRecord{
		Host:        host,
		Fingerprint: fingerprint,
		KeyType:     keyType,
		PinnedAt:    time.Now().UTC().Truncate(time.Second),
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("memory host key %q: marshal: %w", host, err)
	}
	if err := appendJSONLine(s.hostKeysPath, data); err != nil {
		return err
	}
	s.hostKeys[host] = rec
	return nil
}

func (s *Store) loadHostKeys() error {
	lines, err := readJSONLines(s.hostKeysPath)
	if err != nil {
		return err
	}
	hostKeys := make(map[string]hostKeyRecord, len(lines))
	for i, line := range lines {
		var rec hostKeyRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		if rec.Host == "" || rec.Fingerprint == "" {
			return fmt.Errorf("line %d: host and fingerprint are required", i+1)
		}
		if rec.PinnedAt.IsZero() {
			return fmt.Errorf("line %d: pinned_at is required", i+1)
		}
		hostKeys[rec.Host] = rec
	}
	s.hostKeys = hostKeys
	return nil
}
