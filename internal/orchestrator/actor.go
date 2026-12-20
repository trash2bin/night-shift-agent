// actor.go: горутина-владелец задачи: сериализованные события, фиксация состояния до эффектов.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type actorCall struct {
	fn   func(*taskActor) error
	resp chan error
}

type taskActor struct {
	svc    *Service
	id     domain.TaskID
	task   domain.Task
	calls  chan actorCall
	closed chan struct{}

	activeCtx    context.Context
	activeCancel context.CancelFunc
	timerC       <-chan time.Time
	timerStop    func()
}

func newTaskActor(svc *Service, task domain.Task) *taskActor {
	actor := &taskActor{
		svc:    svc,
		id:     task.ID,
		task:   cloneTask(task),
		calls:  make(chan actorCall),
		closed: make(chan struct{}),
	}
	if actor.task.State.Active() {
		// Простой между последней записью и рестартом не входит в активное время.
		if !actor.task.ActiveSince.IsZero() {
			end := actor.task.UpdatedAt
			if end.IsZero() || end.Before(actor.task.ActiveSince) {
				end = actor.task.ActiveSince
			}
			if elapsed := end.Sub(actor.task.ActiveSince); elapsed > 0 {
				actor.task.ActiveMS += elapsed.Milliseconds()
			}
		}
		actor.task.ActiveSince = svc.now().UTC()
		actor.startActiveContext()
	}
	return actor
}

func (a *taskActor) run() {
	a.syncTimer()
	defer a.stopTimer()
	for {
		select {
		case <-a.closed:
			return
		case call := <-a.calls:
			err := call.fn(a)
			a.syncTimer()
			call.resp <- err
		case <-a.timerC:
			a.timerC = nil
			a.timerStop = nil
			if err := a.timeout(); err != nil {
				a.svc.logger.Warn("task timeout handling failed", "task", string(a.id), "error", err)
			}
			a.syncTimer()
		}
	}
}

func (a *taskActor) call(ctx context.Context, fn func(*taskActor) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	resp := make(chan error, 1)
	req := actorCall{fn: fn, resp: resp}
	select {
	case a.calls <- req:
	case <-a.closed:
		return errors.New("task actor is stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-resp:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ExecutionContext возвращает контекст действия, который отменяется при выходе задачи
// из активного состояния (таймаут, failed, done). Для неактивной задачи он уже отменён.
func (a *taskActor) ExecutionContext(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	var active context.Context
	if err := a.call(ctx, func(a *taskActor) error {
		active = a.activeCtx
		return nil
	}); err != nil || active == nil {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		return canceled, func() {}
	}
	execCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(active, cancel)
	return execCtx, func() {
		stop()
		cancel()
	}
}

func (a *taskActor) Snapshot(ctx context.Context) (domain.Task, error) {
	var out domain.Task
	err := a.call(ctx, func(a *taskActor) error {
		out = cloneTask(a.task)
		return nil
	})
	return out, err
}

// Mutate применяет изменение полей задачи и, если задано событие, переход автомата.
// Функция изменения не имеет права менять State: переход считает только актор по таблице.
func (a *taskActor) Mutate(ctx context.Context, event domain.Event, fn func(*domain.Task) error) (domain.Task, error) {
	var out domain.Task
	err := a.call(ctx, func(a *taskActor) error {
		next, err := applyTransition(a.task, event, fn)
		if err != nil {
			return err
		}
		if err := a.commit(next); err != nil {
			return err
		}
		out = cloneTask(a.task)
		return nil
	})
	return out, err
}

func applyTransition(current domain.Task, event domain.Event, fn func(*domain.Task) error) (domain.Task, error) {
	next := cloneTask(current)
	if fn != nil {
		if err := fn(&next); err != nil {
			return domain.Task{}, err
		}
	}
	if next.State != current.State {
		return domain.Task{}, errors.New("task mutate must not change state directly; use an event")
	}
	if event != "" {
		to, ok := domain.NextState(current.State, event)
		if !ok {
			return domain.Task{}, fmt.Errorf("task %s: transition from %s by event %s is not allowed",
				current.ID, current.State, event)
		}
		next.State = to
	}
	return next, nil
}

func (a *taskActor) Fail(ctx context.Context, reason domain.FailureReason) error {
	return a.call(ctx, func(a *taskActor) error {
		return a.failSelf(reason)
	})
}

func markFailed(next *domain.Task, reason domain.FailureReason) {
	next.FailedFrom = next.State
	next.Failed = reason
	next.Draft = nil
	next.AwaitText = ""
	next.Message = ""
}

func (a *taskActor) failSelf(reason domain.FailureReason) error {
	next, err := applyTransition(a.task, domain.EventFail, func(next *domain.Task) error {
		markFailed(next, reason)
		return nil
	})
	if err != nil {
		return err
	}
	if err := a.commit(next); err != nil {
		return err
	}
	a.appendJournal(journal.NewResultFailedEvent(next.ID, reason))
	a.svc.afterTerminal(next)
	return nil
}

// commit фиксирует состояние в хранилище и только потом пишет журнал и события.
func (a *taskActor) commit(next domain.Task) error {
	return a.commitWith(next, nil)
}

// commitWith позволяет опубликовать событие после фиксации, но до события смены состояния.
func (a *taskActor) commitWith(next domain.Task, beforeTransition func()) error {
	prev := a.task
	next = a.prepareCommit(prev, next)
	if err := a.svc.store.Save(next); err != nil {
		return err
	}
	a.task = next
	a.applyActiveState(prev, next)
	if beforeTransition != nil {
		beforeTransition()
	}
	a.emitTransition(prev, next)
	return nil
}

// prepareCommit начисляет активное время, ставит UpdatedAt и пересобирает message.
func (a *taskActor) prepareCommit(prev, next domain.Task) domain.Task {
	now := a.svc.now().UTC()
	next.UpdatedAt = now
	switch {
	case prev.State.Active() && next.State.Active():
		if next.ActiveSince.IsZero() {
			next.ActiveSince = now
		}
	case prev.State.Active():
		if !prev.ActiveSince.IsZero() {
			if elapsed := now.Sub(prev.ActiveSince); elapsed > 0 {
				next.ActiveMS = prev.ActiveMS + elapsed.Milliseconds()
			}
		}
		next.ActiveSince = time.Time{}
	case next.State.Active():
		next.ActiveSince = now
	default:
		next.ActiveSince = time.Time{}
	}
	if next.State != prev.State || strings.TrimSpace(next.Message) == "" {
		next.Message = BuildMessage(next)
	}
	return next
}

func (a *taskActor) applyActiveState(prev, next domain.Task) {
	if prev.State.Active() && !next.State.Active() {
		a.stopActiveContext()
	}
	if next.State.Active() && a.activeCtx == nil {
		a.startActiveContext()
	}
}

func (a *taskActor) startActiveContext() {
	if a.activeCtx != nil {
		return
	}
	a.activeCtx, a.activeCancel = context.WithCancel(context.Background())
}

func (a *taskActor) stopActiveContext() {
	if a.activeCancel != nil {
		a.activeCancel()
		a.activeCancel = nil
	}
	a.activeCtx = nil
}

func (a *taskActor) stopTimer() {
	if a.timerStop != nil {
		a.timerStop()
		a.timerStop = nil
	}
	a.timerC = nil
}

func (a *taskActor) syncTimer() {
	a.stopTimer()
	if !a.task.State.Active() {
		return
	}
	remaining := max(remainingActive(a.task, a.svc.now().UTC(), a.svc.limits.TaskTimeout), 0)
	a.timerC, a.timerStop = a.svc.afterFn(remaining)
}

func (a *taskActor) timeout() error {
	if !a.task.State.Active() {
		return nil
	}
	remaining := remainingActive(a.task, a.svc.now().UTC(), a.svc.limits.TaskTimeout)
	if remaining > 0 {
		return nil
	}
	return a.failSelf(domain.FailureTimeout)
}

func remainingActive(task domain.Task, now time.Time, limit time.Duration) time.Duration {
	elapsed := time.Duration(task.ActiveMS) * time.Millisecond
	if !task.ActiveSince.IsZero() {
		if current := now.Sub(task.ActiveSince); current > 0 {
			elapsed += current
		}
	}
	return limit - elapsed
}

func (a *taskActor) emitTransition(prev, next domain.Task) {
	if prev.State != next.State {
		a.appendJournal(journal.NewTaskEvent(next.ID, next.State))
		a.publish(domain.TaskEvent{
			TS: next.UpdatedAt, Task: next.ID, Event: domain.EventState, State: next.State,
		})
	}
	if next.PlansCount > prev.PlansCount && next.Plan != nil {
		a.appendJournal(journal.NewPlanEvent(next.ID, *next.Plan))
		a.publish(domain.TaskEvent{
			TS:       next.UpdatedAt,
			Task:     next.ID,
			Event:    domain.EventPlan,
			PlanID:   next.Plan.ID,
			PlanHash: next.Plan.PlanHash,
			Risk:     string(next.Plan.Risk),
			Actions:  len(next.Plan.Actions),
		})
	}
}

func (a *taskActor) appendJournal(ev journal.Event) {
	if err := a.svc.appendJournal(ev); err != nil {
		a.svc.logger.Warn("journal append failed", "task", string(a.id), "type", ev.Type, "error", err)
	}
}

func (a *taskActor) publish(ev domain.TaskEvent) {
	a.svc.publish(a.id, ev)
}

func (a *taskActor) question(interaction core.Interaction) error {
	return a.call(context.Background(), func(a *taskActor) error {
		if interaction.Kind != core.InteractionKindQuestion {
			return nil
		}
		next, err := applyTransition(a.task, domain.EventAskUser, func(next *domain.Task) error {
			next.AwaitText = awaitText(interaction)
			next.Message = ""
			return nil
		})
		if err != nil {
			return err
		}
		if err := a.commit(next); err != nil {
			return err
		}
		a.appendJournal(journal.NewQuestionEvent(next.ID, next.AwaitText))
		return nil
	})
}

func (a *taskActor) modelAnswered() error {
	return a.call(context.Background(), func(a *taskActor) error {
		return a.modelAnsweredSelf()
	})
}

func (a *taskActor) modelAnsweredSelf() error {
	next, err := applyTransition(a.task, domain.EventModelAnswered, func(next *domain.Task) error {
		next.AwaitText = ""
		next.Message = ""
		return nil
	})
	if err != nil {
		return err
	}
	return a.commit(next)
}

// Валюта приходит из сессии ядра (SessionResult.Currency) по реестру моделей.
func (a *taskActor) recordUsage(ctx context.Context, result core.SessionResult) error {
	return a.call(ctx, func(a *taskActor) error {
		if result.InputTokens == 0 && result.OutputTokens == 0 && result.ReasoningTokens == 0 &&
			result.CacheReadTokens == 0 && result.CacheWriteTokens == 0 &&
			result.CostUSD == 0 && result.Turns == 0 && result.ToolCalls == 0 {
			return nil
		}
		next := a.task
		var usage domain.Usage
		if a.task.Usage != nil {
			usage = *a.task.Usage
		}
		usage.InputTokens += result.InputTokens
		usage.OutputTokens += result.OutputTokens
		usage.ReasoningTokens += result.ReasoningTokens
		usage.CacheReadTokens += result.CacheReadTokens
		usage.CacheWriteTokens += result.CacheWriteTokens
		usage.Cost += result.CostUSD
		if usage.Currency == "" && strings.TrimSpace(result.Currency) != "" {
			usage.Currency = strings.TrimSpace(result.Currency)
		}
		usage.Turns += result.Turns
		usage.ToolCalls += result.ToolCalls
		next.Usage = &usage
		return a.commit(next)
	})
}

func (a *taskActor) applyOpsResult(ctx context.Context, result core.SessionResult) error {
	return a.call(ctx, func(a *taskActor) error {
		if a.task.State.IsTerminal() {
			return nil
		}
		switch {
		case result.Status == core.StatusSucceeded:
			return a.modelAnsweredSelf()
		case result.Status == core.StatusFailed && result.Reason == core.StopReasonBudget:
			return a.failSelf(budgetFailureReason(result.BudgetResource))
		case result.Status == core.StatusFailed && result.Reason == core.StopReasonLLMError:
			return a.failSelf(domain.FailureLLMError)
		default:
			// cancelled/superseded/expired: сессия больше не продолжается, задача потеряна.
			return a.failSelf(domain.FailureSessionLost)
		}
	})
}

func (a *taskActor) verifyStarted(ctx context.Context) error {
	return a.call(ctx, func(a *taskActor) error {
		if a.task.State != domain.StateVerifying {
			return fmt.Errorf("task %s is not verifying (state %s)", a.id, a.task.State)
		}
		limit := a.svc.limits.VerifyRounds
		if limit != -1 && a.task.VerifyRound >= limit {
			if err := a.failSelf(domain.FailureVerifyRounds); err != nil {
				return err
			}
			return fmt.Errorf("verify_rounds: task already has the maximum number of verify rounds (%d)", limit)
		}
		next, err := applyTransition(a.task, "", func(next *domain.Task) error {
			next.VerifyRound++
			next.VerifyRestarted = false
			next.Message = ""
			return nil
		})
		if err != nil {
			return err
		}
		return a.commit(next)
	})
}

func budgetFailureReason(resource core.BudgetResource) domain.FailureReason {
	switch resource {
	case core.ResourceTurns:
		return domain.FailureBudgetTurns
	case core.ResourceToolCalls:
		return domain.FailureBudgetToolCalls
	case core.ResourceCost:
		return domain.FailureBudgetCost
	case core.ResourceDuration:
		return domain.FailureBudgetDuration
	default:
		return domain.FailureSessionLost
	}
}

func failureReasonFromError(err error) (domain.FailureReason, bool) {
	if exhausted, ok := errors.AsType[*core.BudgetExhausted](err); ok {
		return budgetFailureReason(exhausted.Resource), true
	}
	if errors.Is(err, target.ErrHostKeyMismatch) {
		return domain.FailureHostKeyMismatch, true
	}
	return "", false
}

func (a *taskActor) verdict(ctx context.Context, v domain.Verdict) (domain.Task, error) {
	var out domain.Task
	err := a.call(ctx, func(a *taskActor) error {
		var err error
		out, err = a.verdictSelf(v)
		return err
	})
	return out, err
}

func (a *taskActor) verdictSelf(v domain.Verdict) (domain.Task, error) {
	if a.task.State != domain.StateVerifying {
		return domain.Task{}, fmt.Errorf("task %s is not verifying (state %s)", a.id, a.task.State)
	}
	round := max(a.task.VerifyRound, v.Round)
	verdictCopy := v
	verdictCopy.Round = round
	verdictCopy.Checks = append([]domain.Check(nil), v.Checks...)
	if verdictCopy.Outcome == "" {
		verdictCopy.Outcome = verdictCopy.EffectiveOutcome()
	}
	if err := verdictCopy.Validate(); err != nil {
		return domain.Task{}, err
	}

	if reason, terminal := verdictCopy.TerminalFailure(); terminal {
		next, err := applyTransition(a.task, domain.EventFail, func(next *domain.Task) error {
			next.Verdict = &verdictCopy
			next.VerdictHistory = append(append([]domain.Verdict(nil), next.VerdictHistory...), verdictCopy)
			next.VerifyRound = round
			markFailed(next, reason)
			return nil
		})
		if err != nil {
			return domain.Task{}, err
		}
		if err := a.commitWith(next, func() { a.publishVerdict(next.ID, &verdictCopy) }); err != nil {
			return domain.Task{}, err
		}
		a.appendJournal(journal.NewVerifyEvent(next.ID, verdictCopy))
		a.appendJournal(journal.NewResultFailedEvent(next.ID, reason))
		a.svc.afterTerminal(next)
		return cloneTask(a.task), nil
	}

	limit := a.svc.limits.VerifyRounds
	if !v.OK && limit != -1 && round >= limit {
		next, err := applyTransition(a.task, domain.EventFail, func(next *domain.Task) error {
			next.Verdict = &verdictCopy
			next.VerifyRound = round
			markFailed(next, domain.FailureVerifyRounds)
			return nil
		})
		if err != nil {
			return domain.Task{}, err
		}
		if err := a.commitWith(next, func() { a.publishVerdict(next.ID, &verdictCopy) }); err != nil {
			return domain.Task{}, err
		}
		a.appendJournal(journal.NewVerifyEvent(next.ID, verdictCopy))
		a.appendJournal(journal.NewResultFailedEvent(next.ID, domain.FailureVerifyRounds))
		a.svc.afterTerminal(next)
		return cloneTask(a.task), nil
	}

	if v.OK {
		a.cleanupPlanBackups(a.task)
	}
	event := domain.EventVerifyRejected
	if v.OK {
		event = domain.EventVerifyPassed
	}
	next, err := applyTransition(a.task, event, func(next *domain.Task) error {
		next.Verdict = &verdictCopy
		next.VerdictHistory = append(append([]domain.Verdict(nil), next.VerdictHistory...), verdictCopy)
		next.VerifyRound = round
		next.Message = ""
		if v.OK {
			executor.ResetApproved(next)
		}
		return nil
	})
	if err != nil {
		return domain.Task{}, err
	}
	if err := a.commitWith(next, func() { a.publishVerdict(next.ID, &verdictCopy) }); err != nil {
		return domain.Task{}, err
	}
	a.appendJournal(journal.NewVerifyEvent(next.ID, verdictCopy))
	if v.OK {
		a.appendJournal(journal.NewResultDoneEvent(next.ID))
	}
	a.svc.afterTerminal(next)
	return cloneTask(a.task), nil
}

func (a *taskActor) publishVerdict(id domain.TaskID, verdict *domain.Verdict) {
	a.publish(domain.TaskEvent{
		TS: a.svc.now().UTC(), Task: id, Event: domain.EventVerdict, Verdict: verdict,
	})
}

func (a *taskActor) verifyFailure(ctx context.Context, reason domain.FailureReason) (domain.Task, bool, error) {
	var out domain.Task
	var restart bool
	err := a.call(ctx, func(a *taskActor) error {
		if a.task.State != domain.StateVerifying {
			return fmt.Errorf("task %s is not verifying (state %s)", a.id, a.task.State)
		}
		if (reason == domain.FailureLLMError || reason == domain.FailureSSHError) && !a.task.VerifyRestarted {
			next, err := applyTransition(a.task, "", func(next *domain.Task) error {
				next.VerifyRestarted = true
				return nil
			})
			if err != nil {
				return err
			}
			if err := a.commit(next); err != nil {
				return err
			}
			restart = true
			out = cloneTask(a.task)
			return nil
		}
		task, err := a.verdictSelf(domain.Verdict{
			Round: a.task.VerifyRound, OK: false, Remarks: verifyFailureRemarks(reason),
		})
		if err != nil {
			return err
		}
		out = task
		return nil
	})
	return out, restart, err
}

func verifyFailureRemarks(reason domain.FailureReason) string {
	if reason == "" {
		return "verdict was not submitted"
	}
	return "verify failed: " + string(reason)
}

func awaitText(interaction core.Interaction) string {
	if text := strings.TrimSpace(interaction.Title); text != "" {
		return text
	}
	var parts []string
	for _, q := range interaction.FreeText {
		if title := strings.TrimSpace(q.Title); title != "" {
			parts = append(parts, title)
		}
	}
	for _, q := range interaction.Choices {
		if title := strings.TrimSpace(q.Title); title != "" {
			parts = append(parts, title)
		}
	}
	if len(parts) == 0 {
		return noQuestionText
	}
	return strings.Join(parts, "; ")
}

func combineNotes(existing, added string) string {
	existing = strings.TrimSpace(existing)
	added = strings.TrimSpace(added)
	switch {
	case existing == "":
		return added
	case added == "":
		return existing
	default:
		return existing + "\n" + added
	}
}

func cloneTask(task domain.Task) domain.Task {
	data, err := json.Marshal(task)
	if err != nil {
		return task
	}
	var out domain.Task
	if err := json.Unmarshal(data, &out); err != nil {
		return task
	}
	return out
}
