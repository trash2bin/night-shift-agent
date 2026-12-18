// pool.go: пул одобренных действий: пополнение при approve и очистка после вердикта ok.
package executor

import (
	"errors"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Добавляет действия плана в пул при одобрении; при resetOnNewPlan старые записи
// и счётчики очищаются, иначе новые записи дописываются к старым.
func ApprovePlan(task *domain.Task, resetOnNewPlan bool) error {
	if task == nil || task.Plan == nil {
		return errors.New("executor: no plan to approve")
	}
	plan := task.Plan
	pool := make(domain.ApprovedPool, 0, len(plan.Actions))
	if !resetOnNewPlan {
		pool = append(pool, task.Pool...)
	}
	for _, action := range plan.Actions {
		pool = append(pool, domain.ApprovedAction{
			PlanID:         plan.ID,
			Index:          action.Index,
			Action:         action,
			Preview:        action.Preview,
			ExecutionsUsed: 0,
			Repeat:         action.Repeat,
			PlanSummary:    plan.Summary,
			PlanRisk:       string(plan.Risk),
			PlanHash:       plan.PlanHash,
		})
	}
	task.Pool = pool
	return nil
}

// Обнуляет планы, пул одобренных действий и счётчики после вердикта ok: true.
func ResetApproved(task *domain.Task) {
	if task == nil {
		return
	}
	task.Plan = nil
	task.Pool = nil
	task.Decision = nil
	task.Draft = nil
	task.Executions = nil
}
