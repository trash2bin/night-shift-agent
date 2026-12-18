// actor.go: горутина-владелец задачи: сериализованные события, фиксация состояния до эффектов.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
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
}

func newTaskActor(svc *Service, task domain.Task) *taskActor {
	return &taskActor{
		svc:    svc,
		id:     task.ID,
		task:   cloneTask(task),
		calls:  make(chan actorCall),
		closed: make(chan struct{}),
	}
}

func (a *taskActor) run() {
	for {
		select {
		case <-a.closed:
			return
		case call := <-a.calls:
			call.resp <- call.fn(a)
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

func (a *taskActor) failSelf(reason domain.FailureReason) error {
	next, err := applyTransition(a.task, domain.EventFail, func(next *domain.Task) error {
		next.FailedFrom = next.State
		next.Failed = reason
		next.Draft = nil
		next.AwaitText = ""
		next.Message = ""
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
	prev := a.task
	next.UpdatedAt = a.svc.now().UTC()
	if next.State != prev.State || strings.TrimSpace(next.Message) == "" {
		next.Message = BuildMessage(next)
	}
	if err := a.svc.store.Save(next); err != nil {
		return err
	}
	a.task = next
	a.emitTransition(prev, next)
	return nil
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
		next, err := applyTransition(a.task, domain.EventModelAnswered, func(next *domain.Task) error {
			next.AwaitText = ""
			next.Message = ""
			return nil
		})
		if err != nil {
			return err
		}
		return a.commit(next)
	})
}

func (a *taskActor) verdict(v domain.Verdict) (domain.Task, error) {
	var out domain.Task
	err := a.call(context.Background(), func(a *taskActor) error {
		if a.task.State != domain.StateVerifying {
			return fmt.Errorf("task %s is not verifying (state %s)", a.id, a.task.State)
		}
		verdictCopy := v
		verdictCopy.Checks = append([]domain.Check(nil), v.Checks...)
		event := domain.EventVerifyRejected
		if v.OK {
			event = domain.EventVerifyPassed
		}
		next, err := applyTransition(a.task, event, func(next *domain.Task) error {
			next.Verdict = &verdictCopy
			next.VerifyRound = v.Round
			next.Message = ""
			if v.OK {
				executor.ResetApproved(next)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := a.commit(next); err != nil {
			return err
		}
		a.appendJournal(journal.NewVerifyEvent(next.ID, verdictCopy))
		a.publish(domain.TaskEvent{
			TS: a.svc.now().UTC(), Task: next.ID, Event: domain.EventVerdict, Verdict: &verdictCopy,
		})
		if v.OK {
			a.appendJournal(journal.NewResultDoneEvent(next.ID))
		}
		out = cloneTask(a.task)
		a.svc.afterTerminal(next)
		return nil
	})
	return out, err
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
