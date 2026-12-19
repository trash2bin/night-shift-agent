// recovery_test.go: тесты восстановления задач из файлов состояния и рестарта оркестратора.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

func newServiceHarnessAt(
	t *testing.T,
	dir string,
	agent *fakeAgent,
	mutate func(*Options),
) *serviceHarness {
	t.Helper()
	taskStore, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	opts := Options{
		Store:   taskStore,
		Journal: writer,
		Agent:   agent,
		Resumer: noopResumer{},
		Limits:  Limits{PlansPerTask: 10, Replies: 20, VerifyRounds: 3, TaskTimeout: time.Hour},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if mutate != nil {
		mutate(&opts)
	}
	svc, err := NewService(opts)
	if err != nil {
		t.Fatal(err)
	}
	return &serviceHarness{
		svc: svc, store: taskStore, agent: agent, journal: writer,
		journalPath: journalPath, limits: opts.Limits,
	}
}

func planWithActions(id domain.TaskID, seq int, actions ...domain.Action) domain.Plan {
	return domain.Plan{
		ID:       domain.PlanID(id, seq),
		Task:     id,
		Summary:  "Fix nginx config and restart",
		Risk:     domain.RiskHigh,
		Actions:  actions,
		PlanHash: domain.HashActions(actions),
	}
}

func setTaskFields(t *testing.T, h *serviceHarness, id domain.TaskID, fn func(*domain.Task) error) {
	t.Helper()
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(context.Background(), "", fn); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryExecutingFailsInterruptedAndStopsSession(t *testing.T) {
	ctx := context.Background()
	h1 := newServiceHarness(t, nil)
	id, err := h1.svc.Create(ctx, "restart nginx")
	if err != nil {
		t.Fatal(err)
	}
	plan := planWithActions(id, 1, sampleAction(1), sampleAction(2))
	h1.seedAwaitingPlan(t, id, plan)
	setTaskFields(t, h1, id, func(task *domain.Task) error {
		task.OpsSessionID = "sess-ops"
		task.OpsConversationID = "conv-7"
		return nil
	})
	if err := h1.svc.Approve(ctx, id, "go"); err != nil {
		t.Fatal(err)
	}
	actor, err := h1.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, domain.EventExecuteAction, func(next *domain.Task) error {
		next.Message = ""
		next.Pool[0].ExecutionsUsed = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	agent2 := &fakeAgent{}
	var released []domain.TaskID
	h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, func(opts *Options) {
		opts.ReleaseLock = func(ctx context.Context, id domain.TaskID) error {
			released = append(released, id)
			return nil
		}
	})

	task := h2.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureInterrupted ||
		task.FailedFrom != domain.StateExecuting ||
		task.Message != "Failed: interrupted (1/2 actions executed)" {
		t.Fatalf("task after restart in executing = %+v", task)
	}
	if task.Plan == nil || len(task.Plan.Actions) != 2 || len(task.Pool) != 2 ||
		task.Pool[0].ExecutionsUsed != 1 || task.Pool[1].ExecutionsUsed != 0 ||
		task.Draft != nil || task.OpsSessionID != "sess-ops" || task.OpsConversationID != "conv-7" {
		t.Fatalf("persisted plan/pool/session not preserved: %+v", task)
	}
	attachIDs, _ := agent2.attachCalls()
	if len(attachIDs) != 0 {
		t.Fatalf("executing task must not attach ops session: %v", attachIDs)
	}
	stopIDs, stopUsers := agent2.stopCalls()
	if len(stopIDs) != 1 || stopIDs[0] != "sess-ops" || stopUsers[0] != ops.UserID {
		t.Fatalf("stop calls = %v/%v, want sess-ops/%s", stopIDs, stopUsers, ops.UserID)
	}
	if len(released) != 1 || released[0] != id {
		t.Fatalf("released locks = %v, want [%s]", released, id)
	}
	events := h2.events(t)
	if len(events) < 2 {
		t.Fatalf("journal events = %+v", events)
	}
	last, prev := events[len(events)-1], events[len(events)-2]
	if prev.Type != journal.TypeTask || prev.Content != "state=failed" ||
		last.Type != journal.TypeResult || !strings.Contains(last.Content, `"interrupted"`) {
		t.Fatalf("journal tail = %+v / %+v", prev, last)
	}
	if err := h2.svc.Approve(ctx, id, ""); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("approve after interrupted recovery = %v", err)
	}
}

func TestRecoveryInvestigatingAttachesAndContinuesDraft(t *testing.T) {
	ctx := context.Background()
	clock := newFakeClock()
	h1 := newServiceHarness(t, func(opts *Options) {
		opts.Now = clock.Now
	})
	id, err := h1.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := h1.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-7"
		next.OpsConversationID = "conv-7"
		next.Draft = &domain.Draft{
			Title:    "restart nginx",
			Actions:  []domain.Action{sampleAction(1)},
			AddCalls: 1,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(100 * time.Millisecond)
	if _, err := actor.Mutate(ctx, "", func(next *domain.Task) error { return nil }); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Hour)

	agent2 := &fakeAgent{
		attachFn: func(sessionID, userID string) (core.Session, error) {
			return core.Session{ID: sessionID, ConversationID: "conv-7"}, nil
		},
	}
	timers := newFakeTimers()
	h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, func(opts *Options) {
		opts.Now = clock.Now
		opts.After = timers.After
	})

	attachIDs, attachUsers := agent2.attachCalls()
	if len(attachIDs) != 1 || attachIDs[0] != "sess-7" || attachUsers[0] != ops.UserID {
		t.Fatalf("attach calls = %v/%v, want sess-7/%s", attachIDs, attachUsers, ops.UserID)
	}
	task := h2.task(t, id)
	if task.State != domain.StateInvestigating || task.OpsSessionID != "sess-7" ||
		task.OpsConversationID != "conv-7" || task.Draft == nil ||
		task.Draft.Title != "restart nginx" || task.Draft.AddCalls != 1 ||
		len(task.Draft.Actions) != 1 || task.ActiveMS != 100 ||
		!task.ActiveSince.Equal(clock.Now()) ||
		task.Message != "Investigating: task 1 is in progress" {
		t.Fatalf("restored investigating task = %+v", task)
	}
	timers.wait(t)

	actor2, err := h2.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor2.Mutate(ctx, "", func(next *domain.Task) error {
		next.Draft.Actions = append(next.Draft.Actions, sampleAction(2))
		next.Draft.AddCalls++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	task = h2.task(t, id)
	if task.Draft == nil || task.Draft.AddCalls != 2 || len(task.Draft.Actions) != 2 ||
		task.Draft.Title != "restart nginx" || task.Draft.Actions[1].Index != 2 {
		t.Fatalf("continued draft = %+v", task.Draft)
	}
}

func TestRecoveryInvestigatingAttachFailureFailsTask(t *testing.T) {
	ctx := context.Background()
	h1 := newServiceHarness(t, nil)
	id, err := h1.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	setTaskFields(t, h1, id, func(task *domain.Task) error {
		task.OpsSessionID = "sess-7"
		task.OpsConversationID = "conv-7"
		task.Draft = &domain.Draft{Title: "restart nginx", Actions: []domain.Action{sampleAction(1)}}
		return nil
	})
	agent2 := &fakeAgent{
		attachFn: func(sessionID, userID string) (core.Session, error) {
			return core.Session{}, errors.New("session is gone")
		},
	}
	h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, nil)
	task := h2.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureSessionLost ||
		task.FailedFrom != domain.StateInvestigating || task.Draft != nil ||
		task.Message != "Failed: session_lost" {
		t.Fatalf("task after failed attach = %+v", task)
	}
	attachIDs, attachUsers := agent2.attachCalls()
	if len(attachIDs) != 1 || attachIDs[0] != "sess-7" || attachUsers[0] != ops.UserID {
		t.Fatalf("attach calls = %v/%v", attachIDs, attachUsers)
	}
	events := h2.events(t)
	last := events[len(events)-1]
	if last.Type != journal.TypeResult || !strings.Contains(last.Content, `"session_lost"`) {
		t.Fatalf("last journal event = %+v", last)
	}
}

func TestRecoveryInvestigatingWithoutSessionIDFailsWhenAgentConfigured(t *testing.T) {
	ctx := context.Background()
	h1 := newServiceHarness(t, nil)
	id, err := h1.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	agent2 := &fakeAgent{}
	h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, nil)
	task := h2.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureSessionLost {
		t.Fatalf("task without session id = %+v", task)
	}
	attachIDs, _ := agent2.attachCalls()
	if len(attachIDs) != 0 {
		t.Fatalf("Attach called with empty session id: %v", attachIDs)
	}
}

func TestRecoveryVerifyingAttachesOrFallsBackToInvestigating(t *testing.T) {
	ctx := context.Background()
	seedVerifying := func(t *testing.T, withSession bool) (*serviceHarness, domain.TaskID) {
		t.Helper()
		h := newServiceHarness(t, nil)
		id, err := h.svc.Create(ctx, "fix nginx")
		if err != nil {
			t.Fatal(err)
		}
		plan := samplePlan(id, 1, sampleAction(1))
		h.seedAwaitingPlan(t, id, plan)
		if err := h.svc.Approve(ctx, id, "go"); err != nil {
			t.Fatal(err)
		}
		previous := &domain.Verdict{
			Round: 1, OK: false,
			Checks:  []domain.Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}},
			Remarks: "previous round failed",
		}
		setTaskFields(t, h, id, func(task *domain.Task) error {
			task.VerifyRound = 1
			task.Verdict = previous
			if withSession {
				task.VerifySessionID = "sess-verify"
				task.VerifyConversationID = "conv-verify"
			}
			return nil
		})
		if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.ApplyVerifyStarted(ctx, id); err != nil {
			t.Fatal(err)
		}
		return h, id
	}

	t.Run("attach succeeds and keeps verifying", func(t *testing.T) {
		h1, id := seedVerifying(t, true)
		before := len(h1.events(t))
		agent2 := &fakeAgent{
			attachFn: func(sessionID, userID string) (core.Session, error) {
				return core.Session{ID: sessionID, ConversationID: "conv-verify"}, nil
			},
		}
		h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, nil)
		attachIDs, attachUsers := agent2.attachCalls()
		if len(attachIDs) != 1 || attachIDs[0] != "sess-verify" || attachUsers[0] != ops.UserID {
			t.Fatalf("attach calls = %v/%v", attachIDs, attachUsers)
		}
		task := h2.task(t, id)
		if task.State != domain.StateVerifying || task.VerifyRound != 2 ||
			task.VerifySessionID != "sess-verify" || task.VerifyConversationID != "conv-verify" ||
			task.Verdict == nil || len(task.Verdict.Checks) != 1 || task.Verdict.OK ||
			task.Plan == nil || task.Decision == nil || len(task.Pool) != 1 ||
			task.Message != "Verifying plan 1-1, round 2" {
			t.Fatalf("restored verifying task = %+v", task)
		}
		if after := len(h2.events(t)); after != before {
			t.Fatalf("successful verifying recovery appends journal events: %d -> %d", before, after)
		}
	})

	t.Run("attach failure falls back to investigating and resumes ops", func(t *testing.T) {
		h1, id := seedVerifying(t, true)
		agent2 := &fakeAgent{
			attachFn: func(sessionID, userID string) (core.Session, error) {
				return core.Session{}, errors.New("verify session expired")
			},
		}
		resumer := &fakeResumer{}
		h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, func(opts *Options) {
			opts.Resumer = resumer
		})
		attachIDs, attachUsers := agent2.attachCalls()
		if len(attachIDs) != 1 || attachIDs[0] != "sess-verify" || attachUsers[0] != ops.UserID {
			t.Fatalf("attach calls = %v/%v", attachIDs, attachUsers)
		}
		task := h2.task(t, id)
		if task.State != domain.StateInvestigating || task.VerifyRound != 2 ||
			task.Plan == nil || task.Decision == nil || len(task.Pool) != 1 ||
			task.Verdict == nil || task.Verdict.OK ||
			task.Message != "Investigating: task 1 is in progress" {
			t.Fatalf("task after verify attach failure = %+v", task)
		}
		events := h2.events(t)
		last := events[len(events)-1]
		if last.Type != journal.TypeTask || last.Content != "state=investigating" {
			t.Fatalf("last journal event = %+v", last)
		}
		for _, ev := range events {
			if ev.Type == journal.TypeResult && strings.Contains(ev.Content, `"failed"`) {
				t.Fatalf("verify fallback must not fail task: %+v", ev)
			}
		}
		if len(resumer.calls) != 1 || resumer.calls[0].ID != id ||
			resumer.msgs[0] != verify.InterruptedMessage() {
			t.Fatalf("resume calls = %+v msgs = %+v", resumer.calls, resumer.msgs)
		}
	})

	t.Run("missing verify session id falls back without attach", func(t *testing.T) {
		h1, id := seedVerifying(t, false)
		agent2 := &fakeAgent{}
		resumer := &fakeResumer{}
		h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, func(opts *Options) {
			opts.Resumer = resumer
		})
		attachIDs, _ := agent2.attachCalls()
		if len(attachIDs) != 0 {
			t.Fatalf("Attach called with empty verify session id: %v", attachIDs)
		}
		task := h2.task(t, id)
		if task.State != domain.StateInvestigating || task.VerifyRound != 2 {
			t.Fatalf("task after missing verify session = %+v", task)
		}
		if len(resumer.calls) != 1 || resumer.msgs[0] != verify.InterruptedMessage() {
			t.Fatalf("resume calls = %+v msgs = %+v", resumer.calls, resumer.msgs)
		}
	})
}

func TestRecoveryParkedTasksAcrossTwoOrchestrators(t *testing.T) {
	ctx := context.Background()
	h1 := newServiceHarness(t, nil)
	approveID, err := h1.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	replyID, err := h1.svc.Create(ctx, "where are logs")
	if err != nil {
		t.Fatal(err)
	}
	doneID, err := h1.svc.Create(ctx, "already done")
	if err != nil {
		t.Fatal(err)
	}
	plan := samplePlan(approveID, 1, sampleAction(1))
	h1.seedAwaitingPlan(t, approveID, plan)
	setTaskFields(t, h1, approveID, func(task *domain.Task) error {
		task.OpsSessionID = "sess-approve"
		task.OpsConversationID = "conv-1"
		return nil
	})
	if err := h1.svc.Reply(ctx, approveID, "check config"); err != nil {
		t.Fatal(err)
	}
	setTaskFields(t, h1, replyID, func(task *domain.Task) error {
		task.OpsSessionID = "sess-reply"
		task.OpsConversationID = "conv-2"
		return nil
	})
	h1.setAwaitingReply(t, replyID, "Where are logs?")
	setTaskFields(t, h1, doneID, func(task *domain.Task) error {
		task.OpsSessionID = "sess-done"
		return nil
	})
	if err := h1.svc.ApplyModelAnswered(ctx, doneID); err != nil {
		t.Fatal(err)
	}
	if err := h1.svc.ApplyVerdict(ctx, doneID, domain.Verdict{
		Round: 1, OK: true,
		Checks: []domain.Check{{Name: "done check", Expected: "ok", Actual: "ok", Pass: true}},
	}); err != nil {
		t.Fatal(err)
	}
	wantApproval := h1.task(t, approveID)
	wantReply := h1.task(t, replyID)
	wantDone := h1.task(t, doneID)

	interaction := &core.Interaction{
		ID:   "ask-1",
		Kind: core.InteractionKindQuestion,
		FreeText: []core.FreeTextQuestion{
			{ID: "q1", Title: "Where are logs?", Required: true},
		},
	}
	deliveredID := ""
	agent2 := &fakeAgent{
		state: core.SessionState{
			ID: "sess-reply", UserID: ops.UserID, ConversationID: "conv-2",
			Status: core.StatusWaiting, PendingInput: interaction,
		},
		attachFn: func(sessionID, userID string) (core.Session, error) {
			switch sessionID {
			case "sess-approve":
				return core.Session{ID: sessionID, ConversationID: "conv-1"}, nil
			case "sess-reply":
				deliveredID = interaction.ID
				events := make(chan core.Event, 1)
				events <- core.Event{Kind: core.EventInteraction, Interaction: interaction}
				close(events)
				return core.Session{ID: sessionID, ConversationID: "conv-2", Events: events}, nil
			default:
				return core.Session{}, fmt.Errorf("unexpected session %s", sessionID)
			}
		},
		replyFn: func(reply core.Reply) error {
			if len(reply.Answers) == 0 && reply.Text != "" {
				return core.ErrInvalidReply
			}
			return nil
		},
	}
	h2 := newServiceHarnessAt(t, filepath.Dir(h1.journalPath), agent2, nil)

	attachIDs, attachUsers := agent2.attachCalls()
	if len(attachIDs) != 2 || attachIDs[0] != "sess-approve" || attachIDs[1] != "sess-reply" {
		t.Fatalf("attach calls = %v, want [sess-approve sess-reply]", attachIDs)
	}
	for _, user := range attachUsers {
		if user != ops.UserID {
			t.Fatalf("attach users = %v, want duty", attachUsers)
		}
	}
	if deliveredID != "ask-1" || agent2.state.PendingInput == nil ||
		agent2.state.PendingInput.ID != "ask-1" {
		t.Fatalf("redelivered pending input = %q/%+v, want ask-1", deliveredID, agent2.state.PendingInput)
	}

	restoredApproval := h2.task(t, approveID)
	if restoredApproval.State != domain.StateAwaitingApproval ||
		restoredApproval.Plan == nil || restoredApproval.Plan.PlanHash != wantApproval.Plan.PlanHash ||
		restoredApproval.PendingNote != "check config" ||
		restoredApproval.Message != wantApproval.Message {
		t.Fatalf("restored awaiting_approval = %+v", restoredApproval)
	}
	restoredReply := h2.task(t, replyID)
	if restoredReply.State != domain.StateAwaitingReply || restoredReply.AwaitText != "Where are logs?" ||
		restoredReply.Message != wantReply.Message {
		t.Fatalf("restored awaiting_reply = %+v", restoredReply)
	}
	restoredDone := h2.task(t, doneID)
	if restoredDone.State != domain.StateDone || restoredDone.Verdict == nil ||
		restoredDone.Verdict.Checks[0].Name != "done check" ||
		restoredDone.Message != wantDone.Message {
		t.Fatalf("restored done task = %+v", restoredDone)
	}

	if err := h2.svc.Approve(ctx, approveID, "looks good"); err != nil {
		t.Fatal(err)
	}
	afterApprove := h2.task(t, approveID)
	if afterApprove.State != domain.StateInvestigating || afterApprove.Decision == nil ||
		afterApprove.Decision.Decision != domain.DecisionApprove ||
		afterApprove.Decision.Note != "looks good\ncheck config" ||
		len(afterApprove.Pool) != 1 || afterApprove.Plan == nil ||
		afterApprove.Message != "Investigating: task 1 is in progress" {
		t.Fatalf("task after approve in second orchestrator = %+v", afterApprove)
	}
	if ids, _ := agent2.attachCalls(); len(ids) != 2 {
		t.Fatalf("approve triggered extra attach: %v", ids)
	}

	if err := h2.svc.Reply(ctx, replyID, "nginx"); err != nil {
		t.Fatal(err)
	}
	replies := agent2.replies()
	if len(replies) != 3 || replies[0].Payload == nil || replies[1].Text != "nginx" ||
		len(replies[2].Answers) != 1 || replies[2].Answers[0].QuestionID != "q1" ||
		replies[2].Answers[0].Text != "nginx" {
		t.Fatalf("agent replies after restart = %+v", replies)
	}
	afterReply := h2.task(t, replyID)
	if afterReply.State != domain.StateInvestigating || afterReply.Replies != 1 ||
		afterReply.AwaitText != "" || agent2.state.PendingInput.ID != "ask-1" {
		t.Fatalf("task after reply in second orchestrator = %+v", afterReply)
	}
}

func TestReplyAfterRestartAttachesDetachedAndPreservesPendingInput(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, nil)
	id, err := h.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	setTaskFields(t, h, id, func(task *domain.Task) error {
		task.OpsSessionID = "sess-9"
		task.OpsConversationID = "conv-9"
		return nil
	})
	h.setAwaitingReply(t, id, "Where are logs?")
	pending := &core.Interaction{
		ID:   "ask-7",
		Kind: core.InteractionKindQuestion,
		FreeText: []core.FreeTextQuestion{
			{ID: "q1", Title: "Where are logs?", Required: true},
		},
	}
	h.agent.state = core.SessionState{
		ID: "sess-9", UserID: ops.UserID, ConversationID: "conv-9",
		Status: core.StatusWaiting, PendingInput: pending,
	}
	attempts := 0
	h.agent.replyFn = func(reply core.Reply) error {
		attempts++
		switch attempts {
		case 1:
			return core.ErrSessionDetached
		case 2:
			return core.ErrInvalidReply
		default:
			return nil
		}
	}
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || h.agent.state.PendingInput == nil || h.agent.state.PendingInput.ID != "ask-7" {
		t.Fatalf("attempts=%d pending=%+v, want 3 and ask-7", attempts, h.agent.state.PendingInput)
	}
	attachIDs, attachUsers := h.agent.attachCalls()
	if len(attachIDs) != 1 || attachIDs[0] != "sess-9" || attachUsers[0] != ops.UserID {
		t.Fatalf("attach calls = %v/%v, want sess-9/%s", attachIDs, attachUsers, ops.UserID)
	}
	replies := h.agent.replies()
	if len(replies) != 3 || replies[0].Text != "nginx" || replies[1].Text != "nginx" ||
		len(replies[2].Answers) != 1 || replies[2].Answers[0].QuestionID != "q1" ||
		replies[2].Answers[0].Text != "nginx" {
		t.Fatalf("replies = %+v", replies)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Replies != 1 ||
		task.AwaitText != "" || task.Message != "Investigating: task 1 is in progress" {
		t.Fatalf("task after detached reply = %+v", task)
	}
}
