// task.go: задача, открытый черновик плана и запись решения человека.
package domain

// Идентификатор задачи в десятичной строке ("7"); он же id в status, поле task
// в журнале и префикс plan_id.
type TaskID string

// Решения человека по плану: approve или reject.
const (
	DecisionApprove = "approve"
	DecisionReject  = "reject"
)

// Сохраняемое состояние задачи. Один JSON-файл задачи на volume состояния; переходы
// и проверки выполняет оркестратор, домен хранит данные и правила переходов.
type Task struct {
	ID          TaskID        `json:"id"`
	Text        string        `json:"text"` // исходная задача из ask
	State       State         `json:"state"`
	Message     string        `json:"message"`                // одна строка для status, собирается кодом
	Draft       *Draft        `json:"draft,omitempty"`        // nil: черновик закрыт или не открывался
	Plan        *Plan         `json:"plan,omitempty"`         // текущий предложенный план
	PlansCount  int           `json:"plans_count"`            // счётчик принятых планов задачи
	Pool        ApprovedPool  `json:"pool,omitempty"`         // пул одобренных действий со счётчиками
	Decision    *Decision     `json:"decision,omitempty"`     // решение по текущему плану
	Verdict     *Verdict      `json:"verdict,omitempty"`      // последний вердикт проверки
	VerifyRound int           `json:"verify_round,omitempty"` // номер последнего раунда проверки
	Failed      FailureReason `json:"failed,omitempty"`       // код причины при состоянии failed

	OpsSessionID         string `json:"ops_session_id,omitempty"`
	OpsConversationID    string `json:"ops_conversation_id,omitempty"`
	VerifySessionID      string `json:"verify_session_id,omitempty"`
	VerifyConversationID string `json:"verify_conversation_id,omitempty"`
}

// Один открытый черновик плана задачи, переживающий рестарт. Index действиям
// назначает код в порядке добавления; AddCalls ограничивает число вызовов add_actions.
type Draft struct {
	Title    string   `json:"title,omitempty"` // необязательное имя плана, обрезано до 200 символов
	Actions  []Action `json:"actions"`
	AddCalls int      `json:"add_calls"`
}

// Записанное решение человека по плану. Actor и время живут в журнале, не здесь.
type Decision struct {
	PlanID   string `json:"plan_id"`
	PlanHash string `json:"plan_hash"`
	Decision string `json:"decision"` // approve | reject
	Note     string `json:"note"`     // заметка при одобрении или причина отказа
}
