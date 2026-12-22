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

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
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
	Kind    string          `json:"kind" jsonschema:"enum=command,enum=file_write,enum=sql_exec"`
	Command *CommandRequest `json:"command,omitempty"`
	File    *FileRequest    `json:"file,omitempty"`
	SQL     *SQLRequest     `json:"sql,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Repeat  *int            `json:"repeat,omitempty"`
}

// команда действия: argv и необязательный stdin.
type CommandRequest struct {
	Argv  []string `json:"argv" jsonschema:"minItems=1"`
	Stdin string   `json:"stdin,omitempty"`
}

// запись файла: абсолютный путь, полное новое содержимое и необязательная запись от root.
type FileRequest struct {
	Path    string `json:"path" jsonschema:"minLength=1"`
	Content string `json:"content"`
	Sudo    bool   `json:"sudo,omitempty"`
}

// параметры SQL-действия sql_exec.
type SQLRequest struct {
	Database string `json:"database" jsonschema:"minLength=1"`
	SQL      string `json:"sql" jsonschema:"minLength=1"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty" jsonschema:"minimum=0"`
}

// аргументы finish_plan.
type FinishPlanInput struct {
	Summary string `json:"summary,omitempty"`
}

// полезная нагрузка ответа человека на одобрение плана.
type DecisionPayload struct {
	Decision                string `json:"decision"`
	Note                    string `json:"note"`
	PlanID                  string `json:"plan_id"`
	PlanHash                string `json:"plan_hash"`
	DeleteBackupAfterVerify bool   `json:"delete_backup_after_verify,omitempty"`
}

func (t *Toolbox) startPlan(ctx context.Context, _ string, in StartPlanInput) (out StartPlanOutput, err error) {
	finish := t.startTool("start_plan", shared.TruncateRunes(in.Title, shared.ArgsSummaryMaxRunes))
	defer func() { finish(err) }()

	_, err = t.mutateActive(ctx, "", func(task *domain.Task) error {
		if task.Draft != nil {
			return errors.New("draft_open: a plan draft is already open")
		}
		draft := t.planner.StartDraft(in.Title)
		task.Draft = &draft
		return nil
	})
	if err != nil {
		return StartPlanOutput{}, err
	}
	return StartPlanOutput{Actions: 0}, nil
}

func (t *Toolbox) addActions(ctx context.Context, _ string, in AddActionsInput) (out planner.AddResult, err error) {
	finish := t.startTool("add_actions", "actions="+strconv.Itoa(len(in.Actions)))
	defer func() { finish(err) }()

	raw, err := json.Marshal(in)
	if err != nil {
		return planner.AddResult{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.requireActive(ctx)
	if err != nil {
		return planner.AddResult{}, err
	}
	if task.Draft == nil {
		return planner.AddResult{}, errors.New("no_open_draft: plan draft is not open")
	}
	orig := *task.Draft
	next := orig
	next.Actions = append([]domain.Action(nil), orig.Actions...)
	result, addErr := t.planner.AddActions(ctx, task.ID, &next, task.WrittenPaths, raw)
	if addErr != nil {
		if ruleErr, ok := errors.AsType[*planner.RuleError](addErr); ok {
			t.noteCode("gate refused plan action: " + shared.TruncateRunes(ruleErr.Error(), 300))
		}
		return planner.AddResult{}, addErr
	}
	_, err = t.mutateActive(ctx, "", func(cur *domain.Task) error {
		if cur.Draft == nil {
			return errors.New("no_open_draft: plan draft is not open")
		}
		if cur.Draft.AddCalls != orig.AddCalls || len(cur.Draft.Actions) != len(orig.Actions) || cur.Draft.Title != orig.Title {
			return errors.New("plan_stale: draft changed while adding actions")
		}
		copyDraft := next
		cur.Draft = &copyDraft
		return nil
	})
	if err != nil {
		return planner.AddResult{}, err
	}
	return result, nil
}

func (t *Toolbox) failTask(ctx context.Context, reason domain.FailureReason) error {
	return t.coordinator.Fail(ctx, reason)
}

func (t *Toolbox) finishPlan(ctx context.Context, _ string, in FinishPlanInput) (out struct{}, err error) {
	finish := t.startTool("finish_plan", shared.TruncateRunes(in.Summary, shared.ArgsSummaryMaxRunes))
	defer func() { finish(err) }()

	raw, err := json.Marshal(in)
	if err != nil {
		return struct{}{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.requireActive(ctx)
	if err != nil {
		return struct{}{}, err
	}
	if task.Draft == nil || len(task.Draft.Actions) == 0 {
		_, planErr := t.planner.Finish(ctx, task.Draft, task.ID, task.PlansCount+1, raw, task.WrittenPaths)
		return struct{}{}, planErr
	}
	if t.limits.PlansPerTask != -1 && task.PlansCount >= t.limits.PlansPerTask {
		if err := t.failTask(ctx, domain.FailurePlansLimit); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, fmt.Errorf("plans_limit: task already has the maximum number of accepted plans (%d)",
			t.limits.PlansPerTask)
	}
	plan, err := t.planner.Finish(ctx, task.Draft, task.ID, task.PlansCount+1, raw, task.WrittenPaths)
	if err != nil {
		return struct{}{}, err
	}
	_, err = t.mutateActive(ctx, domain.EventFinishPlan, func(cur *domain.Task) error {
		if cur.Draft == nil || len(cur.Draft.Actions) == 0 {
			return errors.New("no_open_draft: plan draft is not open")
		}
		if cur.PlansCount != task.PlansCount {
			return errors.New("plan_stale: task changed while finishing plan")
		}
		planCopy := plan
		planCopy.Actions = append([]domain.Action(nil), plan.Actions...)
		cur.Plan = &planCopy
		cur.PlansCount++
		cur.Draft = nil
		cur.Decision = nil
		return nil
	})
	if err != nil {
		return struct{}{}, err
	}
	payload, err := json.Marshal(plan)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, tools.Park(core.Interaction{Kind: "approval", Payload: payload})
}
