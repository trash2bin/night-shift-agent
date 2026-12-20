// scripted.go: scripted-фейк target по транскрипту «команда → результат» для тестов.
package target

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Одна строка транскрипта: ожидаемый argv и результат либо ошибка вызова.
type ScriptedEntry struct {
	Argv   []string
	Result Result
	Err    error
}

// ScriptedFallback обрабатывает команды вне транскрипта; ok=false — это ошибка miss.
type ScriptedFallback func(cmd Command) (Result, bool, error)

// Фейковый target: отвечает по транскрипту, запрос вне него — ошибка или fallback.
type Scripted struct {
	mu        sync.Mutex
	entries   map[string]ScriptedEntry
	calls     []Command
	readCalls []Command
	execCalls []Command
	fallback  ScriptedFallback
}

var (
	_ Reader   = (*Scripted)(nil)
	_ Executor = (*Scripted)(nil)
)

// Создаёт фейк по списку записей транскрипта.
func NewScripted(entries []ScriptedEntry) *Scripted {
	s := &Scripted{entries: make(map[string]ScriptedEntry, len(entries))}
	for _, e := range entries {
		s.entries[scriptedKey(e.Argv)] = e
	}
	return s
}

// WithResolvedAliases добавляет к транскрипту копии записей с абсолютным путём
// /usr/bin/<argv0> для голых имён: исполнитель плана запускает ResolvedArgv.
func WithResolvedAliases(entries []ScriptedEntry) []ScriptedEntry {
	out := append([]ScriptedEntry(nil), entries...)
	for _, entry := range entries {
		if len(entry.Argv) == 0 || strings.Contains(entry.Argv[0], "/") {
			continue
		}
		argv := append([]string(nil), entry.Argv...)
		argv[0] = "/usr/bin/" + argv[0]
		out = append(out, ScriptedEntry{Argv: argv, Result: entry.Result, Err: entry.Err})
	}
	return out
}

// SetFallback задаёт обработчик команд вне транскрипта (для тестовых фейков).
func (s *Scripted) SetFallback(fallback ScriptedFallback) *Scripted {
	s.mu.Lock()
	s.fallback = fallback
	s.mu.Unlock()
	return s
}

// Исполняет читающую команду по транскрипту; для чтений работает fallback.
func (s *Scripted) Read(ctx context.Context, cmd Command) (Result, error) {
	return s.respond(ctx, cmd, true)
}

// Исполняет мутирующую команду по транскрипту; fallback на исполнение не распространяется.
func (s *Scripted) Exec(ctx context.Context, cmd Command) (Result, error) {
	return s.respond(ctx, cmd, false)
}

// Возвращает копии всех запросов к фейку в порядке вызовов.
func (s *Scripted) Calls() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyCommands(s.calls)
}

// ReadCalls возвращает только читающие запросы (планировщик и предусловия).
func (s *Scripted) ReadCalls() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyCommands(s.readCalls)
}

// ExecCalls возвращает только мутирующие исполнения действий плана.
func (s *Scripted) ExecCalls() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyCommands(s.execCalls)
}

func copyCommands(calls []Command) []Command {
	out := make([]Command, len(calls))
	for i, c := range calls {
		out[i] = Command{Argv: append([]string(nil), c.Argv...), Stdin: append([]byte(nil), c.Stdin...)}
	}
	return out
}

func (s *Scripted) respond(ctx context.Context, cmd Command, isRead bool) (Result, error) {
	s.mu.Lock()
	s.calls = append(s.calls, cmd)
	if isRead {
		s.readCalls = append(s.readCalls, cmd)
	} else {
		s.execCalls = append(s.execCalls, cmd)
	}
	useFallback := isRead
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	entry, ok := s.entries[scriptedKey(cmd.Argv)]
	fallback := s.fallback
	s.mu.Unlock()
	if ok {
		return entry.Result, entry.Err
	}
	if useFallback && fallback != nil {
		if res, handled, err := fallback(cmd); handled {
			return res, err
		}
	}
	return Result{}, fmt.Errorf("%w: %s", ErrScriptedMiss, CommandLine(cmd.Argv))
}

func scriptedKey(argv []string) string {
	return strings.Join(argv, "\x00")
}
