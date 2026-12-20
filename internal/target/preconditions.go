// preconditions.go: проверка предусловий действий на сервере через Reader.
package target

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Значения Expected, которые выставляет планировщик и проверяет исполнитель.
const (
	ExpectedExists      = "exists"
	ExpectedMissing     = "missing"
	ExpectedDirectory   = "directory"
	ExpectedRegularFile = "regular file"
	ExpectedWritable    = "writable"
	ActualNotWritable   = "not-writable"
)

// shellInterpreter — контрактный запуск проверочного скрипта через POSIX sh -c.
const shellInterpreter = "sh"

// writableScript проверяет право записи и проход родителя под текущим пользователем;
// для симлинка путь раскрывается, отсутствующий файл проверяется по родительскому каталогу.
//
//go:embed scripts/writable.sh
var writableScript string

// PreconditionCommand строит argv читающей команды для предусловия; User оборачивает
// проверку в sudo -n -u, чтобы право записи и метаданные проверялись от эффективного пользователя.
func PreconditionCommand(p domain.Precondition) Command {
	argv := preconditionArgv(p)
	if p.User != "" {
		argv = append([]string{"sudo", "-n", "-u", p.User}, argv...)
	}
	return Command{Argv: argv}
}

func preconditionArgv(p domain.Precondition) []string {
	switch p.Kind {
	case "unit":
		return []string{"systemctl", "cat", p.Target}
	case "dir", "file":
		return []string{"stat", "-c", "%F", "--", p.Target}
	case "executable":
		return []string{"command", "-v", p.Target}
	case "content_sha256":
		return []string{"sha256sum", "--", p.Target}
	case "binary_path":
		return []string{"readlink", "-f", "--", p.Target}
	case "binary_sha256":
		return []string{"sha256sum", "--", p.Target}
	case "binary_inode":
		return []string{"stat", "-c", "%d:%i", "--", p.Target}
	case "binary_mode":
		return []string{"stat", "-c", "%a", "--", p.Target}
	case "writable":
		return []string{shellInterpreter, "-c", writableScript, "_", p.Target}
	case "write_path":
		return []string{"readlink", "-f", "--", p.Target}
	case "write_identity":
		return []string{shellInterpreter, "-c", writeIdentityScript, "_", p.Target}
	default:
		return nil
	}
}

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

// ReadPreconditionValue читает фактическое значение предусловия без сравнения с Expected.
func ReadPreconditionValue(ctx context.Context, reader Reader, p domain.Precondition) (string, error) {
	return actualPreconditionValue(ctx, reader, p)
}

func actualPreconditionValue(ctx context.Context, reader Reader, p domain.Precondition) (string, error) {
	if strings.HasPrefix(p.User, "-") || strings.ContainsAny(p.User, " \t\r\n") {
		return "", fmt.Errorf("precondition %s %s: invalid user %q", p.Kind, p.Target, p.User)
	}
	cmd := PreconditionCommand(p)
	if len(cmd.Argv) == 0 {
		return "", fmt.Errorf("precondition kind %q: unknown", p.Kind)
	}
	res, err := reader.Read(ctx, cmd)
	if err != nil {
		return "", fmt.Errorf("precondition %s %s: %w", p.Kind, p.Target, err)
	}
	if res.TimedOut {
		return "", fmt.Errorf("precondition %s %s: command timed out", p.Kind, p.Target)
	}
	switch p.Kind {
	case "unit":
		if res.ExitCode == 0 {
			return ExpectedExists, nil
		}
		return ExpectedMissing, nil
	case "dir", "file":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		actual := NormalizeStatType(string(res.Stdout))
		if actual == "" {
			return ExpectedMissing, nil
		}
		return actual, nil
	case "executable":
		if res.ExitCode == 0 && len(strings.TrimSpace(string(res.Stdout))) > 0 {
			return ExpectedExists, nil
		}
		return ExpectedMissing, nil
	case "content_sha256":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		// Хэш обрезанного вывода не доказывает содержимое файла.
		if res.Truncated {
			return "", fmt.Errorf("precondition content_sha256 %s: output truncated", p.Target)
		}
		sum, ok := parseSHA256Sum(string(res.Stdout))
		if !ok {
			return "", fmt.Errorf("precondition content_sha256 %s: unexpected sha256sum output", p.Target)
		}
		return sum, nil
	case "binary_path":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		resolved := strings.TrimRight(string(res.Stdout), "\r\n")
		if resolved == "" {
			return ExpectedMissing, nil
		}
		return resolved, nil
	case "binary_sha256":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		sum, ok := parseSHA256Sum(string(res.Stdout))
		if !ok {
			return "", fmt.Errorf("precondition binary_sha256 %s: unexpected sha256sum output", p.Target)
		}
		return sum, nil
	case "binary_inode":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		value := strings.TrimSpace(string(res.Stdout))
		if value == "" {
			return ExpectedMissing, nil
		}
		return value, nil
	case "binary_mode":
		if res.ExitCode != 0 {
			return ExpectedMissing, nil
		}
		value := strings.TrimSpace(string(res.Stdout))
		if value == "" {
			return ExpectedMissing, nil
		}
		return value, nil
	case "writable":
		if res.ExitCode != 0 {
			return "", fmt.Errorf("precondition writable %s: exit %d: %s",
				p.Target, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		value := strings.TrimSpace(string(res.Stdout))
		if value != ExpectedWritable && value != ActualNotWritable {
			return "", fmt.Errorf("precondition writable %s: unexpected output %q", p.Target, value)
		}
		return value, nil
	case "write_path":
		if res.Truncated {
			return "", fmt.Errorf("precondition write_path %s: output truncated", p.Target)
		}
		if res.ExitCode != 0 {
			return "", fmt.Errorf("precondition write_path %s: exit %d: %s",
				p.Target, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		resolved := strings.TrimRight(string(res.Stdout), "\r\n")
		if resolved == "" || !strings.HasPrefix(resolved, "/") {
			return "", fmt.Errorf("precondition write_path %s: unexpected output %q", p.Target, resolved)
		}
		return path.Clean(resolved), nil
	case "write_identity":
		if res.Truncated {
			return "", fmt.Errorf("precondition write_identity %s: output truncated", p.Target)
		}
		if res.ExitCode != 0 {
			return "", fmt.Errorf("precondition write_identity %s: exit %d: %s",
				p.Target, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		value := strings.TrimSpace(string(res.Stdout))
		identity, ok := ParseWriteIdentity(value)
		if !ok {
			return "", fmt.Errorf("precondition write_identity %s: unexpected output %q", p.Target, value)
		}
		return identity.String(), nil
	default:
		return "", fmt.Errorf("precondition kind %q: unknown", p.Kind)
	}
}

func parseSHA256Sum(out string) (string, bool) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", false
	}
	decoded, err := hex.DecodeString(fields[0])
	if err != nil || len(decoded) != sha256.Size {
		return "", false
	}
	return hex.EncodeToString(decoded), true
}
