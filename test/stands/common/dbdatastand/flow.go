//go:build dbdatastand

// flow.go: scripted-сценарий задачи стенда данных и захват plan/journal/task артефактов.
package dbdatastand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

// VerifyCheck — проверка в scripted-вердикте verify (все проверки проходят).
type VerifyCheck struct {
	Name     string
	Expected string
	Actual   string
}

// TableExpectation — ожидаемая строка preview.sql.tables из плана.
type TableExpectation struct {
	Table        string
	Kind         string
	RowsAffected int64
}

// DataCheck — read-only проверка фактических строк storeapp после исполнения плана.
type DataCheck struct {
	Name string
	SQL  string
	Want [][]string
}

// Scenario описывает один сценарий стенда (SQL, план, verify и ожидаемые данные).
type Scenario struct {
	Name          string
	Database      string
	TaskText      string
	PlanTitle     string
	PlanSummary   string
	ActionSQL     string
	ActionReason  string
	ApproveNote   string
	FinalText     string
	VerifySQL     string
	VerifyRemarks string
	VerifyChecks  []VerifyCheck
	Tables        []TableExpectation
	DataChecks    []DataCheck
}

type step struct {
	group string
	name  string
	err   error
}

type flowResult struct {
	id       domain.TaskID
	steps    []step
	err      error
	snapshot []byte
	done     domain.Task
}

// Run выполняет полный scripted-сценарий стенда и печатает PASS/FAIL по каждой проверке.
func Run(t *testing.T, sc Scenario) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("DB_STAND_SSH_ADDR")) == "" {
		t.Skip("DB_STAND_SSH_ADDR is not set; use test/stands/<stand>/run.sh")
	}
	report := &report{}
	defer report.finish(t)

	env, err := loadEnv(t)
	if err != nil {
		report.check("setup", "load stand environment", func() error { return err })
		return
	}
	h, err := newHarness(env, sc)
	if err != nil {
		report.check("setup", "build production harness", func() error { return err })
		return
	}
	defer h.close()
	report.check("setup", "build production harness", func() error { return nil })

	res := h.runFlow(sc)
	for _, st := range res.steps {
		st := st
		report.check(st.group, st.name, func() error { return st.err })
	}
	report.check("capture", "capture files are written for STAND_CAPTURE_* and state", func() error {
		return h.captureDone(res.id)
	})
	if res.err != nil {
		return
	}

	plan, planErr := checkPlanSnapshot(res.snapshot, sc)
	report.check("plan", "plan snapshot has sql_exec preview, backup, undo and fingerprint", func() error {
		return planErr
	})
	report.check("task", "done task has passing verdict and cleared plan/pool/decision", func() error {
		return checkDoneTask(h.taskFile(res.id))
	})
	report.check("journal", "journal has plan/approval/backup/backup verify/sql_exec/verify/result", func() error {
		if planErr != nil {
			return fmt.Errorf("plan snapshot unavailable: %w", planErr)
		}
		return checkJournal(h.journalPath, res.id, sc, plan)
	})
	report.check("backup", "backup dump and meta are verified and kept", func() error {
		if planErr != nil {
			return fmt.Errorf("plan snapshot unavailable: %w", planErr)
		}
		return checkBackupArtifacts(plan, sc)
	})
	report.check("backup", "undo log is finalized and pending file removed", func() error {
		if planErr != nil {
			return fmt.Errorf("plan snapshot unavailable: %w", planErr)
		}
		return checkUndoArtifacts(plan)
	})
	report.check("llm", "scripted LLM served all turns without a real model", func() error {
		if got, want := len(h.llm.Requests), len(h.responses); got != want {
			return fmt.Errorf("scripted LLM requests = %d, want %d", got, want)
		}
		return nil
	})
	for _, dc := range sc.DataChecks {
		dc := dc
		report.check("data", dc.Name, func() error { return h.checkData(sc.Database, dc) })
	}
}

func (h *harness) runFlow(sc Scenario) flowResult {
	res := flowResult{}
	add := func(group, name string, err error) {
		res.steps = append(res.steps, step{group: group, name: name, err: err})
	}
	fail := func(group, name string, err error) flowResult {
		res.err = err
		add(group, name, err)
		return res
	}
	id, err := h.svc.Create(h.ctx, sc.TaskText)
	if err != nil {
		return fail("flow", "create task", err)
	}
	res.id = id
	add("flow", "create task", nil)
	if string(id) != h.env.taskID {
		return fail("flow", "task id matches STAND_TASK_ID", fmt.Errorf("created task %s, want %s", id, h.env.taskID))
	}
	add("flow", "task id matches STAND_TASK_ID", nil)

	parked, err := waitTaskState(h.tasks, id, domain.StateAwaitingApproval, h.env.approvalTimeout)
	if err != nil {
		return fail("flow", "task parks awaiting_approval", err)
	}
	add("flow", "task parks awaiting_approval", nil)
	if err := waitCoreWaiting(h.core, h.sessions, parked, h.env.approvalTimeout); err != nil {
		return fail("flow", "ops session is parked waiting", err)
	}
	add("flow", "ops session is parked waiting", nil)

	snapshot, err := os.ReadFile(h.taskFile(id))
	if err != nil {
		return fail("flow", "read task snapshot at awaiting_approval", err)
	}
	res.snapshot = snapshot
	if err := writePlanSnapshot(h.env, snapshot); err != nil {
		return fail("capture", "write plan snapshot capture", err)
	}
	add("flow", "plan snapshot captured at awaiting_approval", nil)

	if err := h.svc.Approve(h.ctx, id, sc.ApproveNote); err != nil {
		return fail("flow", "approve plan with mandatory backup", err)
	}
	add("flow", "approve plan with mandatory backup", nil)

	done, err := waitTaskState(h.tasks, id, domain.StateDone, h.env.resultTimeout)
	res.done = done
	if err != nil {
		return fail("flow", "task reaches done with verify verdict", err)
	}
	add("flow", "task reaches done with verify verdict", nil)
	if err := waitJournalDone(h.journalPath, id, 15*time.Second); err != nil {
		return fail("flow", "journal records done result", err)
	}
	add("flow", "journal records done result", nil)
	return res
}

func buildResponses(taskID string, sc Scenario) []corellm.Response {
	planID := domain.PlanID(domain.TaskID(taskID), 1)
	checks := make([]map[string]any, 0, len(sc.VerifyChecks))
	for _, check := range sc.VerifyChecks {
		checks = append(checks, map[string]any{
			"name": check.Name, "expected": check.Expected, "actual": check.Actual, "pass": true,
		})
	}
	dbConnect := core.ToolCall{
		ID: "db1", Name: "db_connect",
		Arguments: mustJSON(map[string]any{"database": sc.Database}),
	}
	start := core.ToolCall{
		ID: "c1", Name: "start_plan",
		Arguments: mustJSON(map[string]any{"title": sc.PlanTitle}),
	}
	add := core.ToolCall{
		ID: "c2", Name: "add_actions",
		Arguments: mustJSON(map[string]any{"actions": []map[string]any{{
			"kind":   "sql_exec",
			"sql":    map[string]any{"database": sc.Database, "sql": sc.ActionSQL},
			"reason": sc.ActionReason,
		}}}),
	}
	finish := core.ToolCall{
		ID: "c3", Name: "finish_plan",
		Arguments: mustJSON(map[string]any{"summary": sc.PlanSummary}),
	}
	execute := core.ToolCall{
		ID: "c4", Name: "execute_plan_action",
		Arguments: mustJSON(map[string]any{"plan_id": planID, "index": 1}),
	}
	verifyQuery := core.ToolCall{
		ID: "q1", Name: "db_query",
		Arguments: mustJSON(map[string]any{"database": sc.Database, "sql": sc.VerifySQL}),
	}
	verdict := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: mustJSON(map[string]any{
			"ok": true, "outcome": "passed", "checks": checks, "remarks": sc.VerifyRemarks,
		}),
	}
	return []corellm.Response{
		scriptedCalls(dbConnect, start, add, finish),
		scriptedCalls(execute),
		scriptedText(sc.FinalText),
		scriptedCalls(verifyQuery, verdict),
		scriptedText("verification complete"),
	}
}

func scriptedText(text string) corellm.Response {
	return corellm.Response{Message: core.Message{
		Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: text}},
	}}
}

func scriptedCalls(calls ...core.ToolCall) corellm.Response {
	parts := make([]core.Part, 0, len(calls))
	for i := range calls {
		call := calls[i]
		parts = append(parts, core.Part{Kind: "tool_call", ToolCall: &call})
	}
	return corellm.Response{Message: core.Message{Role: core.RoleAssistant, Parts: parts}}
}

func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func waitTaskState(
	tasks *store.TaskStore,
	id domain.TaskID,
	want domain.State,
	timeout time.Duration,
) (domain.Task, error) {
	deadline := time.Now().Add(timeout)
	var last domain.Task
	var lastErr error
	for {
		task, err := tasks.Get(id)
		if err == nil {
			last = task
			lastErr = nil
			if task.State == want {
				return task, nil
			}
			if task.State.IsTerminal() && want != task.State {
				return task, fmt.Errorf("task reached %s while waiting for %s (failed=%s message=%q)",
					task.State, want, task.Failed, task.Message)
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("timeout waiting for %s: last state=%s failed=%s err=%v",
				want, last.State, last.Failed, lastErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitCoreWaiting(
	service *agent.Service,
	sessions *store.FileStore,
	task domain.Task,
	timeout time.Duration,
) error {
	if task.OpsSessionID == "" {
		return errors.New("task has no ops session")
	}
	deadline := time.Now().Add(timeout)
	var live core.SessionState
	var liveErr error
	var stored core.SessionState
	var storedErr error
	for {
		live, liveErr = service.State(context.Background(), task.OpsSessionID, shared.UserID)
		stored, storedErr = sessions.LoadState(context.Background(), task.OpsSessionID)
		if liveErr == nil && storedErr == nil &&
			live.Status == core.StatusWaiting && stored.Status == core.StatusWaiting {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %s did not reach waiting: live=%q/%v stored=%q/%v",
				task.OpsSessionID, live.Status, liveErr, stored.Status, storedErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitJournalDone(path string, id domain.TaskID, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		events, err := journal.Read(path)
		if err == nil {
			for _, event := range events {
				if event.Task == string(id) && event.Type == journal.TypeResult &&
					event.Actor == journal.ActorSystem && event.Content == `{"state":"done"}` {
					return nil
				}
			}
			lastErr = errors.New("done result event is missing")
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("journal done event not found: %v", lastErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func writePlanSnapshot(env *standEnv, data []byte) error {
	return writeCapture(env.planSnapshot, env.capturePlan, data)
}

func writeCapture(statePath, capturePath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(statePath, data, 0o644); err != nil {
		return err
	}
	return copyCapture(capturePath, data)
}

func copyCapture(capturePath string, data []byte) error {
	if capturePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(capturePath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(capturePath, data, 0o644)
}

func (h *harness) captureDone(id domain.TaskID) error {
	journalData, err := os.ReadFile(h.journalPath)
	if err != nil {
		return fmt.Errorf("state journal: %w", err)
	}
	if err := copyCapture(h.env.captureJournal, journalData); err != nil {
		return fmt.Errorf("capture journal: %w", err)
	}
	if id != "" {
		data, err := os.ReadFile(h.taskFile(id))
		if err != nil {
			return fmt.Errorf("state task: %w", err)
		}
		if err := copyCapture(h.env.captureTask, data); err != nil {
			return fmt.Errorf("capture task: %w", err)
		}
	}
	captures := []struct {
		name string
		path string
	}{
		{"STAND_CAPTURE_PLAN", h.env.capturePlan},
		{"STAND_CAPTURE_JOURNAL", h.env.captureJournal},
		{"STAND_CAPTURE_TASK", h.env.captureTask},
	}
	for _, capture := range captures {
		if capture.path == "" {
			continue
		}
		info, statErr := os.Stat(capture.path)
		if statErr != nil {
			return fmt.Errorf("%s %s: %w", capture.name, capture.path, statErr)
		}
		if info.Size() == 0 {
			return fmt.Errorf("%s %s is empty", capture.name, capture.path)
		}
	}
	return nil
}
