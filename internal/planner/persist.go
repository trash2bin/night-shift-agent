// persist.go: сохранение черновика и принятого плана в файле задачи через стор.
package planner

import (
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Минимальный интерфейс файла задачи; ему соответствует store.TaskStore.
type TaskRepository interface {
	Get(id domain.TaskID) (domain.Task, error)
	Save(task domain.Task) error
}

// Сохраняет открытый черновик в файле задачи и возвращает обновлённую задачу.
func SaveDraft(repo TaskRepository, task domain.Task, draft domain.Draft) (domain.Task, error) {
	copyDraft := draft
	copyDraft.Actions = append([]domain.Action(nil), draft.Actions...)
	task.Draft = &copyDraft
	if err := repo.Save(task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

// Публикует принятый план: пишет его в задачу, сдвигает счётчик принятых планов
// и очищает черновик. Отказ планировщика сюда не доходит, поэтому счётчик не двигается.
func SavePlan(repo TaskRepository, task domain.Task, plan domain.Plan) (domain.Task, error) {
	wantID := domain.PlanID(task.ID, task.PlansCount+1)
	if plan.ID != wantID {
		return domain.Task{}, fmt.Errorf("planner: plan id %q, want %q", plan.ID, wantID)
	}
	if plan.Task != task.ID {
		return domain.Task{}, fmt.Errorf("planner: plan task %q, want %q", plan.Task, task.ID)
	}
	copyPlan := plan
	copyPlan.Actions = append([]domain.Action(nil), plan.Actions...)
	task.Plan = &copyPlan
	task.PlansCount++
	task.Draft = nil
	if err := repo.Save(task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

// Убирает черновик из задачи (завершение задачи или отказ от сборки).
func ClearDraft(repo TaskRepository, task domain.Task) (domain.Task, error) {
	task.Draft = nil
	if err := repo.Save(task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}
