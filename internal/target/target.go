// target.go: типы команд и результатов, интерфейсы Reader/Executor и пиннер ключа хоста.
package target

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// Команда на сервере: argv без оболочки и необязательный stdin.
type Command struct {
	Argv  []string
	Stdin []byte
}

// Результат исполнения команды на сервере.
type Result struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Duration  time.Duration
	Truncated bool
	TimedOut  bool
}

// Читающий адаптер: тул-слой и мост песочницы держат только его.
type Reader interface {
	Read(ctx context.Context, cmd Command) (Result, error)
}

// Мутирующий адаптер: им пользуется только internal/executor.
type Executor interface {
	Exec(ctx context.Context, cmd Command) (Result, error)
}

// Потоковый адаптер для интерактивных сессий и больших потоков (psql, pg_dump, pg_restore).
// Не расширяет Reader/Executor, чтобы существующие фейки оставались совместимыми.
type Streamer interface {
	Stream(ctx context.Context, cmd Command, stdin io.Reader, stdout, stderr io.Writer) (Result, error)
}

// Узкий интерфейс пиннинга отпечатка ключа хоста; реализуется internal/memory.
type HostKeyPinner interface {
	HostKey(host string) (string, bool, error)
	PinHostKey(host, fingerprint string) error
}

// Необязательное расширение пиннера: сохранение типа ключа вместе с отпечатком.
type HostKeyTypedPinner interface {
	PinHostKeyWithType(host, fingerprint, keyType string) error
}

// Коды возврата для журнала: обрыв транспорта и таймаут читающей команды.
const (
	TransportExitCode = 255
	TimeoutExitCode   = 124
)

// Код возврата для журнала: таймаут адаптера или контекста/сети — 124, ошибка транспорта — 255,
// иначе код результата.
func JournalExitCode(res Result, callErr error) int {
	if res.TimedOut || IsTimeoutError(callErr) {
		return TimeoutExitCode
	}
	if callErr != nil {
		return TransportExitCode
	}
	return res.ExitCode
}

// IsTimeoutError сообщает, что ошибка адаптера — таймаут контекста или сетевого вызова.
func IsTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// Отпечаток ключа хоста не совпал с пришпиленным: подключение фатально, без повторов.
var ErrHostKeyMismatch = errors.New("target host key mismatch")

// Ошибка запроса вне транскрипта scripted-фейка.
var ErrScriptedMiss = errors.New("scripted target: command not in transcript")

// ComposeShell собирает команду для оболочки сервера: bash -c с исходной строкой.
func ShellCommand(command string) Command {
	return Command{Argv: []string{"/bin/bash", "-c", command}}
}

// CommandLine печатает argv одной строкой для login shell сервера: простые аргументы как
// есть, остальные в одинарных кавычках, чтобы метасимволы и пробелы приходили данными.
// Исполнение command-действия идёт только по абсолютному ResolvedArgv, а не по bare argv[0]:
// login shell перехватывает shell builtins/keywords (let, declare, printf -v) по имени.
func CommandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = shellQuote(arg)
	}
	return strings.Join(parts, " ")
}

func shellQuote(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\n\r'\"\\$`|&;<>()*?[]{}!#~") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}
