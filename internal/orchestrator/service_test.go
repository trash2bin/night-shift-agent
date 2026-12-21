// service_test.go: юнит-тесты TaskService, актора задачи, автомата и журнала переходов.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

type fakeAgent struct {
	mu          sync.Mutex
	calls       []core.Reply
	users       []string
	attaches    int
	attachIDs   []string
	attachUsers []string
	attachFn    func(sessionID, userID string) (core.Session, error)
	stopIDs     []string
	stopUsers   []string
	state       core.SessionState
	replyFn     func(core.Reply) error
}

func (f *fakeAgent) Reply(ctx context.Context, sessionID, userID string, reply core.Reply) error {
	f.mu.Lock()
	f.calls = append(f.calls, reply)
	f.users = append(f.users, userID)
	fn := f.replyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(reply)
	}
	return nil
}

func (f *fakeAgent) Attach(ctx context.Context, sessionID, userID string) (core.Session, error) {
	f.mu.Lock()
	f.attaches++
	f.attachIDs = append(f.attachIDs, sessionID)
	f.attachUsers = append(f.attachUsers, userID)
	fn := f.attachFn
	f.mu.Unlock()
	if fn != nil {
		return fn(sessionID, userID)
	}
	return core.Session{}, nil
}

func (f *fakeAgent) State(ctx context.Context, sessionID, userID string) (core.SessionState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}

func (f *fakeAgent) Stop(ctx context.Context, sessionID, userID string) error {
	f.mu.Lock()
	f.stopIDs = append(f.stopIDs, sessionID)
	f.stopUsers = append(f.stopUsers, userID)
	f.mu.Unlock()
	return nil
}

func (f *fakeAgent) replies() []core.Reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.Reply(nil), f.calls...)
}

func (f *fakeAgent) attachCalls() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.attachIDs...), append([]string(nil), f.attachUsers...)
}

func (f *fakeAgent) stopCalls() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stopIDs...), append([]string(nil), f.stopUsers...)
}

type noopResumer struct{}

func (noopResumer) ResumeOps(context.Context, domain.Task, string) error { return nil }

type serviceHarness struct {
	svc         *Service
	store       *store.TaskStore
	agent       *fakeAgent
	journal     *journal.Writer
	journalPath string
	limits      Limits
	timersRef   *fakeTimers
}

func newServiceHarness(t *testing.T, mutate func(*Options)) *serviceHarness {
	t.Helper()
	dir := t.TempDir()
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
	agent := &fakeAgent{}
	limits := Limits{PlansPerTask: 10, Replies: 20, VerifyRounds: 3, TaskTimeout: time.Hour}
	opts := Options{
		Store:   taskStore,
		Journal: writer,
		Agent:   agent,
		Resumer: noopResumer{},
		Limits:  limits,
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

func (h *serviceHarness) events(t *testing.T) []journal.Event {
	t.Helper()
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func (h *serviceHarness) task(t *testing.T, id domain.TaskID) domain.Task {
	t.Helper()
	task, err := h.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func sampleAction(index int) domain.Action {
	return domain.Action{
		Index:   index,
		Kind:    domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}},
		Reason:  "restart after config",
		Repeat:  1,
	}
}

func samplePlan(id domain.TaskID, seq int, action domain.Action) domain.Plan {
	actions := []domain.Action{action}
	return domain.Plan{
		ID:       domain.PlanID(id, seq),
		Task:     id,
		Summary:  "Fix nginx config and restart",
		Risk:     domain.RiskHigh,
		Actions:  actions,
		PlanHash: domain.HashActions(actions),
	}
}

// seedAwaitingPlan переводит задачу в awaiting_approval с готовым планом через актор.
func (h *serviceHarness) seedAwaitingPlan(t *testing.T, id domain.TaskID, plan domain.Plan) {
	t.Helper()
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = actor.Mutate(context.Background(), domain.EventFinishPlan, func(next *domain.Task) error {
		seq := next.PlansCount + 1
		planCopy := plan
		if planCopy.ID == "" {
			planCopy.ID = domain.PlanID(next.ID, seq)
		}
		next.Plan = &planCopy
		next.PlansCount = seq
		next.Draft = nil
		next.Decision = nil
		if next.OpsSessionID == "" {
			next.OpsSessionID = "sess-1"
		}
		next.Message = ""
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (h *serviceHarness) setAwaitingReply(t *testing.T, id domain.TaskID, text string) {
	t.Helper()
	if err := h.svc.ApplyQuestion(context.Background(), id, core.Interaction{
		Kind: core.InteractionKindQuestion, Title: text,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEventHistoryAndEventsAfter(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "check nginx")
	if err != nil {
		t.Fatal(err)
	}
	h.svc.publish(id, domain.TaskEvent{Event: domain.EventModel, Phase: "thinking", Detail: "first"})
	h.svc.publish(id, domain.TaskEvent{Event: domain.EventModel, Phase: "text", Detail: "second"})
	history, err := h.svc.EventHistory(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 3 || history[0].Event != domain.EventState ||
		history[1].Detail != "first" || history[2].Detail != "second" {
		t.Fatalf("history = %+v", history)
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := h.svc.EventsAfter(streamCtx, id, history[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		select {
		case ev := <-ch:
			if ev.Detail != history[i].Detail || ev.ID != history[i].ID {
				t.Fatalf("replayed event %d = %+v, want %+v", i, ev, history[i])
			}
		case <-time.After(time.Second):
			t.Fatalf("missing replayed event %d", i)
		}
	}
	if _, err := h.svc.EventHistory(ctx, "999"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown history error = %v", err)
	}
	if _, err := h.svc.EventsAfter(ctx, "999", 0); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown eventsAfter error = %v", err)
	}
}

func TestRecordUsageAccumulatesInTaskView(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "check nginx")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.recordUsage(ctx, id, core.SessionResult{
		InputTokens: 100, OutputTokens: 20, ReasoningTokens: 5, CacheReadTokens: 40,
		CostUSD: 0.01, Currency: "RUB", Turns: 2, ToolCalls: 3,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.recordUsage(ctx, id, core.SessionResult{
		InputTokens: 50, OutputTokens: 10, CostUSD: 0.005, Turns: 1, ToolCalls: 1,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := h.svc.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Usage == nil {
		t.Fatal("task view has no usage")
	}
	if view.Usage.InputTokens != 150 || view.Usage.OutputTokens != 30 ||
		view.Usage.ReasoningTokens != 5 || view.Usage.CacheReadTokens != 40 ||
		view.Usage.Cost != 0.015 || view.Usage.Currency != "RUB" ||
		view.Usage.Turns != 3 || view.Usage.ToolCalls != 4 {
		t.Fatalf("usage = %+v", view.Usage)
	}
}

func TestCreatePersistsAndJournalsInitialState(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "  fix nginx  ")
	if err != nil {
		t.Fatal(err)
	}
	if id != "1" {
		t.Fatalf("first id = %q, want 1", id)
	}
	if _, err := h.svc.Create(ctx, "   "); err == nil {
		t.Fatal("empty task text accepted")
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Text != "fix nginx" ||
		task.Message != "Investigating: task 1 is in progress" || task.UpdatedAt.IsZero() {
		t.Fatalf("created task = %+v", task)
	}
	events := h.events(t)
	if len(events) != 1 || events[0].Type != journal.TypeTask || events[0].Content != "state=investigating" ||
		events[0].Text != "fix nginx" {
		t.Fatalf("journal = %+v", events)
	}
	view, err := h.svc.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != "1" || view.State != string(domain.StateInvestigating) || view.PlansCount != 0 {
		t.Fatalf("view = %+v", view)
	}
	if _, err := h.svc.Get(ctx, "999"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown get = %v, want ErrTaskNotFound", err)
	}
	second, err := h.svc.Create(ctx, "second")
	if err != nil || second != "2" {
		t.Fatalf("second id = %q, err %v", second, err)
	}
	list, err := h.svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "1" || list[1].ID != "2" {
		t.Fatalf("list = %+v", list)
	}
}

func TestActorRejectsInvalidTransitionAndPersistsBeforeEffect(t *testing.T) {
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
	if _, err := actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.State = domain.StateDone
		return nil
	}); err == nil || !strings.Contains(err.Error(), "must not change state directly") {
		t.Fatalf("direct state change = %v", err)
	}
	if _, err := actor.Mutate(ctx, domain.EventApprove, nil); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("invalid event approve in investigating = %v", err)
	}
	if task := h.task(t, id); task.State != domain.StateInvestigating {
		t.Fatalf("state after invalid events = %s", task.State)
	}

	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	persistedDuringReply := false
	h.agent.replyFn = func(reply core.Reply) error {
		task := h.task(t, id)
		persistedDuringReply = task.State == domain.StateInvestigating &&
			task.Decision != nil && task.Decision.Decision == domain.DecisionApprove &&
			len(task.Pool) == 1
		return errors.New("injected reply failure")
	}
	if err := h.svc.Approve(ctx, id, "ok"); err == nil {
		t.Fatal("approve succeeded despite reply failure")
	}
	if !persistedDuringReply {
		t.Fatal("decision and pool were not persisted before session Reply")
	}
}

func TestConcurrentApproveRejectSerialized(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	start := make(chan struct{})
	results := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		results[0] = h.svc.Approve(ctx, id, "approve note")
	}()
	go func() {
		defer wg.Done()
		<-start
		results[1] = h.svc.Reject(ctx, id, "reject reason")
	}()
	close(start)
	wg.Wait()
	accepted := 0
	for _, result := range results {
		if result == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted decisions = %d (%v), want exactly one", accepted, results)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Decision == nil {
		t.Fatalf("task after racing decisions = %+v", task)
	}
	switch task.Decision.Decision {
	case domain.DecisionApprove:
		if task.Decision.Note != "approve note" || len(task.Pool) != 1 {
			t.Fatalf("approve decision = %+v pool=%d", task.Decision, len(task.Pool))
		}
	case domain.DecisionReject:
		if task.Decision.Note != "reject reason" || len(task.Pool) != 0 {
			t.Fatalf("reject decision = %+v pool=%d", task.Decision, len(task.Pool))
		}
	default:
		t.Fatalf("decision = %+v", task.Decision)
	}
	approvals, rejections := 0, 0
	for _, ev := range h.events(t) {
		switch ev.Type {
		case journal.TypeApproval:
			approvals++
		case journal.TypeRejection:
			rejections++
		}
	}
	if approvals+rejections != 1 {
		t.Fatalf("journal approvals=%d rejections=%d, want one decision", approvals, rejections)
	}
}

func TestApproveValidationAndReplyPayload(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, nil)
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Approve(ctx, id, ""); err == nil {
		t.Fatal("approve in investigating accepted")
	}
	if err := h.svc.Reject(ctx, id, "reason"); err == nil {
		t.Fatal("reject in investigating accepted")
	}

	// Чужой/несовпавший план отклоняется до записи решения.
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.Plan.PlanHash = "deadbeef"
		return nil
	})
	if err := h.svc.Approve(ctx, id, ""); err == nil || !strings.HasPrefix(err.Error(), "plan_stale:") {
		t.Fatalf("stale plan approve = %v", err)
	}
	if task := h.task(t, id); task.Decision != nil {
		t.Fatal("decision recorded on stale plan")
	}
	if len(h.agent.replies()) != 0 {
		t.Fatalf("stale plan approve sent reply: %+v", h.agent.replies())
	}
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.Plan.Task = "9"
		return nil
	})
	if err := h.svc.Approve(ctx, id, ""); err == nil {
		t.Fatal("foreign plan approved")
	}

	// Заметка из reply в awaiting_approval копится и приписывается к решению.
	if err := h.svc.Reply(ctx, id, "note one"); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Reply(ctx, id, "note two"); err != nil {
		t.Fatal(err)
	}
	if got := h.task(t, id).PendingNote; got != "note one\nnote two" {
		t.Fatalf("pending note = %q", got)
	}
	if len(h.agent.replies()) != 0 {
		t.Fatal("reply in awaiting_approval resumed the session")
	}
	// Чиним план и одобряем с заметкой.
	fixed := samplePlan(id, 1, sampleAction(1))
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.Plan = &fixed
		next.PendingNote = "note one\nnote two"
		return nil
	})
	if err := h.svc.Approve(ctx, id, "operator note"); err != nil {
		t.Fatal(err)
	}
	replies := h.agent.replies()
	if len(replies) != 1 || replies[0].Payload == nil {
		t.Fatalf("agent replies = %+v", replies)
	}
	var payload struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
		PlanID   string `json:"plan_id"`
		PlanHash string `json:"plan_hash"`
	}
	if err := json.Unmarshal(replies[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Decision != "approve" || payload.PlanID != "1-1" || payload.PlanHash != fixed.PlanHash ||
		!strings.Contains(payload.Note, "operator note") || !strings.Contains(payload.Note, "note two") {
		t.Fatalf("approval payload = %+v", payload)
	}
	if len(h.agent.users) != 1 || h.agent.users[0] != "duty" {
		t.Fatalf("reply user = %v, want duty", h.agent.users)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.PendingNote != "" ||
		task.Decision == nil || task.Decision.Decision != domain.DecisionApprove ||
		task.Decision.Note != "operator note\nnote one\nnote two" || len(task.Pool) != 1 {
		t.Fatalf("task after approve = %+v", task)
	}
	if err := h.svc.Approve(ctx, id, ""); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("second approve = %v, want already recorded", err)
	}
}

func TestApprovePoolResetModes(t *testing.T) {
	ctx := context.Background()
	for _, reset := range []bool{false, true} {
		name := "keep"
		if reset {
			name = "reset"
		}
		t.Run(name, func(t *testing.T) {
			h := newServiceHarness(t, func(opts *Options) {
				opts.Limits.PlanPoolResetOnNewPlan = reset
			})
			id, err := h.svc.Create(ctx, "fix")
			if err != nil {
				t.Fatal(err)
			}
			// Пул прошлого плана с исполненным действием.
			actor, err := h.svc.actor(id)
			if err != nil {
				t.Fatal(err)
			}
			old := sampleAction(1)
			_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
				next.PlansCount = 1
				next.Plan = &domain.Plan{ID: "1-1", Task: id, Summary: "old", Risk: domain.RiskHigh,
					Actions: []domain.Action{old}, PlanHash: domain.HashActions([]domain.Action{old})}
				next.Pool = domain.ApprovedPool{{
					PlanID: "1-1", Index: 1, Action: old, Preview: old.Preview, ExecutionsUsed: 1, Repeat: 1,
				}}
				return nil
			})
			h.seedAwaitingPlan(t, id, samplePlan(id, 2, sampleAction(1)))
			if err := h.svc.Approve(ctx, id, ""); err != nil {
				t.Fatal(err)
			}
			task := h.task(t, id)
			if reset {
				if len(task.Pool) != 1 || task.Pool[0].PlanID != "1-2" {
					t.Fatalf("reset pool = %+v", task.Pool)
				}
			} else {
				if len(task.Pool) != 2 || task.Pool[0].PlanID != "1-1" ||
					task.Pool[0].ExecutionsUsed != 1 || task.Pool[1].PlanID != "1-2" {
					t.Fatalf("keep pool = %+v", task.Pool)
				}
			}
		})
	}
}

func TestRejectRequiresReasonAndKeepsPlanPool(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	before := h.task(t, id)
	if err := h.svc.Reject(ctx, id, ""); err == nil {
		t.Fatal("reject with empty reason accepted")
	}
	if task := h.task(t, id); task.State != domain.StateAwaitingApproval || task.Decision != nil {
		t.Fatalf("task changed after empty reject: %+v", task)
	}
	if err := h.svc.Reject(ctx, id, "too risky"); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Plan == nil || task.Plan.ID != before.Plan.ID ||
		len(task.Pool) != 0 || task.Decision == nil || task.Decision.Decision != domain.DecisionReject ||
		task.Decision.Note != "too risky" {
		t.Fatalf("task after reject = %+v", task)
	}
	replies := h.agent.replies()
	if len(replies) != 1 {
		t.Fatalf("agent replies = %+v", replies)
	}
	var payload decisionPayload
	if err := json.Unmarshal(replies[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Decision != "reject" || payload.PlanID != "1-1" || payload.Note != "too risky" ||
		payload.PlanHash != before.Plan.PlanHash {
		t.Fatalf("reject payload = %+v", payload)
	}
	approvals, rejections, result := 0, 0, 0
	for _, ev := range h.events(t) {
		switch ev.Type {
		case journal.TypeApproval:
			approvals++
		case journal.TypeRejection:
			rejections++
		case journal.TypeResult:
			result++
		}
	}
	if approvals != 0 || rejections != 1 || result != 0 {
		t.Fatalf("journal approvals=%d rejections=%d result=%d", approvals, rejections, result)
	}
}

func TestReplyAwaitingReplyTwoStepMappingAndLimit(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.Replies = 1
	})
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-1"
		next.OpsConversationID = "conv-1"
		return nil
	})
	h.setAwaitingReply(t, id, "Which unit and color?")
	if task := h.task(t, id); task.State != domain.StateAwaitingReply ||
		task.Message != "Question: Which unit and color?" || task.AwaitText != "Which unit and color?" {
		t.Fatalf("awaiting_reply task = %+v", task)
	}
	h.agent.state = core.SessionState{PendingInput: &core.Interaction{
		Kind:     core.InteractionKindQuestion,
		FreeText: []core.FreeTextQuestion{{ID: "q1", Title: "Which unit?"}},
		Choices: []core.ChoiceQuestion{{ID: "c1", Title: "Color?",
			Options: []core.Option{{ID: "red", Label: "Red"}}}},
	}}
	h.agent.replyFn = func(reply core.Reply) error {
		if len(reply.Answers) == 0 {
			return core.ErrInvalidReply
		}
		return nil
	}
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	replies := h.agent.replies()
	if len(replies) != 2 || replies[0].Text != "nginx" || len(replies[1].Answers) != 2 {
		t.Fatalf("two-step replies = %+v", replies)
	}
	if replies[1].Answers[0].QuestionID != "q1" || replies[1].Answers[0].Text != "nginx" ||
		replies[1].Answers[1].QuestionID != "c1" || replies[1].Answers[1].Text != "nginx" {
		t.Fatalf("answers = %+v", replies[1].Answers)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Replies != 1 || task.AwaitText != "" ||
		task.Message != "Investigating: task 1 is in progress" {
		t.Fatalf("task after reply = %+v", task)
	}
	if replyEvents := countEvents(h.events(t), journal.TypeReply); replyEvents != 1 {
		t.Fatalf("journal reply events = %d, want 1", replyEvents)
	}

	h.agent.replyFn = nil
	h.setAwaitingReply(t, id, "Again?")
	err = h.svc.Reply(ctx, id, "answer")
	if err == nil || !strings.HasPrefix(err.Error(), "replies_limit:") {
		t.Fatalf("reply over limit = %v", err)
	}
	task = h.task(t, id)
	if task.State != domain.StateFailed || task.Failed != domain.FailureRepliesLimit ||
		task.Message != "Failed: replies_limit" {
		t.Fatalf("task after replies limit = %+v", task)
	}
	if countEvents(h.events(t), journal.TypeResult) != 1 {
		t.Fatal("journal result failed event missing")
	}
}

func TestReplyAwaitingReplySingleFreeTextUsesText(t *testing.T) {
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
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-1"
		return nil
	})
	h.setAwaitingReply(t, id, "Where are logs?")
	if err := h.svc.Reply(ctx, id, "/var/log/app"); err != nil {
		t.Fatal(err)
	}
	replies := h.agent.replies()
	if len(replies) != 1 || replies[0].Text != "/var/log/app" || len(replies[0].Answers) != 0 ||
		len(replies[0].Payload) != 0 {
		t.Fatalf("single free-text reply = %+v", replies)
	}
	if len(h.agent.users) != 1 || h.agent.users[0] != "duty" {
		t.Fatalf("reply user = %v, want duty", h.agent.users)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Replies != 1 || task.AwaitText != "" ||
		task.Message != "Investigating: task 1 is in progress" {
		t.Fatalf("task after single free-text reply = %+v", task)
	}
	if n := countEvents(h.events(t), journal.TypeReply); n != 1 {
		t.Fatalf("journal reply events = %d, want 1", n)
	}
}

func TestReplyDoubleInvalidRestoresAwaitingState(t *testing.T) {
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
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-1"
		return nil
	})
	h.setAwaitingReply(t, id, "Which color?")
	before := h.task(t, id)
	h.agent.state = core.SessionState{PendingInput: &core.Interaction{
		Kind: core.InteractionKindQuestion,
		Choices: []core.ChoiceQuestion{{ID: "c1", Title: "Color?",
			Options: []core.Option{{ID: "red", Label: "Red"}}}},
	}}
	attempts := 0
	h.agent.replyFn = func(core.Reply) error {
		attempts++
		return core.ErrInvalidReply
	}
	err = h.svc.Reply(ctx, id, "red")
	if err == nil || !errors.Is(err, core.ErrInvalidReply) {
		t.Fatalf("double invalid reply = %v, want ErrInvalidReply", err)
	}
	if attempts != 2 || len(h.agent.replies()) != 2 {
		t.Fatalf("attempts=%d replies=%+v, want 2 and 2", attempts, h.agent.replies())
	}
	task := h.task(t, id)
	if task.State != before.State || task.Replies != before.Replies ||
		task.AwaitText != before.AwaitText || task.Message != before.Message {
		t.Fatalf("task changed after double invalid reply: before=%+v after=%+v", before, task)
	}
	if n := countEvents(h.events(t), journal.TypeReply); n != 0 {
		t.Fatalf("journal reply events = %d, want 0", n)
	}
}

func TestReplyWithoutPendingQuestionFailsBeforeSession(t *testing.T) {
	t.Run("investigating", func(t *testing.T) {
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
		_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
			next.OpsSessionID = "sess-1"
			return nil
		})
		if err := h.svc.Reply(ctx, id, "answer"); err == nil {
			t.Fatal("reply in investigating accepted")
		}
		if len(h.agent.replies()) != 0 {
			t.Fatalf("session received reply in investigating: %+v", h.agent.replies())
		}
		if task := h.task(t, id); task.State != domain.StateInvestigating {
			t.Fatalf("task state after reply in investigating = %+v", task)
		}
	})

	t.Run("executing", func(t *testing.T) {
		h := newServiceHarness(t, nil)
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
		if _, err := actor.Mutate(ctx, domain.EventExecuteAction, func(next *domain.Task) error {
			next.Pool[0].ExecutionsUsed = 1
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := len(h.agent.replies())
		if err := h.svc.Reply(ctx, id, "answer"); err == nil {
			t.Fatal("reply in executing accepted")
		}
		if len(h.agent.replies()) != before {
			t.Fatalf("session received reply in executing: %+v", h.agent.replies())
		}
		if task := h.task(t, id); task.State != domain.StateExecuting {
			t.Fatalf("task state after reply in executing = %+v", task)
		}
	})
}

func TestAwaitingApprovalNoteDoesNotConsumeReplyLimit(t *testing.T) {
	h := newServiceHarness(t, func(opts *Options) {
		opts.Limits.Replies = 1
	})
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	if err := h.svc.Reply(ctx, id, "do not restart nginx"); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateAwaitingApproval || task.Replies != 0 ||
		task.PendingNote != "do not restart nginx" {
		t.Fatalf("task after awaiting_approval note = %+v", task)
	}
	if len(h.agent.replies()) != 0 {
		t.Fatalf("awaiting_approval note resumed session: %+v", h.agent.replies())
	}
	if err := h.svc.Approve(ctx, id, "approved"); err != nil {
		t.Fatal(err)
	}
	h.setAwaitingReply(t, id, "Where are logs?")
	if err := h.svc.Reply(ctx, id, "/var/log"); err != nil {
		t.Fatalf("reply after note hit reply limit: %v", err)
	}
	task = h.task(t, id)
	if task.State != domain.StateInvestigating || task.Replies != 1 {
		t.Fatalf("task after real reply = %+v", task)
	}
}

func TestRejectStalePlanDoesNotReplyOrChangeState(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.Plan.PlanHash = "deadbeef"
		return nil
	})
	if err := h.svc.Reject(ctx, id, "too risky"); err == nil || !strings.HasPrefix(err.Error(), "plan_stale:") {
		t.Fatalf("stale plan reject = %v", err)
	}
	if len(h.agent.replies()) != 0 {
		t.Fatalf("stale plan reject sent reply: %+v", h.agent.replies())
	}
	task := h.task(t, id)
	if task.State != domain.StateAwaitingApproval || task.Decision != nil {
		t.Fatalf("task changed after stale reject: %+v", task)
	}
}

func TestReplyFailureRestoresAwaitingState(t *testing.T) {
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
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-1"
		return nil
	})
	h.setAwaitingReply(t, id, "Where are logs?")
	h.agent.replyFn = func(core.Reply) error { return errors.New("injected reply failure") }
	if err := h.svc.Reply(ctx, id, "/var/log"); err == nil {
		t.Fatal("reply failure swallowed")
	}
	task := h.task(t, id)
	if task.State != domain.StateAwaitingReply || task.Replies != 0 ||
		task.AwaitText != "Where are logs?" || task.Message != "Question: Where are logs?" {
		t.Fatalf("task after failed reply = %+v", task)
	}
	if n := countEvents(h.events(t), journal.TypeReply); n != 0 {
		t.Fatalf("journal reply events = %d, want 0", n)
	}
}

func TestAttachBeforeReplyWhenDetached(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = actor.Mutate(ctx, "", func(next *domain.Task) error {
		next.OpsSessionID = "sess-1"
		return nil
	})
	attempts := 0
	h.agent.replyFn = func(core.Reply) error {
		attempts++
		if attempts == 1 {
			return core.ErrSessionDetached
		}
		return nil
	}
	if err := h.svc.Approve(ctx, id, "go"); err != nil {
		t.Fatal(err)
	}
	if h.agent.attaches != 1 || attempts != 2 {
		t.Fatalf("attaches=%d attempts=%d, want 1 and 2", h.agent.attaches, attempts)
	}
}

func TestFullLifecycleJournalAndVerdict(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix nginx")
	if err != nil {
		t.Fatal(err)
	}
	h.setAwaitingReply(t, id, "Which unit?")
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	plan := samplePlan(id, 1, sampleAction(1))
	h.seedAwaitingPlan(t, id, plan)
	if err := h.svc.Approve(ctx, id, "looks good"); err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = actor.Mutate(ctx, domain.EventExecuteAction, func(next *domain.Task) error {
		next.Message = ""
		next.Pool[0].ExecutionsUsed = 1
		return nil
	})
	if task := h.task(t, id); task.State != domain.StateExecuting ||
		task.Message != "Executing plan 1-1 (1 actions)" {
		t.Fatalf("executing task = %+v", task)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	if task := h.task(t, id); task.State != domain.StateVerifying ||
		task.Message != "Verifying plan 1-1, round 1" {
		t.Fatalf("verifying task = %+v", task)
	}
	rejected := domain.Verdict{
		Round: 1, OK: false,
		Checks:  []domain.Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}},
		Remarks: "nginx did not start",
	}
	if err := h.svc.ApplyVerdict(ctx, id, rejected); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Verdict == nil || task.Verdict.OK ||
		task.VerifyRound != 1 || len(task.VerdictHistory) != 1 || task.VerdictHistory[0].Remarks != "nginx did not start" ||
		len(task.Pool) != 1 || task.Plan == nil {
		t.Fatalf("task after rejected verdict = %+v", task)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	passed := domain.Verdict{
		Round: 2, OK: true,
		Checks: []domain.Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}},
	}
	if err := h.svc.ApplyVerdict(ctx, id, passed); err != nil {
		t.Fatal(err)
	}
	task = h.task(t, id)
	if task.State != domain.StateDone || task.Verdict == nil || !task.Verdict.OK ||
		task.VerifyRound != 2 || len(task.VerdictHistory) != 2 ||
		task.VerdictHistory[0].Round != 1 || task.VerdictHistory[1].Round != 2 ||
		task.Plan != nil || task.Pool != nil || task.Decision != nil ||
		task.Message != "Done: verify passed (1 checks)" {
		t.Fatalf("task after passed verdict = %+v", task)
	}
	view, err := h.svc.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.VerdictHistory) != 2 || view.VerdictHistory[0].Remarks != "nginx did not start" ||
		!view.VerdictHistory[1].OK {
		t.Fatalf("view verdict history = %+v", view.VerdictHistory)
	}
	events := h.events(t)
	var states []string
	planEvents, approvals, verifyEvents, results := 0, 0, 0, 0
	for _, ev := range events {
		if err := ev.Validate(); err != nil {
			t.Fatalf("invalid journal event %+v: %v", ev, err)
		}
		switch ev.Type {
		case journal.TypeTask:
			states = append(states, string(ev.Content))
		case journal.TypePlan:
			planEvents++
		case journal.TypeApproval:
			approvals++
		case journal.TypeVerify:
			verifyEvents++
		case journal.TypeResult:
			results++
		}
	}
	wantStates := []string{
		"state=investigating", "state=awaiting_reply", "state=investigating",
		"state=awaiting_approval", "state=investigating", "state=executing",
		"state=verifying", "state=investigating", "state=verifying", "state=done",
	}
	if strings.Join(states, ",") != strings.Join(wantStates, ",") {
		t.Fatalf("journal states = %v\nwant %v", states, wantStates)
	}
	if planEvents != 1 || approvals != 1 || verifyEvents != 2 || results != 1 {
		t.Fatalf("journal counts plan=%d approvals=%d verify=%d results=%d",
			planEvents, approvals, verifyEvents, results)
	}
	if err := h.svc.Approve(ctx, id, ""); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("approve on done = %v", err)
	}
	if err := h.svc.Reply(ctx, id, "x"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("reply on done = %v", err)
	}
}

func TestEventsStreamStateAndCloseOnTerminal(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := t.Context()
	id, err := h.svc.Create(context.Background(), "fix")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Events(ctx, "999"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("events unknown task = %v", err)
	}
	ch, err := h.svc.Events(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	h.setAwaitingReply(t, id, "Which unit?")
	if err := h.svc.Reply(ctx, id, "nginx"); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		if ev.Event != domain.EventState || ev.State != domain.StateAwaitingReply ||
			ev.Task != id || ev.ID != 2 || ev.TS.IsZero() {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no state event received")
	}
	h.seedAwaitingPlan(t, id, samplePlan(id, 1, sampleAction(1)))
	if err := h.svc.Approve(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyModelAnswered(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{Round: 1, OK: true}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Event == domain.EventState && ev.State == domain.StateDone {
				// поток закрывается после терминального события
				continue
			}
		case <-time.After(time.Second):
			t.Fatal("stream did not close on terminal state")
		}
	}
}

func TestMessageTruncationAndSingleLine(t *testing.T) {
	plan := samplePlan("7", 1, sampleAction(1))
	plan.Summary = strings.Repeat("a", 2100) + "\nsecond line"
	task := domain.Task{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan}
	msg := BuildMessage(task)
	if len([]rune(msg)) > 2000 || strings.Contains(msg, "\n") || !strings.HasPrefix(msg, "Plan ready: 7-1 ") {
		t.Fatalf("long approval message = %q", msg)
	}
	question := domain.Task{ID: "8", State: domain.StateAwaitingReply, AwaitText: strings.Repeat("q", 400)}
	msg = BuildMessage(question)
	if len([]rune(msg)) > 2000 || !strings.HasPrefix(msg, "Question: ") {
		t.Fatalf("long question message = %q", msg)
	}
	empty := BuildMessage(domain.Task{ID: "8", State: domain.StateAwaitingReply})
	if empty != "Question: (no text)" {
		t.Fatalf("empty question message = %q", empty)
	}
	exec := domain.Task{
		ID: "7", State: domain.StateFailed, Failed: domain.FailureTimeout,
		FailedFrom: domain.StateExecuting, Plan: &plan,
		Pool: domain.ApprovedPool{{PlanID: "7-1", Index: 1, ExecutionsUsed: 1}},
	}
	if got := BuildMessage(exec); got != "Failed: timeout (1/1 actions executed)" {
		t.Fatalf("executing timeout message = %q", got)
	}
	simple := domain.Task{ID: "7", State: domain.StateFailed, Failed: domain.FailureLLMError}
	if got := BuildMessage(simple); got != "Failed: llm_error" {
		t.Fatalf("simple failed message = %q", got)
	}
}

func countEvents(events []journal.Event, typ journal.EventType) int {
	n := 0
	for _, ev := range events {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

var _ = executor.WaitMessage

func TestEventsOnTerminalTaskClosesImmediately(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, nil)
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.FailTask(ctx, id, domain.FailureInterrupted); err != nil {
		t.Fatal(err)
	}
	ch, err := h.svc.Events(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("terminal task event stream must be closed")
		}
	case <-time.After(time.Second):
		t.Fatal("Events on terminal task did not close immediately")
	}
}

type failingStarter struct{}

func (failingStarter) StartTask(context.Context, domain.Task) error {
	return errors.New("session binding failed")
}

func TestServiceNotesGlobalSessionStartFailure(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mem, err := memory.NewStore(filepath.Join(t.TempDir(), "memory"), 4096, logger)
	if err != nil {
		t.Fatal(err)
	}
	h := newServiceHarness(t, func(opts *Options) {
		opts.Starter = failingStarter{}
		opts.Memory = mem
		opts.TargetHost = "target"
	})
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix service")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		notes, notesErr := mem.Notes("target", 10)
		if notesErr != nil {
			t.Fatal(notesErr)
		}
		for _, note := range notes {
			if note.Source == memory.SourceCode && note.Scope == memory.ScopeGlobal &&
				note.Host == "" && note.Task == id &&
				strings.Contains(note.Text, "start task session failed: session binding failed") {
				return
			}
		}
		if time.Now().After(deadline) {
			task := h.task(t, id)
			t.Fatalf("global note missing; task=%+v notes=%+v", task, notes)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPlanEventAllowsRestoringApprovedPlan(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id, err := h.svc.Create(ctx, "fix nginx config")
	if err != nil {
		t.Fatal(err)
	}
	action := domain.Action{
		Index: 1, Kind: domain.ActionKindFileWrite, Reason: "write site config", Repeat: 1,
		File: &domain.FileAction{Path: "/etc/nginx/site.conf", Content: "server {}"},
		Preview: domain.Preview{
			Diff: "--- a/site\n+++ b/site\n", Backup: "/state/backups/1/1/1/original",
			Rollback: "restore /etc/nginx/site.conf from backup",
			RiskTags: []string{"config_write", "file_overwrite"},
		},
	}
	plan := samplePlan(id, 1, action)
	plan.Summary = strings.Repeat("s", 496)
	h.seedAwaitingPlan(t, id, plan)
	events := h.events(t)
	var planEvent *journal.Event
	for i := range events {
		if events[i].Type == journal.TypePlan {
			planEvent = &events[i]
		}
	}
	if planEvent == nil {
		t.Fatalf("no plan event: %+v", events)
	}
	var payload struct {
		PlanID   string   `json:"plan_id"`
		Summary  string   `json:"summary"`
		RiskTags []string `json:"risk_tags"`
		Actions  []struct {
			Index    int                                 `json:"index"`
			Kind     string                              `json:"kind"`
			Reason   string                              `json:"reason"`
			File     struct{ Path, Diff, SHA256 string } `json:"file"`
			Backup   string                              `json:"backup"`
			Rollback string                              `json:"rollback"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(planEvent.Content), &payload); err != nil {
		t.Fatalf("plan event content = %q: %v", planEvent.Content, err)
	}
	if payload.PlanID != "1-1" || payload.Summary != plan.Summary ||
		len(payload.Actions) != 1 || payload.Actions[0].Reason != "write site config" ||
		payload.Actions[0].File.Path != "/etc/nginx/site.conf" ||
		payload.Actions[0].File.SHA256 == "" || payload.Actions[0].File.Diff == "" ||
		payload.Actions[0].Backup == "" || payload.Actions[0].Rollback == "" ||
		len(payload.RiskTags) == 0 {
		t.Fatalf("plan event payload = %+v", payload)
	}
}
