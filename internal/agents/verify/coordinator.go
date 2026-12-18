// coordinator.go: узкий доступ verify-тулов к состоянию задачи и проверка активности.
package verify

import (
	"context"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// TaskCoordinator отдаёт снимок задачи; verify-тулы не меняют состояние задачи.
type TaskCoordinator interface {
	Snapshot(ctx context.Context) (domain.Task, error)
}

func (t *Toolbox) requireActive(ctx context.Context) (domain.Task, error) {
	task, err := t.coordinator.Snapshot(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	if task.State.IsTerminal() {
		return domain.Task{}, fmt.Errorf("task_terminal: task is %s and accepts no more actions", task.State)
	}
	return task, nil
}
