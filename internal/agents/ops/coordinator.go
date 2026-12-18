// coordinator.go: узкий интерфейс владельца состояния задачи для тулов ops.
package ops

import (
	"context"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// единственный путь тулов к состоянию задачи; реализуется актором.
type TaskCoordinator interface {
	Snapshot(ctx context.Context) (domain.Task, error)
	Mutate(ctx context.Context, event domain.Event, fn func(*domain.Task) error) (domain.Task, error)
	Fail(ctx context.Context, reason domain.FailureReason) error
	// ExecutionContext отменяется, когда задача перестаёт быть активной (таймаут или failed).
	ExecutionContext(ctx context.Context) (context.Context, func())
}
