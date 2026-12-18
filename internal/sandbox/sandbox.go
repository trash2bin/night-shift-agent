// sandbox.go: контракт запуска скрипта run_script; реализация Landlock и моста fd 3 — отдельно.
package sandbox

import (
	"context"
	"time"
)

// ответ моста target_read на один запрос чтения.
type ReadResult struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool
	TimedOut  bool
}

// TargetReadHandler исполняет читающую команду из скрипта через общий гейт и журнал.
type TargetReadHandler func(ctx context.Context, command string) (ReadResult, error)

// один прогон скрипта в изолированном временном каталоге.
type Request struct {
	Script     string
	Stdin      []byte
	Timeout    time.Duration
	OutputCap  int
	TargetRead TargetReadHandler
}

// итог прогона; признак таймаута отражается кодом возврата на уровне тула.
type Result struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool
	TimedOut  bool
}

// Runner запускает скрипт в песочнице;
type Runner interface {
	Run(ctx context.Context, req Request) (Result, error)
}
