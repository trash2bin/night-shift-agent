// verdict.go: вердикт проверки и проекции задачи для status и веба.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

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

// Исход независимой проверки; пустое значение старых вердиктов выводится из OK.
type VerdictOutcome string

const (
	VerdictOutcomePassed       VerdictOutcome = "passed"
	VerdictOutcomeFailed       VerdictOutcome = "failed"
	VerdictOutcomeUnachievable VerdictOutcome = "unachievable"
	VerdictOutcomeRefused      VerdictOutcome = "refused"
)

// Сообщает, входит ли значение в закрытый список исходов проверки.
func (o VerdictOutcome) Valid() bool {
	switch o {
	case VerdictOutcomePassed, VerdictOutcomeFailed, VerdictOutcomeUnachievable, VerdictOutcomeRefused:
		return true
	}
	return false
}

// Итог одного раунда независимой проверки; при ok: true задача закрывается done,
// при обычном ok: false работа возвращается ops-сессии, а терминальные исходы завершают задачу.
type Verdict struct {
	Round   int            `json:"round"`             // номер раунда проверки
	OK      bool           `json:"ok"`                // итог проверки
	Checks  []Check        `json:"checks"`            // отдельные проверки; может быть пусто при ok: true
	Remarks string         `json:"remarks"`           // замечания проверяющего
	Outcome VerdictOutcome `json:"outcome,omitempty"` // passed|failed|unachievable|refused; пусто — выводится из ok
}

// EffectiveOutcome возвращает исход вердикта, выводя passed/failed из OK для старых записей.
func (v Verdict) EffectiveOutcome() VerdictOutcome {
	if v.Outcome != "" {
		return v.Outcome
	}
	if v.OK {
		return VerdictOutcomePassed
	}
	return VerdictOutcomeFailed
}

// TerminalFailure сообщает причину failed для терминальных исходов unachievable/refused.
func (v Verdict) TerminalFailure() (FailureReason, bool) {
	switch v.EffectiveOutcome() {
	case VerdictOutcomeUnachievable:
		return FailureUnachievable, true
	case VerdictOutcomeRefused:
		return FailureRefused, true
	}
	return "", false
}

// Validate проверяет согласованность вердикта: исход, ok, checks и remarks.
func (v Verdict) Validate() error {
	outcome := v.Outcome
	if outcome == "" {
		outcome = v.EffectiveOutcome()
	}
	if !outcome.Valid() {
		return fmt.Errorf("invalid verdict outcome %q", outcome)
	}
	switch outcome {
	case VerdictOutcomePassed:
		if !v.OK {
			return errors.New("outcome passed requires ok true")
		}
	case VerdictOutcomeFailed:
		if v.OK {
			return errors.New("outcome failed requires ok false")
		}
	case VerdictOutcomeUnachievable, VerdictOutcomeRefused:
		if v.OK {
			return errors.New("outcome " + string(outcome) + " requires ok false")
		}
		if strings.TrimSpace(v.Remarks) == "" {
			return errors.New("outcome " + string(outcome) + " requires non-empty remarks")
		}
	}
	if v.OK {
		for _, check := range v.Checks {
			if !check.Pass {
				return errors.New("ok true requires all checks to pass")
			}
		}
		return nil
	}
	for _, check := range v.Checks {
		if !check.Pass {
			return nil
		}
	}
	if strings.TrimSpace(v.Remarks) == "" {
		return errors.New("ok false requires failed checks or remarks")
	}
	return nil
}

// Одна проверка в вердикте: ожидаемое и фактическое значения и признак успеха.
type Check struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Pass     bool   `json:"pass"`
}
