// pool.go: пул одобренных действий со счётчиками исполнений.
package domain

// Пул замороженных действий из одобренных планов задачи. Ключ записи: пара (PlanID, Index);
// при одобрении нового плана пул либо пополняется, либо очищается по настройке
// plan_pool_reset_on_new_plan.
type ApprovedPool []ApprovedAction

// Одна запись пула: замороженное действие с предпросмотром и счётчиком исполнений.
// Исполнитель берёт действие только отсюда по (PlanID, Index), а не из вывода модели.
type ApprovedAction struct {
	PlanID         string  `json:"plan_id"`
	Index          int     `json:"index"`           // 1-based index действия в плане
	Action         Action  `json:"action"`          // замороженное действие
	Preview        Preview `json:"preview"`         // предпросмотр и предусловия на момент одобрения
	ExecutionsUsed int     `json:"executions_used"` // сколько раз действие уже исполнено, стартует с 0
	Repeat         int     `json:"repeat"`          // предел исполнений из действия
	PlanSummary    string  `json:"plan_summary,omitempty"`
	PlanRisk       string  `json:"plan_risk,omitempty"`
	PlanHash       string  `json:"plan_hash,omitempty"`
}
