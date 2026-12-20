// execute.go: control-тул execute_plan_action с проверками исполнителя, журналом и эхом действия.
package ops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// аргументы execute_plan_action по контракту.
type ExecutePlanActionInput struct {
	PlanID string `json:"plan_id" jsonschema:"minLength=1"`
	Index  int    `json:"index" jsonschema:"minimum=1"`
}

func (t *Toolbox) executePlanAction(
	ctx context.Context,
	_ string,
	in ExecutePlanActionInput,
) (out executor.ExecutionResult, err error) {
	summary := "plan_id=" + in.PlanID + " index=" + strconv.Itoa(in.Index)
	finish := t.startTool("execute_plan_action", summary)
	defer func() { finish(err) }()

	t.mu.Lock()
	defer t.mu.Unlock()
	task, err := t.coordinator.Mutate(ctx, domain.EventExecuteAction, func(cur *domain.Task) error {
		if cur.State.IsTerminal() {
			return fmt.Errorf("task_terminal: task is %s and accepts no more actions", cur.State)
		}
		t.overlayExecutions(cur)
		return t.executor.CheckAction(cur, in.PlanID, in.Index)
	})
	if err != nil {
		mapped := mapExecuteError(err)
		t.noteCode("executor failed plan " + in.PlanID + " action " + strconv.Itoa(in.Index) + ": " + shared.TruncateRunes(err.Error(), 300))
		return executor.ExecutionResult{}, mapped
	}
	if holder, held := t.executor.LockHolder(); held && holder != t.taskID {
		t.observe(Event{
			Kind: "tool", Tool: "execute_plan_action", Phase: "lock_wait",
			Status: "waiting", PlanID: in.PlanID, Index: in.Index, Detail: "holder=" + string(holder),
		})
		_, _ = t.coordinator.Mutate(ctx, "", func(cur *domain.Task) error {
			cur.Message = executor.WaitMessage
			return nil
		})
	}
	execCtx, cancelExec := t.coordinator.ExecutionContext(ctx)
	defer cancelExec()
	res, err := t.executor.ExecuteAction(execCtx, &task, in.PlanID, in.Index)
	if holder, held := t.executor.LockHolder(); held && holder == t.taskID {
		status := "ok"
		if err != nil {
			status = "error"
		}
		t.observe(Event{
			Kind: "tool", Tool: "execute_plan_action", Phase: "lock_acquired",
			Status: status, PlanID: in.PlanID, Index: in.Index,
		})
	}
	if err != nil {
		mapped := mapExecuteError(err)
		t.noteCode("executor failed plan " + in.PlanID + " action " + strconv.Itoa(in.Index) + ": " + shared.TruncateRunes(err.Error(), 300))
		return executor.ExecutionResult{}, mapped
	}
	stdoutDigest, stdoutCut := journal.DigestStream([]byte(res.Stdout))
	stderrDigest, stderrCut := journal.DigestStream([]byte(res.Stderr))
	fact := domain.ExecutionFact{
		PlanID: in.PlanID, Index: in.Index, Kind: res.Kind,
		Command: res.Action.Command, SQL: res.SQL, Reason: res.Action.Reason, Repeat: res.Action.Repeat,
		ExitCode: res.ExitCode, Stdout: stdoutDigest, Stderr: stderrDigest,
		Truncated: res.Truncated || stdoutCut || stderrCut,
		TimedOut:  res.TimedOut, DurationMS: res.DurationMS,
		ExecutionsUsed: res.ExecutionsUsed, ExecutionsLimit: res.ExecutionsLimit,
	}
	if res.Action.File != nil {
		fact.File = &domain.ExecutionFileEcho{
			Path: res.Action.File.Path, Size: res.Action.File.Size, SHA256: res.Action.File.SHA256,
		}
	}
	if res.Action.Script != nil {
		fact.Script = &domain.ExecutionScriptEcho{
			Interpreter: res.Action.Script.Interpreter,
			Size:        res.Action.Script.Size,
			SHA256:      res.Action.Script.SHA256,
		}
	}
	res.Stdout, res.Truncated = shared.CapString(res.Stdout, t.limits.ReadOutputCap, res.Truncated)
	res.Stderr, res.Truncated = shared.CapString(res.Stderr, t.limits.ReadOutputCap, res.Truncated)
	key := executionKey(in.PlanID, in.Index)
	t.executed[key] = max(t.executed[key], res.ExecutionsUsed)
	if _, err := t.coordinator.Mutate(ctx, "", func(cur *domain.Task) error {
		setExecutionsUsed(cur, in.PlanID, in.Index, res.ExecutionsUsed)
		for _, written := range res.WrittenPaths {
			cur.WrittenPaths = appendUniquePath(cur.WrittenPaths, written)
		}
		cur.Executions = append(cur.Executions, fact)
		cur.Message = ""
		return nil
	}); err != nil {
		return executor.ExecutionResult{}, fmt.Errorf("execute_plan_action failed: %w", err)
	}
	if res.TimedOut || res.Truncated {
		t.logger.Info("plan action finished",
			"task", string(t.taskID), "plan_id", in.PlanID, "index", in.Index,
			"exit_code", res.ExitCode, "timed_out", res.TimedOut, "truncated", res.Truncated)
	}
	command := actionSummary(res)
	code := res.ExitCode
	t.observe(Event{
		Kind: "command", Tool: "execute_plan_action", Phase: "executed",
		Status: "ok", Command: command, ExitCode: &code, PlanID: in.PlanID, Index: in.Index,
		Stdout:         shared.TruncateRunes(res.Stdout, observeOutputMaxRunes),
		Stderr:         shared.TruncateRunes(res.Stderr, observeOutputMaxRunes),
		ExecutionsUsed: res.ExecutionsUsed, ExecutionsLimit: res.ExecutionsLimit,
		DurationMS: int64(res.DurationMS), Truncated: res.Truncated, TimedOut: res.TimedOut,
	})
	return res, nil
}

// ReleaseLock отпускает замок окна изменения и фиксирует шаг для потока и лога.
func (t *Toolbox) ReleaseLock() error {
	err := t.executor.ReleaseLock(t.taskID)
	status := "ok"
	errText := ""
	if err != nil {
		status = "error"
		errText = err.Error()
	}
	t.observe(Event{
		Kind: "tool", Tool: "execute_plan_action", Phase: "lock_released",
		Status: status, Error: errText,
	})
	return err
}

func (t *Toolbox) overlayExecutions(task *domain.Task) {
	for i := range task.Pool {
		key := executionKey(task.Pool[i].PlanID, task.Pool[i].Index)
		if used := t.executed[key]; used > task.Pool[i].ExecutionsUsed {
			task.Pool[i].ExecutionsUsed = used
		}
	}
}

func setExecutionsUsed(task *domain.Task, planID string, index, used int) {
	for i := range task.Pool {
		if task.Pool[i].PlanID == planID && task.Pool[i].Index == index && used > task.Pool[i].ExecutionsUsed {
			task.Pool[i].ExecutionsUsed = used
		}
	}
}

func executionKey(planID string, index int) string {
	return planID + "\x00" + strconv.Itoa(index)
}

func mapExecuteError(err error) error {
	switch {
	case errors.Is(err, executor.ErrNotApproved),
		errors.Is(err, executor.ErrPlanStale),
		errors.Is(err, executor.ErrUnknownAction),
		errors.Is(err, executor.ErrActionExhausted):
		return err
	default:
		return fmt.Errorf("execute_plan_action failed: %w", err)
	}
}

func actionSummary(res executor.ExecutionResult) string {
	if res.Action.Command != nil {
		return target.CommandLine(res.Action.Command.Argv)
	}
	if res.Action.SQL != nil {
		return "sql_exec " + res.Action.SQL.Database + ": " + res.Action.SQL.SQL
	}
	if res.Action.File != nil {
		return "file_write " + res.Action.File.Path
	}
	if res.Action.Script != nil {
		return "script " + res.Action.Script.Interpreter + " sha256=" + res.Action.Script.SHA256
	}
	return res.Kind
}

func appendUniquePath(paths []string, path string) []string {
	if slices.Contains(paths, path) {
		return paths
	}
	return append(paths, path)
}
