// verdict.go: вердикт проверки и проекции задачи для status и веба.
package domain

import "time"

// StatusView: элемент вывода status и status <id>. Без updated_at и вердикта; поля с omitempty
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

// TaskView: проекция задачи для веба и GET /tasks/{id}: полный план и вердикт плюс время
// последнего изменения. Журнал пишет Event, а не TaskView.
type TaskView struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	Message     string    `json:"message"`
	UpdatedAt   time.Time `json:"updated_at"` // RFC3339 UTC, только веб и GET /tasks/{id}
	Plan        *Plan     `json:"plan,omitempty"`
	Verdict     *Verdict  `json:"verdict,omitempty"`
	VerifyRound int       `json:"verify_round,omitempty"`
	PlansCount  int       `json:"plans_count"`
}

// итог одного раунда независимой проверки; при ok: true задача закрывается done,
// при ok: false работа возвращается ops-сессии.
type Verdict struct {
	Round   int     `json:"round"`   // номер раунда проверки
	OK      bool    `json:"ok"`      // итог проверки
	Checks  []Check `json:"checks"`  // отдельные проверки; может быть пусто при ok: true
	Remarks string  `json:"remarks"` // замечания проверяющего
}

// Check: одна проверка в вердикте; ожидаемое и фактическое значения и признак успеха.
type Check struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Pass     bool   `json:"pass"`
}
