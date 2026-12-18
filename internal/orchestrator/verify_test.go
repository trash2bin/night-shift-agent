// verify_test.go: исходы проверки, отказ без вердикта, перезапуск и персистентность вердикта.
package orchestrator

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
)

type fakeResumer struct {
	calls  []domain.Task
	msgs   []string
	onCall func(domain.Task, string) error
}

func (f *fakeResumer) ResumeOps(ctx context.Context, task domain.Task, message string) error {
	f.calls = append(f.calls, task)
	f.msgs = append(f.msgs, message)
	if f.onCall != nil {
		return f.onCall(task, message)
	}
	return nil
}

func seedVerifying(t *testing.T, h *serviceHarness, actions ...domain.Action) domain.TaskID {
	t.Helper()
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	plan := planWithActions(id, 1, actions...)
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, domain.EventModelAnswered, func(next *domain.Task) error {
		next.Plan = &plan
		next.PlansCount = 1
		next.Pool = []domain.ApprovedAction{
			{PlanID: plan.ID, Index: 1, Action: actions[0], Preview: actions[0].Preview, ExecutionsUsed: 1, Repeat: 1},
		}
		next.Executions = []domain.ExecutionFact{{
			PlanID: plan.ID, Index: 1, ExitCode: 0, Stdout: "restarted",
			DurationMS: 12, ExecutionsUsed: 1, ExecutionsLimit: 1,
		}}
		next.OpsConversationID = "conv-7"
		next.OpsSessionID = "sess-ops"
		next.VerifySessionID = "sess-verify"
		next.VerifyConversationID = "conv-verify"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestVerdictOKClosesTaskClearsPlanPoolAndDoesNotResumeOps(t *testing.T) {
	resumer := &fakeResumer{}
	h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	verdict := domain.Verdict{
		Round: 1, OK: true, Remarks: "",
		Checks: []domain.Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}},
	}
	if err := h.svc.ApplyVerdict(ctx, id, verdict); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateDone || task.Message != "Done: verify passed (1 checks)" ||
		task.Plan != nil || len(task.Pool) != 0 || task.Decision != nil {
		t.Fatalf("task = %+v", task)
	}
	if task.Verdict == nil || !task.Verdict.OK || len(task.Verdict.Checks) != 1 ||
		task.VerifyRound != 1 {
		t.Fatalf("verdict = %+v round=%d", task.Verdict, task.VerifyRound)
	}
	if len(resumer.calls) != 0 {
		t.Fatalf("ops resumed on ok verdict: %+v", resumer.calls)
	}
	if replies := h.agent.replies(); len(replies) != 0 {
		t.Fatalf("session replies sent: %+v", replies)
	}
	events := h.events(t)
	var sawVerify, sawResult bool
	for _, ev := range events {
		if ev.Type == journal.TypeVerify && ev.Actor == journal.ActorVerify {
			sawVerify = true
		}
		if ev.Type == journal.TypeResult && ev.Content == `{"state":"done"}` {
			sawResult = true
		}
	}
	if !sawVerify || !sawResult {
		t.Fatalf("journal missing verify/result: %+v", events)
	}
}

func TestVerdictRejectedResumesOpsWithRemarksAndKeepsPool(t *testing.T) {
	resumer := &fakeResumer{}
	h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	verdict := domain.Verdict{
		Round: 1, OK: false, Remarks: "service still down",
		Checks: []domain.Check{
			{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false},
			{Name: "config valid", Expected: "ok", Actual: "ok", Pass: true},
		},
	}
	if err := h.svc.ApplyVerdict(ctx, id, verdict); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Message != "Investigating: task "+string(id)+" is in progress" ||
		task.Verdict == nil || task.Verdict.OK || task.Verdict.Remarks != "service still down" {
		t.Fatalf("task = %+v", task)
	}
	if len(task.Pool) != 1 || task.Pool[0].ExecutionsUsed != 1 || len(task.Executions) != 1 {
		t.Fatalf("pool/executions not preserved: pool=%+v facts=%+v", task.Pool, task.Executions)
	}
	if len(resumer.calls) != 1 || resumer.calls[0].OpsConversationID != "conv-7" {
		t.Fatalf("resumer calls = %+v", resumer.calls)
	}
	msg := resumer.msgs[0]
	if !strings.Contains(msg, "service still down") || !strings.Contains(msg, "nginx active") ||
		strings.Contains(msg, "config valid") {
		t.Fatalf("resume message = %s", msg)
	}
}

func TestVerdictExhaustedRoundsFailsWithoutResume(t *testing.T) {
	resumer := &fakeResumer{}
	h := newServiceHarness(t, func(opts *Options) {
		opts.Resumer = resumer
		opts.Limits.VerifyRounds = 1
	})
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 1, OK: false, Remarks: "bad",
		Checks: []domain.Check{{Name: "c", Expected: "a", Actual: "b", Pass: false}},
	}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureVerifyRounds ||
		task.Message != "Failed: verify_rounds" || task.Verdict == nil || task.Verdict.Remarks != "bad" {
		t.Fatalf("task = %+v", task)
	}
	if len(resumer.calls) != 0 {
		t.Fatalf("resumer called on exhausted rounds: %+v", resumer.calls)
	}
}

func TestVerifySessionFailureWithoutVerdictRejectsRound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason domain.FailureReason
		want   string
	}{
		{"no verdict", "", "verdict was not submitted"},
		{"budget turns", domain.FailureBudgetTurns, "budget_turns"},
		{"budget duration", domain.FailureBudgetDuration, "budget_duration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resumer := &fakeResumer{}
			h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
			id := seedVerifying(t, h, sampleAction(1))
			restart, err := h.svc.ApplyVerifyFailure(context.Background(), id, tc.reason)
			if err != nil {
				t.Fatal(err)
			}
			if restart {
				t.Fatal("unexpected restart")
			}
			task := h.task(t, id)
			if task.State != domain.StateInvestigating || task.Verdict == nil || task.Verdict.OK ||
				!strings.Contains(task.Verdict.Remarks, tc.want) {
				t.Fatalf("task = %+v verdict=%+v", task, task.Verdict)
			}
			if len(task.Pool) != 1 || task.Pool[0].ExecutionsUsed != 1 {
				t.Fatalf("pool not preserved: %+v", task.Pool)
			}
			if len(resumer.calls) != 1 || resumer.calls[0].OpsConversationID != "conv-7" ||
				!strings.Contains(resumer.msgs[0], tc.want) {
				t.Fatalf("resumer calls = %+v msgs=%+v", resumer.calls, resumer.msgs)
			}
		})
	}
}

func TestVerifyRestartOncePerRoundForLLMAndSSHErrors(t *testing.T) {
	for _, reason := range []domain.FailureReason{domain.FailureLLMError, domain.FailureSSHError} {
		t.Run(string(reason), func(t *testing.T) {
			h := newServiceHarness(t, nil)
			ctx := context.Background()
			id := seedVerifying(t, h, sampleAction(1))
			restart, err := h.svc.ApplyVerifyFailure(ctx, id, reason)
			if err != nil || !restart {
				t.Fatalf("first failure restart=%v err=%v", restart, err)
			}
			task := h.task(t, id)
			if task.State != domain.StateVerifying || !task.VerifyRestarted || task.VerifyRound != 1 ||
				task.Verdict != nil {
				t.Fatalf("task after restart = %+v", task)
			}
			restart, err = h.svc.ApplyVerifyFailure(ctx, id, reason)
			if err != nil || restart {
				t.Fatalf("second failure restart=%v err=%v", restart, err)
			}
			task = h.task(t, id)
			if task.State != domain.StateInvestigating || task.Verdict == nil ||
				!strings.Contains(task.Verdict.Remarks, string(reason)) {
				t.Fatalf("task after second failure = %+v", task)
			}
			// Новый раунд сбрасывает флаг перезапуска.
			if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
				t.Fatal(err)
			}
			task = h.task(t, id)
			if task.VerifyRound != 2 || task.VerifyRestarted {
				t.Fatalf("new round task = %+v", task)
			}
		})
	}
}

func TestVerifyRoundsUnlimitedAndLimitDisabled(t *testing.T) {
	h := newServiceHarness(t, func(opts *Options) { opts.Limits.VerifyRounds = -1 })
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 1, OK: false, Remarks: "retry",
		Checks: []domain.Check{{Name: "c", Expected: "a", Actual: "b", Pass: false}},
	}); err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.State != domain.StateInvestigating {
		t.Fatalf("task = %+v", task)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 2, OK: true, Checks: []domain.Check{{Name: "c", Expected: "a", Actual: "a", Pass: true}},
	}); err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.State != domain.StateDone || task.VerifyRound != 2 {
		t.Fatalf("task = %+v", task)
	}
}

func TestVerdictSurvivesRestartAndInterruptedVerifyIsNotDone(t *testing.T) {
	ctx := context.Background()
	h1 := newServiceHarness(t, nil)
	id := seedVerifying(t, h1, sampleAction(1))
	verdict := domain.Verdict{
		Round: 1, OK: true, Remarks: "ok",
		Checks: []domain.Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}},
	}
	if err := h1.svc.ApplyVerdict(ctx, id, verdict); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(h1.journalPath)
	h2 := newServiceHarnessAt(t, dir, &fakeAgent{}, nil)
	view, err := h2.svc.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != string(domain.StateDone) || view.Message != "Done: verify passed (1 checks)" ||
		view.Verdict == nil || view.Verdict.Remarks != "ok" || len(view.Verdict.Checks) != 1 ||
		view.VerifyRound != 1 || view.Plan != nil {
		t.Fatalf("restored view = %+v verdict=%+v", view, view.Verdict)
	}
	status := domain.StatusViewOf(view)
	if status.State != string(domain.StateDone) || status.Message != "Done: verify passed (1 checks)" ||
		status.VerifyRound != 1 {
		t.Fatalf("status = %+v", status)
	}

	// Прерванная проверка при рестарте не становится done.
	h3 := newServiceHarness(t, nil)
	id3, err := h3.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := h3.svc.actor(id3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, domain.EventModelAnswered, func(next *domain.Task) error {
		next.OpsConversationID = "conv-7"
		next.VerifySessionID = "sess-verify"
		next.VerifyConversationID = "conv-verify"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h3.svc.ApplyVerifyStarted(ctx, id3); err != nil {
		t.Fatal(err)
	}
	agent2 := &fakeAgent{attachFn: func(string, string) (core.Session, error) {
		return core.Session{}, context.DeadlineExceeded
	}}
	h4 := newServiceHarnessAt(t, filepath.Dir(h3.journalPath), agent2, func(opts *Options) {
		opts.Now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	})
	task := h4.task(t, id3)
	if task.State != domain.StateInvestigating || task.VerifyRound != 1 || task.Verdict != nil ||
		task.Message != "Investigating: task "+string(id3)+" is in progress" {
		t.Fatalf("recovered verifying task = %+v", task)
	}
}

func TestVerifyFailureWithoutResumerOrWithResumerErrorFailsSessionLost(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		set  func(*Options)
	}{
		{"nil resumer", func(opts *Options) { opts.Resumer = nil }},
		{"resumer error", func(opts *Options) {
			opts.Resumer = &fakeResumer{onCall: func(domain.Task, string) error {
				return errors.New("resume failed")
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceHarness(t, tc.set)
			id := seedVerifying(t, h, sampleAction(1))
			if _, err := h.svc.ApplyVerifyFailure(ctx, id, ""); err == nil {
				t.Fatal("ApplyVerifyFailure succeeded without resumer")
			}
			task := h.task(t, id)
			if task.State != domain.StateFailed || task.Failed != domain.FailureSessionLost ||
				task.Message != "Failed: session_lost" {
				t.Fatalf("task = %+v", task)
			}
		})
	}
}

type captureSink struct{ events []ops.Event }

func (c *captureSink) Emit(ev ops.Event) { c.events = append(c.events, ev) }

func TestVerifyRestartEmitsObserverEvent(t *testing.T) {
	sink := &captureSink{}
	h := newServiceHarness(t, func(opts *Options) { opts.Observer = sink })
	id := seedVerifying(t, h, sampleAction(1))
	restart, err := h.svc.ApplyVerifyFailure(context.Background(), id, domain.FailureLLMError)
	if err != nil || !restart {
		t.Fatalf("restart=%v err=%v", restart, err)
	}
	if len(sink.events) != 1 || sink.events[0].Phase != "verify_restart" ||
		sink.events[0].Detail != string(domain.FailureLLMError) {
		t.Fatalf("events = %+v", sink.events)
	}
}

type recordingMemory struct{ notes []memory.Note }

func (m *recordingMemory) Notes(string, int) ([]memory.Note, error) { return m.notes, nil }
func (m *recordingMemory) Add(note memory.Note) error {
	m.notes = append(m.notes, note)
	return nil
}
func (m *recordingMemory) HostKey(string) (string, bool, error) { return "", false, nil }
func (m *recordingMemory) PinHostKey(string, string) error      { return nil }

func TestVerifyRejectionWritesMemoryNote(t *testing.T) {
	mem := &recordingMemory{}
	h := newServiceHarness(t, func(opts *Options) {
		opts.Memory = mem
		opts.TargetHost = "target"
	})
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(context.Background(), id, domain.Verdict{
		Round: 1, OK: false, Remarks: "service still down",
		Checks: []domain.Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(mem.notes) != 1 || mem.notes[0].Source != memory.SourceCode ||
		mem.notes[0].Scope != memory.ScopeServer || mem.notes[0].Host != "target" ||
		!strings.Contains(mem.notes[0].Text, "service still down") ||
		!strings.Contains(mem.notes[0].Text, "nginx active") {
		t.Fatalf("notes = %+v", mem.notes)
	}
}

func TestApplyVerifyOutcomeRoutesVerdictAndFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("verdict applied", func(t *testing.T) {
		h := newServiceHarness(t, nil)
		id := seedVerifying(t, h, sampleAction(1))
		verdict := domain.Verdict{Round: 1, OK: true, Checks: []domain.Check{
			{Name: "c", Expected: "a", Actual: "a", Pass: true},
		}}
		restart, err := h.svc.ApplyVerifyOutcome(ctx, id, core.SessionResult{Status: core.StatusSucceeded}, &verdict)
		if err != nil || restart || h.task(t, id).State != domain.StateDone {
			t.Fatalf("restart=%v err=%v task=%+v", restart, err, h.task(t, id))
		}
	})
	t.Run("budget failure", func(t *testing.T) {
		resumer := &fakeResumer{}
		h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
		id := seedVerifying(t, h, sampleAction(1))
		restart, err := h.svc.ApplyVerifyOutcome(ctx, id, core.SessionResult{
			Status: core.StatusFailed, Reason: core.StopReasonBudget, BudgetResource: core.ResourceTurns,
		}, nil)
		if err != nil || restart {
			t.Fatalf("restart=%v err=%v", restart, err)
		}
		task := h.task(t, id)
		if task.State != domain.StateInvestigating || task.Verdict == nil ||
			!strings.Contains(task.Verdict.Remarks, "budget_turns") || len(resumer.calls) != 1 {
			t.Fatalf("task=%+v calls=%+v", task, resumer.calls)
		}
	})
	t.Run("llm error first restarts", func(t *testing.T) {
		h := newServiceHarness(t, nil)
		id := seedVerifying(t, h, sampleAction(1))
		restart, err := h.svc.ApplyVerifyOutcome(ctx, id, core.SessionResult{
			Status: core.StatusFailed, Reason: core.StopReasonLLMError,
		}, nil)
		if err != nil || !restart || !h.task(t, id).VerifyRestarted {
			t.Fatalf("restart=%v err=%v task=%+v", restart, err, h.task(t, id))
		}
	})
	t.Run("succeeded without verdict rejects", func(t *testing.T) {
		resumer := &fakeResumer{}
		h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
		id := seedVerifying(t, h, sampleAction(1))
		restart, err := h.svc.ApplyVerifyOutcome(ctx, id, core.SessionResult{Status: core.StatusSucceeded}, nil)
		if err != nil || restart {
			t.Fatalf("restart=%v err=%v", restart, err)
		}
		task := h.task(t, id)
		if task.State != domain.StateInvestigating || task.Verdict == nil ||
			task.Verdict.Remarks != "verdict was not submitted" || len(resumer.calls) != 1 {
			t.Fatalf("task=%+v calls=%+v", task, resumer.calls)
		}
	})
}

func TestSaveSessionIDsGoesThroughActor(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, domain.EventModelAnswered, func(next *domain.Task) error {
		next.VerifyRound = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	task, err := h.svc.SaveVerifySessionIDs(ctx, id, "sess-v", "conv-v")
	if err != nil {
		t.Fatal(err)
	}
	if task.VerifySessionID != "sess-v" || task.VerifyConversationID != "conv-v" ||
		task.VerifyRound != 1 || task.State != domain.StateVerifying {
		t.Fatalf("task = %+v", task)
	}
	opsTask, err := h.svc.SaveOpsSessionIDs(ctx, id, "sess-o", "conv-o")
	if err != nil {
		t.Fatal(err)
	}
	if opsTask.OpsSessionID != "sess-o" || opsTask.OpsConversationID != "conv-o" ||
		opsTask.VerifySessionID != "sess-v" {
		t.Fatalf("ops task = %+v", opsTask)
	}
	if err := h.svc.FailTask(ctx, id, domain.FailureSessionLost); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SaveVerifySessionIDs(ctx, id, "late", "late-conv"); err == nil {
		t.Fatal("terminal task accepted session ids")
	}
}
