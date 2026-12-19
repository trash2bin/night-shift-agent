// input.go: сборка входа проверки из задачи, пула одобренных действий и фактов исполнения.
package verify

import (
	"encoding/json"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// одобренный план с замороженными действиями и предпросмотром.
type PlanInput struct {
	PlanID   string                  `json:"plan_id"`
	Summary  string                  `json:"summary,omitempty"`
	Risk     string                  `json:"risk,omitempty"`
	PlanHash string                  `json:"plan_hash,omitempty"`
	Actions  []domain.ApprovedAction `json:"actions"`
}

// структурированный вход проверки; содержимое передаётся модели как данные.
type Input struct {
	TaskID     string                  `json:"task_id"`
	TaskText   string                  `json:"task"`
	Plans      []PlanInput             `json:"approved_plans"`
	Executions []domain.ExecutionFact  `json:"executions"`
	Unexecuted []domain.ApprovedAction `json:"unexecuted"`
	Incomplete []domain.ApprovedAction `json:"incomplete"`
}

// собирает JSON входа проверки и оборачивает его маркером недоверенных данных.
func BuildInput(task domain.Task) (string, error) {
	input := InputForTask(task)
	data, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("verify input: marshal: %w", err)
	}
	return prompts.Untrusted(string(data)), nil
}

// InputForTask раскладывает пул одобренных действий и факты по планам.
func InputForTask(task domain.Task) Input {
	input := Input{
		TaskID: string(task.ID), TaskText: task.Text,
		Plans: []PlanInput{}, Executions: []domain.ExecutionFact{},
		Unexecuted: []domain.ApprovedAction{}, Incomplete: []domain.ApprovedAction{},
	}
	index := make(map[string]int)
	for _, entry := range task.Pool {
		i, ok := index[entry.PlanID]
		if !ok {
			i = len(input.Plans)
			index[entry.PlanID] = i
			plan := PlanInput{
				PlanID: entry.PlanID, Summary: entry.PlanSummary,
				Risk: entry.PlanRisk, PlanHash: entry.PlanHash,
				Actions: []domain.ApprovedAction{},
			}
			if (plan.Summary == "" || plan.Risk == "" || plan.PlanHash == "") &&
				task.Plan != nil && task.Plan.ID == entry.PlanID {
				plan.Summary = task.Plan.Summary
				plan.Risk = string(task.Plan.Risk)
				plan.PlanHash = task.Plan.PlanHash
			}
			input.Plans = append(input.Plans, plan)
		}
		input.Plans[i].Actions = append(input.Plans[i].Actions, entry)
		switch {
		case entry.ExecutionsUsed == 0:
			input.Unexecuted = append(input.Unexecuted, entry)
		case entry.Repeat > 0 && entry.ExecutionsUsed < entry.Repeat:
			input.Incomplete = append(input.Incomplete, entry)
		}
	}
	input.Executions = append(input.Executions, task.Executions...)
	return input
}

// InterruptedMessage готовит текст для нового хода ops после прерванной проверки.
func InterruptedMessage() string {
	return prompts.VerifyInterrupted()
}

// RejectionMessage готовит текст для нового хода ops после вердикта ok: false:
// замечания и проваленные проверки как недоверенные данные.
func RejectionMessage(verdict domain.Verdict) string {
	failed := make([]domain.Check, 0, len(verdict.Checks))
	for _, check := range verdict.Checks {
		if !check.Pass {
			failed = append(failed, check)
		}
	}
	payload := struct {
		Remarks      string         `json:"remarks"`
		FailedChecks []domain.Check `json:"failed_checks"`
	}{Remarks: verdict.Remarks, FailedChecks: failed}
	data, _ := json.Marshal(payload)
	return prompts.Untrusted(string(data))
}
