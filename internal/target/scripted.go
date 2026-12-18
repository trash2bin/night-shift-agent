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

// Фейковый target: отвечает только по транскрипту, запрос вне него — ошибка.
type Scripted struct {
	mu      sync.Mutex
	entries map[string]ScriptedEntry
	calls   []Command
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

// Исполняет читающую команду по транскрипту.
func (s *Scripted) Read(ctx context.Context, cmd Command) (Result, error) {
	return s.respond(ctx, cmd)
}

// Исполняет мутирующую команду по транскрипту.
func (s *Scripted) Exec(ctx context.Context, cmd Command) (Result, error) {
	return s.respond(ctx, cmd)
}

// Возвращает копии всех запросов к фейку в порядке вызовов.
func (s *Scripted) Calls() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Command, len(s.calls))
	for i, c := range s.calls {
		out[i] = Command{Argv: append([]string(nil), c.Argv...), Stdin: append([]byte(nil), c.Stdin...)}
	}
	return out
}

func (s *Scripted) respond(ctx context.Context, cmd Command) (Result, error) {
	s.mu.Lock()
	s.calls = append(s.calls, cmd)
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	entry, ok := s.entries[scriptedKey(cmd.Argv)]
	if !ok {
		return Result{}, fmt.Errorf("%w: %s", ErrScriptedMiss, CommandLine(cmd.Argv))
	}
	return entry.Result, entry.Err
}

func scriptedKey(argv []string) string {
	return strings.Join(argv, "\x00")
}
