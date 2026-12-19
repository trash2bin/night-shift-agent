// recover.go: восстановление задач из файлов состояния после рестарта процесса.
package orchestrator

import (
	"context"
	"errors"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/agents/ops"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// recoverTasks загружает задачи из хранилища в акторы и применяет политику рестарта.
// Ошибки отдельных задач логируются, чтобы одна повреждённая задача не скрывала остальные.
func (s *Service) recoverTasks(ctx context.Context) error {
	if s.prepareRecovery != nil {
		if err := s.prepareRecovery(ctx, s); err != nil {
			return fmt.Errorf("orchestrator: prepare recovery: %w", err)
		}
	}
	tasks, err := s.store.List()
	if err != nil {
		return fmt.Errorf("orchestrator: list tasks for recovery: %w", err)
	}
	for _, task := range tasks {
		if task.State.IsTerminal() {
			continue
		}
		actor, err := s.actor(task.ID)
		if err != nil {
			s.logger.Warn("recover task actor failed", "task", string(task.ID), "error", err)
			continue
		}
		if task.State.Active() {
			if err := actor.persistRecoveredActive(ctx); err != nil {
				s.logger.Warn("persist restored active time failed", "task", string(task.ID), "error", err)
			}
		}
		if err := s.recoverTask(ctx, task); err != nil {
			s.logger.Warn("recover task failed", "task", string(task.ID), "state", task.State, "error", err)
		}
	}
	return nil
}

func (s *Service) recoverTask(ctx context.Context, task domain.Task) error {
	switch task.State {
	case domain.StateExecuting:
		return s.recoverExecuting(ctx, task)
	case domain.StateInvestigating:
		return s.recoverInvestigating(ctx, task)
	case domain.StateVerifying:
		return s.recoverVerifying(ctx, task)
	case domain.StateAwaitingApproval, domain.StateAwaitingReply:
		return s.recoverParked(ctx, task)
	}
	return nil
}

func (s *Service) recoverExecuting(ctx context.Context, task domain.Task) error {
	actor, err := s.actor(task.ID)
	if err != nil {
		return err
	}
	if err := actor.Fail(ctx, domain.FailureInterrupted); err != nil {
		return err
	}
	s.stopSession(ctx, task.ID, task.OpsSessionID)
	return nil
}

func (s *Service) recoverInvestigating(ctx context.Context, task domain.Task) error {
	if s.agent == nil {
		return nil
	}
	if err := s.attachSession(ctx, task.ID, task.OpsSessionID); err == nil {
		return nil
	} else {
		s.logger.Warn("reattach ops session failed", "task", string(task.ID),
			"session_id", task.OpsSessionID, "error", err)
	}
	actor, err := s.actor(task.ID)
	if err != nil {
		return err
	}
	return actor.Fail(ctx, domain.FailureSessionLost)
}

func (s *Service) recoverVerifying(ctx context.Context, task domain.Task) error {
	if s.agent != nil {
		if err := s.attachSession(ctx, task.ID, task.VerifySessionID); err == nil {
			return nil
		} else {
			s.logger.Warn("reattach verify session failed", "task", string(task.ID),
				"session_id", task.VerifySessionID, "error", err)
		}
	}
	actor, err := s.actor(task.ID)
	if err != nil {
		return err
	}
	if err := actor.recoverVerifyingFallback(ctx); err != nil {
		return err
	}
	current, err := actor.Snapshot(ctx)
	if err != nil {
		return err
	}
	if s.resumer == nil {
		s.noteGlobal(task.ID, "ops resumer is not configured after interrupted verification")
		return actor.Fail(ctx, domain.FailureSessionLost)
	}
	if err := s.resumer.ResumeOps(ctx, current, verify.InterruptedMessage()); err != nil {
		s.logger.Error("resume ops after interrupted verification failed",
			"task", string(task.ID), "error", err)
		s.noteGlobal(task.ID, "resume ops after interrupted verification failed: "+err.Error())
		return errors.Join(err, actor.Fail(ctx, domain.FailureSessionLost))
	}
	return nil
}

func (s *Service) recoverParked(ctx context.Context, task domain.Task) error {
	if s.agent == nil || task.OpsSessionID == "" {
		return nil
	}
	if err := s.attachSession(ctx, task.ID, task.OpsSessionID); err != nil {
		s.logger.Warn("reattach parked session failed", "task", string(task.ID),
			"session_id", task.OpsSessionID, "error", err)
	}
	return nil
}

func (s *Service) attachSession(ctx context.Context, taskID domain.TaskID, sessionID string) error {
	if sessionID == "" {
		return errors.New("session id is empty")
	}
	_, err := s.agent.Attach(ctx, sessionID, ops.UserID)
	if err != nil {
		s.noteGlobal(taskID, "attach task session failed: "+err.Error())
	}
	return err
}

func (s *Service) stopSession(ctx context.Context, taskID domain.TaskID, sessionID string) {
	if s.agent == nil || sessionID == "" {
		return
	}
	if err := s.agent.Stop(ctx, sessionID, ops.UserID); err != nil {
		s.logger.Warn("stop interrupted session failed", "task", string(taskID),
			"session_id", sessionID, "error", err)
	}
}

// persistRecoveredActive сохраняет свёрнутое активное время после рестарта до следующих переходов.
func (a *taskActor) persistRecoveredActive(ctx context.Context) error {
	return a.call(ctx, func(a *taskActor) error {
		if !a.task.State.Active() {
			return nil
		}
		return a.svc.store.Save(a.task)
	})
}

// recoverVerifyingFallback переводит прерванную проверку в investigating: раунд уже
// израсходован в файле задачи, поэтому повторный старт verify получит следующий номер.
func (a *taskActor) recoverVerifyingFallback(ctx context.Context) error {
	return a.call(ctx, func(a *taskActor) error {
		if a.task.State != domain.StateVerifying {
			return nil
		}
		next, err := applyTransition(a.task, domain.EventVerifyRejected, func(next *domain.Task) error {
			next.Message = ""
			return nil
		})
		if err != nil {
			return err
		}
		return a.commit(next)
	})
}
