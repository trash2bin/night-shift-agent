// plan.go: control-тулы черновика плана: start_plan, add_actions, finish_plan.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/planner"
)

// аргументы start_plan.
type StartPlanInput struct {
	Title string `json:"title,omitempty"`
}

// результат start_plan.
type StartPlanOutput struct {
	Actions int `json:"actions"`
}

// аргументы add_actions по контракту.
type AddActionsInput struct {
	Actions []ActionRequest `json:"actions" jsonschema:"minItems=1"`
}

// одно действие в пачке add_actions.
type ActionRequest struct {
	Kind    string          `json:"kind" jsonschema:"enum=command,enum=file_write"`
	Command *CommandRequest `json:"command,omitempty"`
	File    *FileRequest    `json:"file,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Repeat  *int            `json:"repeat,omitempty"`
}

// команда действия: argv и необязательный stdin.
type CommandRequest struct {
	Argv  []string `json:"argv" jsonschema:"minItems=1"`
	Stdin string   `json:"stdin,omitempty"`
}

// запись файла: абсолютный путь и полное новое содержимое.
type FileRequest struct {
	Path    string `json:"path" jsonschema:"minLength=1"`
	Content string `json:"content"`
}

// аргументы finish_plan.
type FinishPlanInput struct {
	Summary string `json:"summary,omitempty"`
}

// полезная нагрузка ответа человека на одобрение плана.
type DecisionPayload struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
	PlanID   string `json:"plan_id"`
	PlanHash string `json:"plan_hash"`
}

func (t *Toolbox) startPlan(_ context.Context, _ string, in StartPlanInput) (out StartPlanOutput, err error) {
	finish := t.startTool("start_plan", truncateRunes(in.Title, argsSummaryMaxRunes))
	defer func() { finish(err) }()

	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.requireActive()
	if err != nil {
		return StartPlanOutput{}, err
	}
	if task.Draft != nil {
		return StartPlanOutput{}, errors.New("draft_open: a plan draft is already open")
	}
	draft := t.planner.StartDraft(in.Title)
	if _, err := planner.SaveDraft(t.repo, task, draft); err != nil {
		return StartPlanOutput{}, err
	}
	return StartPlanOutput{Actions: 0}, nil
}

func (t *Toolbox) addActions(_ context.Context, _ string, in AddActionsInput) (out planner.AddResult, err error) {
	finish := t.startTool("add_actions", "actions="+strconv.Itoa(len(in.Actions)))
	defer func() { finish(err) }()

	raw, err := json.Marshal(in)
	if err != nil {
		return planner.AddResult{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.requireActive()
	if err != nil {
		return planner.AddResult{}, err
	}
	result, err := t.planner.AddActions(task.Draft, raw)
	if err != nil {
		if ruleErr, ok := errors.AsType[*planner.RuleError](err); ok {
			t.noteCode("gate refused plan action: " + truncateRunes(ruleErr.Error(), 300))
		}
		return planner.AddResult{}, err
	}
	if _, err := planner.SaveDraft(t.repo, task, *task.Draft); err != nil {
		return planner.AddResult{}, err
	}
	return result, nil
}

func (t *Toolbox) failTask(task domain.Task, reason domain.FailureReason) error {
	next, ok := domain.NextState(task.State, domain.EventFail)
	if !ok {
		return fmt.Errorf("task %s cannot fail from state %s", task.ID, task.State)
	}
	task.State = next
	task.Failed = reason
	task.Message = "Failed: " + string(reason)
	task.Draft = nil
	if err := t.saveTask(task); err != nil {
		return err
	}
	if err := t.recorder.Append(journal.NewTaskEvent(task.ID, next)); err != nil {
		t.logger.Warn("journal task failure transition", "task", string(task.ID), "error", err)
	}
	if err := t.recorder.Append(journal.NewResultFailedEvent(task.ID, reason)); err != nil {
		t.logger.Warn("journal failed result", "task", string(task.ID), "error", err)
	}
	return nil
}

func (t *Toolbox) finishPlan(ctx context.Context, _ string, in FinishPlanInput) (out struct{}, err error) {
	finish := t.startTool("finish_plan", truncateRunes(in.Summary, argsSummaryMaxRunes))
	defer func() { finish(err) }()

	raw, err := json.Marshal(in)
	if err != nil {
		return struct{}{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.requireActive()
	if err != nil {
		return struct{}{}, err
	}
	if task.Draft == nil || len(task.Draft.Actions) == 0 {
		_, planErr := t.planner.Finish(ctx, task.Draft, task.ID, task.PlansCount+1, raw)
		return struct{}{}, planErr
	}
	if t.limits.PlansPerTask != -1 && task.PlansCount >= t.limits.PlansPerTask {
		if err := t.failTask(task, domain.FailurePlansLimit); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, fmt.Errorf("plans_limit: task already has the maximum number of accepted plans (%d)", t.limits.PlansPerTask)
	}
	plan, err := t.planner.Finish(ctx, task.Draft, task.ID, task.PlansCount+1, raw)
	if err != nil {
		return struct{}{}, err
	}
	if _, err := planner.SavePlan(t.repo, task, plan); err != nil {
		return struct{}{}, err
	}
	payload, err := json.Marshal(plan)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, tools.Park(core.Interaction{Kind: "approval", Payload: payload})
}
