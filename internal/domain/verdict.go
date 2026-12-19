// verdict.go: вердикт проверки и проекции задачи для status и веба.
package domain

import "time"

// Элемент вывода status и status <id>. Без updated_at и вердикта; поля с omitempty
// опускаются, пока соответствующих данных у задачи нет.
type StatusView struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Message     string `json:"message"`
	PlanID      string `json:"plan_id,omitempty"`
	PlanHash    string `json:"plan_hash,omitempty"`
	Risk        string `json:"risk,omitempty"`
	VerifyRound int    `json:"verify_round,omitempty"`
}

// Проекция задачи для веба и GET /tasks/{id}: полный план и вердикт плюс время
// последнего изменения. Журнал пишет Event, а не TaskView.
type TaskView struct {
	ID             string    `json:"id"`
	Text           string    `json:"text,omitempty"`
	State          string    `json:"state"`
	Message        string    `json:"message"`
	Failed         string    `json:"failed,omitempty"`
	FailedFrom     string    `json:"failed_from,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"` // RFC3339 UTC, только веб и GET /tasks/{id}
	Plan           *Plan     `json:"plan,omitempty"`
	Decision       *Decision `json:"decision,omitempty"`
	Verdict        *Verdict  `json:"verdict,omitempty"`
	VerdictHistory []Verdict `json:"verdict_history,omitempty"`
	VerifyRound    int       `json:"verify_round,omitempty"`
	AwaitText      string    `json:"await_text,omitempty"`
	PlansCount     int       `json:"plans_count"`
	Usage          *Usage    `json:"usage,omitempty"`
}

// StatusViewOf сворачивает проекцию задачи в элемент статуса без изменчивого времени.
func StatusViewOf(view TaskView) StatusView {
	status := StatusView{
		ID:          view.ID,
		State:       view.State,
		Message:     view.Message,
		VerifyRound: view.VerifyRound,
	}
	if view.Plan != nil {
		status.PlanID = view.Plan.ID
		status.PlanHash = view.Plan.PlanHash
		status.Risk = string(view.Plan.Risk)
	}
	return status
}

// Итог одного раунда независимой проверки; при ok: true задача закрывается done,
// при ok: false работа возвращается ops-сессии.
type Verdict struct {
	Round   int     `json:"round"`   // номер раунда проверки
	OK      bool    `json:"ok"`      // итог проверки
	Checks  []Check `json:"checks"`  // отдельные проверки; может быть пусто при ok: true
	Remarks string  `json:"remarks"` // замечания проверяющего
}

// Одна проверка в вердикте: ожидаемое и фактическое значения и признак успеха.
type Check struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Pass     bool   `json:"pass"`
}
