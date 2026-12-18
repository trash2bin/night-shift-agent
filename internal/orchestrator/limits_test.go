// limits_test.go: тесты лимитов оркестратора, активного времени, бюджетов и раундов проверки.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func validServiceOptions(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	taskStore, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return Options{
		Store:   taskStore,
		Journal: writer,
		Limits:  Limits{PlansPerTask: 10, Replies: 20, VerifyRounds: 3, TaskTimeout: time.Hour},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestNewServiceValidatesLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Limits)
		want   string
	}{
		{"plans zero", func(l *Limits) { l.PlansPerTask = 0 }, "plans_per_task"},
		{"plans below -1", func(l *Limits) { l.PlansPerTask = -2 }, "plans_per_task"},
		{"replies zero", func(l *Limits) { l.Replies = 0 }, "replies"},
		{"verify zero", func(l *Limits) { l.VerifyRounds = 0 }, "verify_rounds"},
		{"timeout zero", func(l *Limits) { l.TaskTimeout = 0 }, "task_timeout"},
		{"timeout negative", func(l *Limits) { l.TaskTimeout = -time.Second }, "task_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := validServiceOptions(t)
			tc.mutate(&opts.Limits)
			if _, err := NewService(opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewService error = %v, want mention %q", err, tc.want)
			}
		})
	}
	opts := validServiceOptions(t)
	opts.Limits.PlansPerTask = -1
	opts.Limits.Replies = -1
	opts.Limits.VerifyRounds = -1
	if _, err := NewService(opts); err != nil {
		t.Fatalf("valid limits with -1 rejected: %v", err)
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeTimers подменяет таймеры task_timeout: тест сам решает, когда они сработают.
type fakeTimers struct {
	mu      sync.Mutex
	current chan time.Time
	stopped bool
}

func newFakeTimers() *fakeTimers {
	return &fakeTimers{}
}

func (f *fakeTimers) After(time.Duration) (<-chan time.Time, func()) {
	ch := make(chan time.Time, 1)
	f.mu.Lock()
	f.current = ch
	f.stopped = false
	f.mu.Unlock()
	return ch, func() {
		f.mu.Lock()
		if f.current == ch {
			f.stopped = true
		}
		f.mu.Unlock()
	}
}

func (f *fakeTimers) active() (chan time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current, f.current != nil && !f.stopped
}

func (f *fakeTimers) wait(t *testing.T) chan time.Time {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ch, ok := f.active(); ok {
			return ch
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no active task timer")
	return nil
}

func newTimeoutHarness(t *testing.T, timeout time.Duration) (*serviceHarness, *fakeClock, *fakeTimers) {
	t.Helper()
	clock := newFakeClock()
	timers := newFakeTimers()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Now = clock.Now
		opts.After = timers.After
		opts.Limits.TaskTimeout = timeout
	})
	h.timersRef = timers
	return h, clock, timers
}

func fireTimer(t *testing.T, clock *fakeClock, timers *fakeTimers, elapsed time.Duration) {
	t.Helper()
	clock.Advance(elapsed)
	ch := timers.wait(t)
	ch <- clock.Now()
}

func TestActiveTimeAccountingAndPause(t *testing.T) {
	clock := newFakeClock()
	timers := newFakeTimers()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Now = clock.Now
		opts.After = timers.After
		opts.Limits.TaskTimeout = time.Hour
	})
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.ActiveMS != 0 || !task.ActiveSince.Equal(clock.Now()) {
		t.Fatalf("created task active fields = %+v", task)
	}
	clock.Advance(10 * time.Second)
	if err := h.svc.ApplyQuestion(ctx, id, core.Interaction{
		Kind: core.InteractionKindQuestion, Title: "Which unit?",
	}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateAwaitingReply || task.ActiveMS != 10_000 || !task.ActiveSince.IsZero() {
		t.Fatalf("task after pause = %+v", task)
	}
	clock.Advance(5 * time.Minute)
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	task = h.task(t, id)
	if task.State != domain.StateInvestigating || task.ActiveMS != 10_000 || task.ActiveSince.IsZero() {
		t.Fatalf("task after resume = %+v", task)
	}
	clock.Advance(7 * time.Second)
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	clock.Advance(3 * time.Second)
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{Round: 1, OK: false, Remarks: "fix"}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(4 * time.Second)
	if err := h.svc.ApplyOpsResult(ctx, id, core.SessionResult{
		Status: core.StatusFailed, Reason: core.StopReasonBudget, BudgetResource: core.ResourceTurns,
	}); err != nil {
		t.Fatal(err)
	}
	task = h.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureBudgetTurns ||
		task.ActiveMS != 24_000 || !task.ActiveSince.IsZero() {
		t.Fatalf("task after active accounting = %+v", task)
	}
}

func waitForTask(t *testing.T, h *serviceHarness, id domain.TaskID, check func(domain.Task) bool) domain.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last domain.Task
	for time.Now().Before(deadline) {
		last = h.task(t, id)
		if check(last) {
			return last
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach expected state, last = %+v", id, last)
	return domain.Task{}
}

func TestTaskTimeoutInActiveState(t *testing.T) {
	h, clock, timers := newTimeoutHarness(t, time.Second)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	fireTimer(t, clock, timers, time.Second)
	task := waitForTask(t, h, id, func(task domain.Task) bool {
		return task.State == domain.StateFailed
	})
	if task.Failed != domain.FailureTimeout || task.FailedFrom != domain.StateInvestigating ||
		task.Message != "Failed: timeout" || task.ActiveMS != 1000 || !task.ActiveSince.IsZero() {
		t.Fatalf("timed out task = %+v", task)
	}
}

func TestTaskTimeoutPausesWhileWaitingForHuman(t *testing.T) {
	h, clock, timers := newTimeoutHarness(t, time.Second)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	timers.wait(t)
	if err := h.svc.ApplyQuestion(ctx, id, core.Interaction{
		Kind: core.InteractionKindQuestion, Title: "Which unit?",
	}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Second)
	task := h.task(t, id)
	if task.State != domain.StateAwaitingReply {
		t.Fatalf("task did not stay waiting for human: %+v", task)
	}
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	fireTimer(t, clock, timers, time.Second)
	task = waitForTask(t, h, id, func(task domain.Task) bool {
		return task.State == domain.StateFailed
	})
	if task.Failed != domain.FailureTimeout || task.FailedFrom != domain.StateInvestigating ||
		task.Message != "Failed: timeout" || task.ActiveMS != 1000 {
		t.Fatalf("task after resumed timeout = %+v", task)
	}
}

func TestTaskTimeoutPausesWhileAwaitingApproval(t *testing.T) {
	h, clock, timers := newTimeoutHarness(t, time.Second)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	clock.Advance(5 * time.Second)
	task := h.task(t, id)
	if task.State != domain.StateAwaitingApproval {
		t.Fatalf("task timed out while awaiting approval: %+v", task)
	}
	if err := h.svc.Approve(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	fireTimer(t, clock, timers, time.Second)
	task = waitForTask(t, h, id, func(task domain.Task) bool {
		return task.State == domain.StateFailed
	})
	if task.Failed != domain.FailureTimeout || task.FailedFrom != domain.StateInvestigating ||
		task.Message != "Failed: timeout" || task.ActiveMS != 1000 {
		t.Fatalf("task after approval timeout = %+v", task)
	}
}

func TestTaskTimeoutInExecutingReportsExecutedActions(t *testing.T) {
	h, clock, timers := newTimeoutHarness(t, time.Second)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	if err := h.svc.Approve(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = actor.Mutate(ctx, domain.EventExecuteAction, func(next *domain.Task) error {
		next.Pool[0].ExecutionsUsed = 1
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fireTimer(t, clock, timers, time.Second)
	task := waitForTask(t, h, id, func(task domain.Task) bool {
		return task.State == domain.StateFailed
	})
	if task.Failed != domain.FailureTimeout || task.FailedFrom != domain.StateExecuting ||
		task.Message != "Failed: timeout (1/1 actions executed)" || task.ActiveMS != 1000 {
		t.Fatalf("executing timeout task = %+v", task)
	}
}

func TestTimeoutCancelsExecutionContext(t *testing.T) {
	h, clock, timers := newTimeoutHarness(t, time.Second)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	execCtx, cancel := actor.ExecutionContext(ctx)
	defer cancel()
	fireTimer(t, clock, timers, time.Second)
	select {
	case <-execCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("execution context was not canceled on task timeout")
	}
	if task := h.task(t, id); task.State != domain.StateFailed || task.Failed != domain.FailureTimeout {
		t.Fatalf("task after timeout = %+v", task)
	}
}

func TestRestoredActiveTimeSkipsDowntime(t *testing.T) {
	dir := t.TempDir()
	taskStore, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	clock := newFakeClock()
	t0 := clock.Now().Add(-time.Hour)
	task := domain.Task{
		ID:          "7",
		Text:        "fix",
		State:       domain.StateInvestigating,
		Message:     "Investigating: task 7 is in progress",
		ActiveMS:    200,
		ActiveSince: t0,
		UpdatedAt:   t0.Add(100 * time.Millisecond),
	}
	if err := taskStore.Save(task); err != nil {
		t.Fatal(err)
	}
	timers := newFakeTimers()
	svc, err := NewService(Options{
		Store:   taskStore,
		Journal: writer,
		Limits:  Limits{PlansPerTask: 10, Replies: 20, VerifyRounds: 3, TaskTimeout: time.Second},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:     clock.Now,
		After:   timers.After,
	})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := svc.actor("7")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := actor.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ActiveMS != 300 || !snapshot.ActiveSince.Equal(clock.Now()) {
		t.Fatalf("restored active fields = active_ms %d active_since %v", snapshot.ActiveMS, snapshot.ActiveSince)
	}
	// Остаток — 700ms, а не полный task_timeout и не отрицательное значение из-за простоя.
	clock.Advance(700 * time.Millisecond)
	ch := timers.wait(t)
	ch <- clock.Now()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := taskStore.Get("7")
		if err != nil {
			t.Fatal(err)
		}
		if current.State == domain.StateFailed {
			if current.Failed != domain.FailureTimeout || current.ActiveMS != 1000 {
				t.Fatalf("task after restored timeout = %+v", current)
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("restored task did not time out at remaining active time")
}

func TestApplyVerifyStartedEnforcesVerifyRounds(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.VerifyRounds = 2
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
			t.Fatalf("round %d start: %v", round, err)
		}
		task := h.task(t, id)
		if task.State != domain.StateVerifying || task.VerifyRound != round ||
			task.Message != fmt.Sprintf("Verifying task %s, round %d", id, round) {
			t.Fatalf("task after verify start %d = %+v", round, task)
		}
		if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
			Round: round, OK: false, Remarks: "still broken",
		}); err != nil {
			t.Fatal(err)
		}
	}
	task := h.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureVerifyRounds ||
		task.VerifyRound != 2 || task.Message != "Failed: verify_rounds" ||
		task.Verdict == nil || task.Verdict.Round != 2 || task.Verdict.Remarks != "still broken" {
		t.Fatalf("task after verify rounds limit = %+v", task)
	}
}

func TestVerifyRoundsCounterIsMonotonic(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.VerifyRounds = 3
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{Round: 0, OK: false, Remarks: "no round"}); err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.VerifyRound != 1 || task.Verdict == nil || task.Verdict.Round != 1 {
		t.Fatalf("zero round verdict = %+v", task)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{Round: 1, OK: false, Remarks: "stale round"}); err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.VerifyRound != 2 || task.State != domain.StateInvestigating {
		t.Fatalf("stale round verdict = %+v", task)
	}
}

func TestApplyVerifyStartedRejectsRoundAtLimit(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.VerifyRounds = 2
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.VerifyRound = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err = h.svc.ApplyVerifyStarted(ctx, id)
	if err == nil || !strings.HasPrefix(err.Error(), "verify_rounds:") {
		t.Fatalf("verify start at limit error = %v", err)
	}
	task := h.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureVerifyRounds ||
		task.Message != "Failed: verify_rounds" || task.VerifyRound != 2 {
		t.Fatalf("task after verify start at limit = %+v", task)
	}
}

func TestApplyVerifyStartedUnlimitedWithMinusOne(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.VerifyRounds = -1
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 4; round++ {
		if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
			t.Fatalf("unlimited round %d: %v", round, err)
		}
		if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
			Round: round, OK: false, Remarks: "again",
		}); err != nil {
			t.Fatal(err)
		}
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.VerifyRound != 4 || task.Failed != "" {
		t.Fatalf("task after unlimited rounds = %+v", task)
	}
}

func TestApplyOpsResultBudgetsAndFinalText(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, nil)
	for _, tc := range []struct {
		resource core.BudgetResource
		want     domain.FailureReason
	}{
		{core.ResourceTurns, domain.FailureBudgetTurns},
		{core.ResourceToolCalls, domain.FailureBudgetToolCalls},
		{core.ResourceCost, domain.FailureBudgetCost},
		{core.ResourceDuration, domain.FailureBudgetDuration},
	} {
		t.Run(string(tc.resource), func(t *testing.T) {
			id, err := h.svc.Create(ctx, "fix")
			if err != nil {
				t.Fatal(err)
			}
			err = h.svc.ApplyOpsResult(ctx, id, core.SessionResult{
				Status: core.StatusFailed, Reason: core.StopReasonBudget, BudgetResource: tc.resource,
			})
			if err != nil {
				t.Fatal(err)
			}
			task := h.task(t, id)
			if task.State != domain.StateFailed || task.Failed != tc.want ||
				task.Message != "Failed: "+string(tc.want) {
				t.Fatalf("task after budget %s = %+v", tc.resource, task)
			}
		})
	}
	t.Run("llm error", func(t *testing.T) {
		id, err := h.svc.Create(ctx, "fix")
		if err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyOpsResult(ctx, id, core.SessionResult{
			Status: core.StatusFailed, Reason: core.StopReasonLLMError,
		}); err != nil {
			t.Fatal(err)
		}
		task := h.task(t, id)
		if task.State != domain.StateFailed || task.Failed != domain.FailureLLMError ||
			task.Message != "Failed: llm_error" {
			t.Fatalf("task after llm error = %+v", task)
		}
	})
	t.Run("final text starts verifying", func(t *testing.T) {
		id, err := h.svc.Create(ctx, "fix")
		if err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyOpsResult(ctx, id, core.SessionResult{Status: core.StatusSucceeded}); err != nil {
			t.Fatal(err)
		}
		task := h.task(t, id)
		if task.State != domain.StateVerifying ||
			task.Message != fmt.Sprintf("Verifying task %s, round 1", id) {
			t.Fatalf("task after final answer = %+v", task)
		}
		if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{Round: 1, OK: true}); err != nil {
			t.Fatal(err)
		}
		if task := h.task(t, id); task.State != domain.StateDone {
			t.Fatalf("task after passed verdict = %+v", task)
		}
	})
	t.Run("late result on terminal task ignored", func(t *testing.T) {
		id, err := h.svc.Create(ctx, "fix")
		if err != nil {
			t.Fatal(err)
		}
		if err := h.svc.FailTask(ctx, id, domain.FailureInterrupted); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyOpsResult(ctx, id, core.SessionResult{Status: core.StatusSucceeded}); err != nil {
			t.Fatalf("late result error = %v", err)
		}
		if task := h.task(t, id); task.State != domain.StateFailed ||
			task.Failed != domain.FailureInterrupted {
			t.Fatalf("terminal task changed by late result: %+v", task)
		}
	})
	t.Run("final text while not active is rejected", func(t *testing.T) {
		id, err := h.svc.Create(ctx, "fix")
		if err != nil {
			t.Fatal(err)
		}
		h.setAwaitingReply(t, id, "Which unit?")
		err = h.svc.ApplyOpsResult(ctx, id, core.SessionResult{Status: core.StatusSucceeded})
		if err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Fatalf("final text in awaiting_reply = %v", err)
		}
		if task := h.task(t, id); task.State != domain.StateAwaitingReply {
			t.Fatalf("task after forbidden result = %+v", task)
		}
	})
}

func TestRepliesUnlimitedWithMinusOne(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.Replies = -1
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		h.setAwaitingReply(t, id, "More info?")
		if err := h.svc.Reply(ctx, id, "answer"); err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Replies != 3 || task.Failed != "" {
		t.Fatalf("task after unlimited replies = %+v", task)
	}
}

func TestFailureReasonFromError(t *testing.T) {
	for _, resource := range []core.BudgetResource{
		core.ResourceTurns, core.ResourceToolCalls, core.ResourceCost, core.ResourceDuration,
	} {
		_, ok := failureReasonFromError(fmt.Errorf("wrapped: %w", &core.BudgetExhausted{Resource: resource}))
		if !ok {
			t.Fatalf("BudgetExhausted %s not mapped", resource)
		}
	}
	if reason, ok := failureReasonFromError(fmt.Errorf("ssh: %w", target.ErrHostKeyMismatch)); !ok ||
		reason != domain.FailureHostKeyMismatch {
		t.Fatalf("host key mismatch mapping = %q, %v", reason, ok)
	}
	if _, ok := failureReasonFromError(errors.New("other")); ok {
		t.Fatal("unrelated error mapped to failure reason")
	}
}
