// preconditions.go: проверка предусловий действий на сервере через Reader.
package target

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Значения Expected, которые выставляет планировщик и проверяет исполнитель.
const (
	ExpectedExists      = "exists"
	ExpectedMissing     = "missing"
	ExpectedDirectory   = "directory"
	ExpectedRegularFile = "regular file"
)

// NormalizeStatType приводит тип из `stat -c %F` к словарю контракта: GNU stat печатает
// пустой обычный файл как "regular empty file".
func NormalizeStatType(kind string) string {
	kind = strings.TrimSpace(kind)
	if kind == "regular empty file" {
		return "regular file"
	}
	return kind
}

// Проверяет каждое предусловие чтением через Reader и заполняет OK; Expected не меняет.
func EvaluatePreconditions(ctx context.Context, reader Reader, pre []domain.Precondition) ([]domain.Precondition, error) {
	result := make([]domain.Precondition, len(pre))
	for i, p := range pre {
		actual, err := actualPreconditionValue(ctx, reader, p)
		if err != nil {
			return nil, err
		}
		p.OK = actual == p.Expected
		result[i] = p
	}
	return result, nil
}

func actualPreconditionValue(ctx context.Context, reader Reader, p domain.Precondition) (string, error) {
	switch p.Kind {
	case "unit":
		res, err := reader.Read(ctx, Command{Argv: []string{"systemctl", "cat", p.Target}})
		if err != nil {
			return "", fmt.Errorf("precondition unit %s: %w", p.Target, err)
		}
		if res.TimedOut {
			return "", fmt.Errorf("precondition unit %s: command timed out", p.Target)
		}
		if res.ExitCode == 0 {
			return ExpectedExists, nil
		}
		return ExpectedMissing, nil
	case "dir", "file":
		res, err := reader.Read(ctx, Command{Argv: []string{"stat", "-c", "%F", "--", p.Target}})
		if err != nil {
			return "", fmt.Errorf("precondition %s %s: %w", p.Kind, p.Target, err)
		}
		// Таймаут — это не отсутствие файла: иначе предусловие `missing` прошло бы молча.
		if res.TimedOut {
			return "", fmt.Errorf("precondition %s %s: command timed out", p.Kind, p.Target)
		}
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		actual := NormalizeStatType(string(res.Stdout))
		if actual == "" {
			return ExpectedMissing, nil
		}
		return actual, nil
	case "executable":
		res, err := reader.Read(ctx, Command{Argv: []string{"command", "-v", p.Target}})
		if err != nil {
			return "", fmt.Errorf("precondition executable %s: %w", p.Target, err)
		}
		if res.TimedOut {
			return "", fmt.Errorf("precondition executable %s: command timed out", p.Target)
		}
		if res.ExitCode == 0 && len(strings.TrimSpace(string(res.Stdout))) > 0 {
			return ExpectedExists, nil
		}
		return ExpectedMissing, nil
	case "content_sha256":
		res, err := reader.Read(ctx, Command{Argv: []string{"cat", "--", p.Target}})
		if err != nil {
			return "", fmt.Errorf("precondition content_sha256 %s: %w", p.Target, err)
		}
		if res.TimedOut {
			return "", fmt.Errorf("precondition content_sha256 %s: command timed out", p.Target)
		}
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		// Хэш обрезанного вывода не доказывает содержимое файла.
		if res.Truncated {
			return "", fmt.Errorf("precondition content_sha256 %s: output truncated", p.Target)
		}
		sum := sha256.Sum256(res.Stdout)
		return hex.EncodeToString(sum[:]), nil
	default:
		return "", fmt.Errorf("precondition kind %q: unknown", p.Kind)
	}
}
