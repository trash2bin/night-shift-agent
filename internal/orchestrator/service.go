// service.go: TaskService — единственный фасад задач: Create/List/Get/Approve/Reject/Reply/Events.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

// возвращается службой задач для неизвестного id.
var ErrTaskNotFound = errors.New("task not found")

// хранилище файла задачи; ему соответствует store.TaskStore.
type TaskRepository interface {
	Get(id domain.TaskID) (domain.Task, error)
	Save(task domain.Task) error
	List() ([]domain.Task, error)
}

// часть интерфейса ядра, нужная службе задач для ответов человека.
type SessionAgent interface {
	Attach(ctx context.Context, sessionID, userID string) (core.Session, error)
	Reply(ctx context.Context, sessionID, userID string, reply core.Reply) error
	State(ctx context.Context, sessionID, userID string) (core.SessionState, error)
	Stop(ctx context.Context, sessionID, userID string) error
}

// запускает ops-сессию задачи асинхронно после создания.
type Starter interface {
	StartTask(ctx context.Context, task domain.Task) error
}

// лимиты оркестратора из конфига сервиса; -1 значит без лимита.
type Limits struct {
	PlansPerTask           int
	Replies                int
	VerifyRounds           int
	TaskTimeout            time.Duration
	PlanPoolResetOnNewPlan bool
}

// зависимости службы задач.
type Options struct {
	Store       TaskRepository
	Journal     *journal.Writer
	Agent       SessionAgent
	Starter     Starter
	Limits      Limits
	Logger      *slog.Logger
	Now         func() time.Time
	After       func(d time.Duration) (<-chan time.Time, func())
	ReleaseLock func(ctx context.Context, taskID domain.TaskID) error
}

// Service реализует контракт TaskService и владеет акторами задач.
type Service struct {
	store       TaskRepository
	journal     *journal.Writer
	agent       SessionAgent
	starter     Starter
	limits      Limits
	logger      *slog.Logger
	nowFn       func() time.Time
	afterFn     func(d time.Duration) (<-chan time.Time, func())
	releaseLock func(ctx context.Context, taskID domain.TaskID) error

	createMu sync.Mutex
	mu       sync.Mutex
	actors   map[domain.TaskID]*taskActor
	hubs     map[domain.TaskID]*eventHub
}

// NewService проверяет зависимости и создаёт службу задач.
func NewService(opts Options) (*Service, error) {
	switch {
	case opts.Store == nil:
		return nil, errors.New("orchestrator: task store is required")
	case opts.Journal == nil:
		return nil, errors.New("orchestrator: journal writer is required")
	}
	for _, item := range []struct {
		name  string
		value int
	}{
		{"plans_per_task", opts.Limits.PlansPerTask},
		{"replies", opts.Limits.Replies},
		{"verify_rounds", opts.Limits.VerifyRounds},
	} {
		if item.value == 0 || item.value < -1 {
			return nil, fmt.Errorf("orchestrator: %s must be -1 or positive", item.name)
		}
	}
	if opts.Limits.TaskTimeout <= 0 {
		return nil, errors.New("orchestrator: task_timeout must be positive")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	afterFn := opts.After
	if afterFn == nil {
		afterFn = func(d time.Duration) (<-chan time.Time, func()) {
			timer := time.NewTimer(d)
			return timer.C, func() { timer.Stop() }
		}
	}
	svc := &Service{
		store:       opts.Store,
		journal:     opts.Journal,
		agent:       opts.Agent,
		starter:     opts.Starter,
		limits:      opts.Limits,
		logger:      logger,
		nowFn:       nowFn,
		afterFn:     afterFn,
		releaseLock: opts.ReleaseLock,
		actors:      make(map[domain.TaskID]*taskActor),
		hubs:        make(map[domain.TaskID]*eventHub),
	}
	if err := svc.recoverTasks(context.Background()); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Service) now() time.Time {
	return s.nowFn()
}

func (s *Service) appendJournal(ev journal.Event) error {
	return s.journal.Append(ev)
}

// Create создаёт задачу, фиксирует её и возвращает id, не дожидаясь модели.
func (s *Service) Create(ctx context.Context, text string) (domain.TaskID, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("task text must not be empty")
	}
	s.createMu.Lock()
	id, err := s.nextID()
	if err != nil {
		s.createMu.Unlock()
		return "", err
	}
	now := s.now().UTC()
	task := domain.Task{
		ID:          id,
		Text:        trimmed,
		State:       domain.InitialState,
		ActiveSince: now,
		UpdatedAt:   now,
	}
	task.Message = BuildMessage(task)
	if err := s.store.Save(task); err != nil {
		s.createMu.Unlock()
		return "", err
	}
	actor := newTaskActor(s, task)
	s.mu.Lock()
	s.actors[id] = actor
	s.mu.Unlock()
	s.createMu.Unlock()
	go actor.run()
	if err := s.appendJournal(journal.NewTaskEvent(id, task.State)); err != nil {
		s.logger.Warn("journal initial task state failed", "task", string(id), "error", err)
	}
	s.publish(id, domain.TaskEvent{
		TS: task.UpdatedAt, Task: id, Event: domain.EventState, State: task.State,
	})
	if s.starter != nil {
		go s.startTask(task)
	}
	return id, nil
}

func (s *Service) nextID() (domain.TaskID, error) {
	tasks, err := s.store.List()
	if err != nil {
		return "", err
	}
	var maxID uint64
	for _, task := range tasks {
		n, parseErr := strconv.ParseUint(string(task.ID), 10, 64)
		if parseErr != nil {
			return "", fmt.Errorf("task store contains invalid id %q", task.ID)
		}
		if n > maxID {
			maxID = n
		}
	}
	return domain.TaskID(strconv.FormatUint(maxID+1, 10)), nil
}

func (s *Service) startTask(task domain.Task) {
	if err := s.starter.StartTask(context.Background(), cloneTask(task)); err != nil {
		s.logger.Error("start task session failed", "task", string(task.ID), "error", err)
		actor, actorErr := s.actor(task.ID)
		if actorErr != nil {
			return
		}
		reason := domain.FailureSessionLost
		if mapped, ok := failureReasonFromError(err); ok {
			reason = mapped
		}
		if failErr := actor.Fail(context.Background(), reason); failErr != nil {
			s.logger.Warn("fail task after start failure", "task", string(task.ID), "error", failErr)
		}
	}
}

func (s *Service) actor(id domain.TaskID) (*taskActor, error) {
	s.mu.Lock()
	existing := s.actors[id]
	s.mu.Unlock()
	if existing != nil {
		return existing, nil
	}
	task, err := s.store.Get(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, id)
		}
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing := s.actors[id]; existing != nil {
		return existing, nil
	}
	actor := newTaskActor(s, task)
	s.actors[id] = actor
	go actor.run()
	return actor, nil
}

// List возвращает проекции всех задач, отсортированные по числовому id.
func (s *Service) List(ctx context.Context) ([]domain.TaskView, error) {
	tasks, err := s.store.List()
	if err != nil {
		return nil, err
	}
	views := make([]domain.TaskView, 0, len(tasks))
	for _, task := range tasks {
		views = append(views, taskView(task))
	}
	return views, nil
}

// Get возвращает проекцию задачи по id.
func (s *Service) Get(ctx context.Context, id domain.TaskID) (domain.TaskView, error) {
	task, err := s.store.Get(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return domain.TaskView{}, fmt.Errorf("%w: %s", ErrTaskNotFound, id)
		}
		return domain.TaskView{}, err
	}
	return taskView(task), nil
}

// Approve записывает одобрение текущего плана и возобновляет ops-сессию решением.
func (s *Service) Approve(ctx context.Context, id domain.TaskID, note string) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.call(ctx, func(a *taskActor) error {
		task := cloneTask(a.task)
		if err := checkDecisionTask(task); err != nil {
			return err
		}
		if err := validateCurrentPlan(task); err != nil {
			return err
		}
		decision := domain.Decision{
			PlanID:   task.Plan.ID,
			PlanHash: task.Plan.PlanHash,
			Decision: domain.DecisionApprove,
			Note:     combineNotes(note, task.PendingNote),
		}
		next, err := applyTransition(a.task, domain.EventApprove, func(next *domain.Task) error {
			next.Decision = &decision
			next.PendingNote = ""
			next.Message = ""
			return executor.ApprovePlan(next, s.limits.PlanPoolResetOnNewPlan)
		})
		if err != nil {
			return err
		}
		if err := a.commit(next); err != nil {
			return err
		}
		a.appendJournal(journal.NewApprovalEvent(next.ID, decision))
		payload, err := json.Marshal(decisionPayload{
			Decision: domain.DecisionApprove,
			Note:     decision.Note,
			PlanID:   decision.PlanID,
			PlanHash: decision.PlanHash,
		})
		if err != nil {
			return err
		}
		return s.sendReply(ctx, next, core.Reply{Payload: payload})
	})
}

// Reject записывает отклонение плана с непустой причиной и возобновляет ops-сессию.
func (s *Service) Reject(ctx context.Context, id domain.TaskID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("reject reason must not be empty")
	}
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.call(ctx, func(a *taskActor) error {
		task := cloneTask(a.task)
		if err := checkDecisionTask(task); err != nil {
			return err
		}
		if err := validateCurrentPlan(task); err != nil {
			return err
		}
		decision := domain.Decision{
			PlanID:   task.Plan.ID,
			PlanHash: task.Plan.PlanHash,
			Decision: domain.DecisionReject,
			Note:     combineNotes(reason, task.PendingNote),
		}
		next, err := applyTransition(a.task, domain.EventReject, func(next *domain.Task) error {
			next.Decision = &decision
			next.PendingNote = ""
			next.Message = ""
			return nil
		})
		if err != nil {
			return err
		}
		if err := a.commit(next); err != nil {
			return err
		}
		a.appendJournal(journal.NewRejectionEvent(next.ID, decision))
		payload, err := json.Marshal(decisionPayload{
			Decision: domain.DecisionReject,
			Note:     decision.Note,
			PlanID:   decision.PlanID,
			PlanHash: decision.PlanHash,
		})
		if err != nil {
			return err
		}
		return s.sendReply(ctx, next, core.Reply{Payload: payload})
	})
}

// Reply передаёт ответ человека: заметку в awaiting_approval или ответ на вопрос.
func (s *Service) Reply(ctx context.Context, id domain.TaskID, text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return errors.New("reply text must not be empty")
	}
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.call(ctx, func(a *taskActor) error {
		switch a.task.State {
		case domain.StateAwaitingApproval:
			next, err := applyTransition(a.task, "", func(next *domain.Task) error {
				next.PendingNote = combineNotes(next.PendingNote, trimmed)
				return nil
			})
			if err != nil {
				return err
			}
			if err := a.commit(next); err != nil {
				return err
			}
			a.appendJournal(journal.NewReplyEvent(next.ID, trimmed))
			return nil
		case domain.StateAwaitingReply:
			if s.limits.Replies != -1 && a.task.Replies >= s.limits.Replies {
				if err := a.failSelf(domain.FailureRepliesLimit); err != nil {
					return err
				}
				return fmt.Errorf("replies_limit: task already has the maximum number of replies (%d)",
					s.limits.Replies)
			}
			next, err := applyTransition(a.task, domain.EventReply, func(next *domain.Task) error {
				next.Replies++
				next.AwaitText = ""
				next.Message = ""
				return nil
			})
			if err != nil {
				return err
			}
			prev := a.task
			next = a.prepareCommit(prev, next)
			if err := s.store.Save(next); err != nil {
				return err
			}
			if err := s.replyWithMapping(ctx, next, trimmed); err != nil {
				_ = s.store.Save(prev)
				return err
			}
			a.task = next
			a.applyActiveState(prev, next)
			a.emitTransition(prev, next)
			a.appendJournal(journal.NewReplyEvent(next.ID, trimmed))
			return nil
		default:
			return stateDecisionError(a.task)
		}
	})
}

func (s *Service) replyWithMapping(ctx context.Context, task domain.Task, text string) error {
	if task.OpsSessionID == "" {
		return nil
	}
	err := s.sendReply(ctx, task, core.Reply{Text: text})
	if !errors.Is(err, core.ErrInvalidReply) {
		return err
	}
	if s.agent == nil {
		return err
	}
	state, stateErr := s.agent.State(ctx, task.OpsSessionID, ops.UserID)
	if stateErr != nil {
		return stateErr
	}
	if state.PendingInput == nil {
		return err
	}
	answers := make([]core.Answer, 0, len(state.PendingInput.FreeText)+len(state.PendingInput.Choices))
	for _, q := range state.PendingInput.FreeText {
		answers = append(answers, core.Answer{QuestionID: q.ID, Text: text})
	}
	for _, q := range state.PendingInput.Choices {
		answers = append(answers, core.Answer{QuestionID: q.ID, Text: text})
	}
	return s.sendReply(ctx, task, core.Reply{Answers: answers})
}

func (s *Service) sendReply(ctx context.Context, task domain.Task, reply core.Reply) error {
	if task.OpsSessionID == "" {
		return nil
	}
	if s.agent == nil {
		return errors.New("orchestrator: session agent is not configured")
	}
	err := s.agent.Reply(ctx, task.OpsSessionID, ops.UserID, reply)
	if errors.Is(err, core.ErrSessionDetached) {
		if _, attachErr := s.agent.Attach(ctx, task.OpsSessionID, ops.UserID); attachErr != nil {
			return fmt.Errorf("attach task %s session: %w", task.ID, attachErr)
		}
		err = s.agent.Reply(ctx, task.OpsSessionID, ops.UserID, reply)
	}
	return err
}

// Events возвращает канал типизированных событий задачи; для завершённой задачи он сразу закрыт.
func (s *Service) Events(ctx context.Context, id domain.TaskID) (<-chan domain.TaskEvent, error) {
	actor, err := s.actor(id)
	if err != nil {
		return nil, err
	}
	snapshot, err := actor.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if snapshot.State.IsTerminal() {
		ch := make(chan domain.TaskEvent)
		close(ch)
		return ch, nil
	}
	return s.hubFor(id).subscribe(ctx), nil
}

// ApplyQuestion переводит задачу в awaiting_reply по вопросу ask_user.
func (s *Service) ApplyQuestion(ctx context.Context, id domain.TaskID, interaction core.Interaction) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.question(interaction)
}

// ApplyModelAnswered переводит задачу в verifying после ответа модели без тулов.
func (s *Service) ApplyModelAnswered(ctx context.Context, id domain.TaskID) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.modelAnswered()
}

// ApplyOpsResult применяет терминальный результат ops-сессии: успешный финальный текст
// запускает проверку, исчерпание бюджета и ошибка провайдера переводят задачу в failed.
func (s *Service) ApplyOpsResult(ctx context.Context, id domain.TaskID, result core.SessionResult) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.applyOpsResult(ctx, result)
}

// ApplyVerifyStarted засчитывает раунд проверки на старте verify-сессии и проверяет verify_rounds.
func (s *Service) ApplyVerifyStarted(ctx context.Context, id domain.TaskID) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.verifyStarted(ctx)
}

// ApplyVerdict применяет вердикт проверки к задаче в состоянии verifying.
func (s *Service) ApplyVerdict(ctx context.Context, id domain.TaskID, verdict domain.Verdict) error {
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	_, err = actor.verdict(verdict)
	return err
}

// FailTask завершает задачу с кодом причины из закрытого списка.
func (s *Service) FailTask(ctx context.Context, id domain.TaskID, reason domain.FailureReason) error {
	if !reason.Valid() {
		return fmt.Errorf("unknown failure reason %q", reason)
	}
	actor, err := s.actor(id)
	if err != nil {
		return err
	}
	return actor.Fail(ctx, reason)
}

func (s *Service) afterTerminal(task domain.Task) {
	if !task.State.IsTerminal() || s.releaseLock == nil {
		return
	}
	if err := s.releaseLock(context.Background(), task.ID); err != nil {
		s.logger.Warn("release change lock after task finish", "task", string(task.ID), "error", err)
	}
}

func (s *Service) hubFor(id domain.TaskID) *eventHub {
	s.mu.Lock()
	defer s.mu.Unlock()
	hub := s.hubs[id]
	if hub == nil {
		hub = newEventHub()
		s.hubs[id] = hub
	}
	return hub
}

func (s *Service) publish(id domain.TaskID, ev domain.TaskEvent) {
	if ev.TS.IsZero() {
		ev.TS = s.now().UTC()
	}
	ev.Task = id
	s.hubFor(id).publish(ev)
}

type decisionPayload struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
	PlanID   string `json:"plan_id"`
	PlanHash string `json:"plan_hash"`
}

func checkDecisionTask(task domain.Task) error {
	if task.State.IsTerminal() {
		return fmt.Errorf("task %s is in terminal state %s and accepts no decisions", task.ID, task.State)
	}
	if task.Decision != nil {
		return fmt.Errorf("decision for plan %s is already recorded", task.Decision.PlanID)
	}
	if task.State != domain.StateAwaitingApproval {
		return fmt.Errorf("task %s is not awaiting approval (state %s)", task.ID, task.State)
	}
	return nil
}

func stateDecisionError(task domain.Task) error {
	if task.State.IsTerminal() {
		return fmt.Errorf("task %s is in terminal state %s and accepts no decisions", task.ID, task.State)
	}
	return fmt.Errorf("task %s is not waiting for a reply (state %s)", task.ID, task.State)
}

func validateCurrentPlan(task domain.Task) error {
	if task.Plan == nil {
		return fmt.Errorf("task %s has no current plan", task.ID)
	}
	if task.Plan.Task != task.ID || task.Plan.ID != domain.PlanID(task.ID, task.PlansCount) {
		return fmt.Errorf("task %s: current plan %s does not match task counter", task.ID, task.Plan.ID)
	}
	if domain.HashActions(task.Plan.Actions) != task.Plan.PlanHash {
		return errors.New("plan_stale: plan hash does not match actions")
	}
	return nil
}

func taskView(task domain.Task) domain.TaskView {
	view := domain.TaskView{
		ID:          string(task.ID),
		State:       string(task.State),
		Message:     task.Message,
		UpdatedAt:   task.UpdatedAt,
		VerifyRound: task.VerifyRound,
		PlansCount:  task.PlansCount,
	}
	if task.Plan != nil {
		planCopy := *task.Plan
		planCopy.Actions = append([]domain.Action(nil), task.Plan.Actions...)
		view.Plan = &planCopy
	}
	if task.Verdict != nil {
		verdictCopy := *task.Verdict
		verdictCopy.Checks = append([]domain.Check(nil), task.Verdict.Checks...)
		view.Verdict = &verdictCopy
	}
	return view
}
