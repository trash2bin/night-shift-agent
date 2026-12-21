// snapshot.go: снимок таблицы (count и sha256 канонических строк) для verify.
package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

type snapshotPayload struct {
	Rows  int64            `json:"rows"`
	Items []map[string]any `json:"items"`
}

func snapshotQuery(table *catalogTable, maxRows int) string {
	return queryText("read_table_snapshot", table.qualified(), table.qualified(),
		strings.Join(quoteIdents(table.PK), ", "), maxRows)
}

func parseSnapshotJSON(raw string) (snapshotPayload, error) {
	var payload snapshotPayload
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return payload, errors.New("empty snapshot output")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return payload, err
	}
	if payload.Rows < 0 {
		return payload, errors.New("negative snapshot rows")
	}
	return payload, nil
}

func parseSnapshotLines(lines []string) (snapshotPayload, error) {
	return parseSnapshotJSON(strings.Join(lines, "\n"))
}

func snapshotResult(table *catalogTable, payload snapshotPayload, maxRows int) (domain.TableSnapshot, error) {
	result := domain.TableSnapshot{Rows: payload.Rows, Complete: payload.Rows <= int64(maxRows)}
	if !result.Complete {
		return result, nil
	}
	digest, err := snapshotDigest(table, payload.Items)
	if err != nil {
		return domain.TableSnapshot{}, err
	}
	result.SHA256 = digest
	return result, nil
}

func snapshotDigest(table *catalogTable, items []map[string]any) (string, error) {
	type rowEntry struct {
		key  string
		data string
	}
	entries := make([]rowEntry, 0, len(items))
	for _, item := range items {
		normalized := make(map[string]string, len(item))
		for key, value := range item {
			normalized[key] = NormalizeValue(value)
		}
		data, err := json.Marshal(normalized)
		if err != nil {
			return "", err
		}
		parts := make([]string, 0, len(table.PK))
		for _, pk := range table.PK {
			parts = append(parts, normalized[pk])
		}
		entries = append(entries, rowEntry{key: strings.Join(parts, "\x00"), data: string(data)})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].key != entries[j].key {
			return entries[i].key < entries[j].key
		}
		return entries[i].data < entries[j].data
	})
	lines := make([]string, len(entries))
	for i := range entries {
		lines[i] = entries[i].data
	}
	sum := sha256.Sum256([]byte("[" + strings.Join(lines, ",") + "]"))
	return hex.EncodeToString(sum[:]), nil
}

func (a *Adapter) tableSnapshot(
	ctx context.Context, ep Endpoint, table *catalogTable, observe ObserveFunc,
) (domain.TableSnapshot, error) {
	query := snapshotQuery(table, a.cfg.SnapshotMaxRows)
	_, rows, err := a.runInternal(ctx, ep, query, observe)
	if err != nil {
		return domain.TableSnapshot{}, err
	}
	if len(rows) != 1 || len(rows[0]) != 1 {
		return domain.TableSnapshot{}, &PreconditionError{Detail: "invalid table snapshot output"}
	}
	payload, err := parseSnapshotJSON(rows[0][0])
	if err != nil {
		return domain.TableSnapshot{}, &PreconditionError{Detail: "invalid table snapshot output: " + err.Error()}
	}
	result, err := snapshotResult(table, payload, a.cfg.SnapshotMaxRows)
	if err != nil {
		return domain.TableSnapshot{}, &PreconditionError{Detail: "invalid table snapshot digest: " + err.Error()}
	}
	return result, nil
}
