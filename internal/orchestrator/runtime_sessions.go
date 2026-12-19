// runtime_sessions.go: потоки событий ops/verify-сессий, старт проверки и перезапуск после сбоя.
package orchestrator

import (
	"context"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func (r *Runtime) startWatcher(info *trackedSession, session core.Session) {
	switch info.kind {
	case sessionOps:
		if info.ops == nil {
			return
		}
		go r.consumeOps(session, info)
	case sessionVerify:
		if info.verify == nil {
			return
		}
		go r.consumeVerify(session, info)
	}
}

func (r *Runtime) consumeOps(session core.Session, info *trackedSession) {
	var terminal *core.SessionResult
	for ev := range session.Events {
		r.observeCoreEventKind(sessionOps, info.taskID, ev)
		switch ev.Kind {
		case core.EventInteraction:
			r.handleInteraction(info.taskID, ev.Interaction)
		case core.EventCompleted, core.EventFailed:
			if ev.Result != nil {
				terminal = cloneSessionResult(ev.Result)
				r.publishUsage(info.taskID, *terminal)
			}
		case core.EventCancelled, core.EventSuperseded, core.EventExpired:
			terminal = &core.SessionResult{Status: core.StatusCancelled, Error: ev.Error}
		}
	}
	if terminal == nil {
		if r.sessionStillLive(session.ID) {
			return
		}
		terminal = &core.SessionResult{Status: core.StatusCancelled}
	}
	r.untrack(info)
	svc, err := r.getService()
	if err != nil {
		r.logger.Warn("ops session finished without service", "task", string(info.taskID), "error", err)
		return
	}
	if err := svc.ApplyOpsResult(context.Background(), info.taskID, *terminal); err != nil {
		r.logger.Warn("apply ops session result failed",
			"task", string(info.taskID), "status", string(terminal.Status), "error", err)
		return
	}
	if terminal.Status == core.StatusSucceeded {
		r.startVerify(info.taskID)
	}
}

func (r *Runtime) consumeVerify(session core.Session, info *trackedSession) {
	var terminal *core.SessionResult
	for ev := range session.Events {
		r.observeCoreEventKind(sessionVerify, info.taskID, ev)
		switch ev.Kind {
		case core.EventCompleted, core.EventFailed:
			if ev.Result != nil {
				terminal = cloneSessionResult(ev.Result)
				r.publishUsage(info.taskID, *terminal)
			}
		case core.EventCancelled, core.EventSuperseded, core.EventExpired:
			terminal = &core.SessionResult{Status: core.StatusCancelled, Error: ev.Error}
		}
	}
	if terminal == nil {
		if r.sessionStillLive(session.ID) {
			return
		}
		terminal = &core.SessionResult{Status: core.StatusCancelled}
	}
	r.untrack(info)
	svc, err := r.getService()
	if err != nil {
		r.logger.Warn("verify session finished without service", "task", string(info.taskID), "error", err)
		return
	}
	verdict, ok := info.verify.ConsumeVerdict()
	var verdictPtr *domain.Verdict
	if ok {
		copied := verdict
		copied.Checks = append([]domain.Check(nil), verdict.Checks...)
		verdictPtr = &copied
	}
	restart, err := svc.ApplyVerifyOutcome(context.Background(), info.taskID, *terminal, verdictPtr)
	if err != nil {
		r.logger.Warn("apply verify outcome failed",
			"task", string(info.taskID), "status", string(terminal.Status), "error", err)
		return
	}
	if !restart {
		return
	}
	reason := verifyRestartReason(*terminal)
	r.restartVerify(info, reason)
}

func (r *Runtime) startVerify(taskID domain.TaskID) {
	svc, err := r.getService()
	if err != nil {
		return
	}
	ctx := context.Background()
	if err := svc.ApplyVerifyStarted(ctx, taskID); err != nil {
		r.logger.Warn("verify round start refused", "task", string(taskID), "error", err)
		return
	}
	task, err := r.snapshot(taskID)
	if err != nil || task.State != domain.StateVerifying {
		if err != nil {
			r.logger.Warn("snapshot verifying task failed", "task", string(taskID), "error", err)
		}
		return
	}
	input, err := verify.BuildInput(task)
	if err != nil {
		r.failVerifyStart(ctx, taskID, err)
		return
	}
	toolbox, err := r.newVerifyToolbox(task)
	if err != nil {
		r.failVerifyStart(ctx, taskID, err)
		return
	}
	session, err := verify.StartNewRound(ctx, r.agent, verify.StartParams{
		TaskID:     taskID,
		Repository: svc,
		Providers:  r.providers,
		Text:       input,
		Language:   r.cfg.Language,
		Tools:      toolbox,
		Budget:     r.budget,
	})
	if err != nil {
		r.failVerifyStart(ctx, taskID, err)
		return
	}
	info := &trackedSession{
		taskID: taskID, kind: sessionVerify, verify: toolbox,
		sessionID: session.ID, conversationID: session.ConversationID,
	}
	r.track(info)
	go r.consumeVerify(session, info)
}

func (r *Runtime) failVerifyStart(ctx context.Context, taskID domain.TaskID, cause error) {
	r.logger.Error("start verify session failed", "task", string(taskID), "error", cause)
	r.noteGlobal(taskID, "verify session start failed: "+cause.Error())
	svc, err := r.getService()
	if err != nil {
		return
	}
	if _, failErr := svc.ApplyVerifyFailure(ctx, taskID, ""); failErr != nil {
		r.logger.Warn("apply verify start failure failed", "task", string(taskID), "error", failErr)
	}
}

func (r *Runtime) restartVerify(info *trackedSession, reason domain.FailureReason) {
	svc, err := r.getService()
	if err != nil {
		return
	}
	ctx := context.Background()
	task, err := r.snapshot(info.taskID)
	if err != nil {
		r.logger.Warn("restart verify snapshot failed", "task", string(info.taskID), "error", err)
		r.noteGlobal(info.taskID, "verify session restart snapshot failed: "+err.Error())
		return
	}
	session, err := verify.RestartRound(ctx, r.agent, verify.StartParams{
		TaskID:         info.taskID,
		Repository:     svc,
		Providers:      r.providers,
		ConversationID: task.VerifyConversationID,
		Language:       r.cfg.Language,
		Tools:          info.verify,
		Budget:         r.budget,
	}, string(reason))
	if err != nil {
		r.logger.Error("restart verify session failed", "task", string(info.taskID), "error", err)
		r.noteGlobal(info.taskID, "verify session restart failed: "+err.Error())
		if _, failErr := svc.ApplyVerifyFailure(ctx, info.taskID, reason); failErr != nil {
			r.logger.Warn("apply verify restart failure failed", "task", string(info.taskID), "error", failErr)
		}
		return
	}
	next := &trackedSession{
		taskID: info.taskID, kind: sessionVerify, verify: info.verify,
		sessionID: session.ID, conversationID: session.ConversationID,
	}
	r.track(next)
	go r.consumeVerify(session, next)
}

func (r *Runtime) handleInteraction(taskID domain.TaskID, interaction *core.Interaction) {
	if interaction == nil || interaction.Kind != core.InteractionKindQuestion {
		return
	}
	task, err := r.snapshot(taskID)
	if err != nil {
		return
	}
	if task.State != domain.StateInvestigating && task.State != domain.StateExecuting {
		return
	}
	svc, err := r.getService()
	if err != nil {
		return
	}
	if err := svc.ApplyQuestion(context.Background(), taskID, *interaction); err != nil {
		r.logger.Warn("apply ask_user interaction failed", "task", string(taskID), "error", err)
	}
}

func (r *Runtime) observeCoreEvent(taskID domain.TaskID, ev core.Event) {
	r.observeCoreEventKind(sessionVerify, taskID, ev)
}

func (r *Runtime) observeCoreEventKind(kind sessionKind, taskID domain.TaskID, ev core.Event) {
	svc, err := r.getService()
	if err != nil {
		return
	}
	switch ev.Kind {
	case core.EventText, core.EventThinking:
		if ev.Text == "" {
			return
		}
		phase := "text"
		if ev.Kind == core.EventThinking {
			phase = "thinking"
		}
		svc.publish(taskID, domain.TaskEvent{
			TS: time.Now().UTC(), Task: taskID, Event: domain.EventModel,
			Phase: phase, Detail: ev.Text,
		})
	case core.EventToolStarted:
		if kind == sessionOps {
			return
		}
		svc.publish(taskID, domain.TaskEvent{
			TS: time.Now().UTC(), Task: taskID, Event: domain.EventTool,
			Tool: ev.ToolName, Phase: "started", Status: "running",
		})
	case core.EventToolFinished:
		if kind == sessionOps && (ev.Failure == "" || ev.Failure == core.ToolFailureToolError) {
			return
		}
		status := "ok"
		if ev.Failure != "" {
			status = "error"
		}
		svc.publish(taskID, domain.TaskEvent{
			TS: time.Now().UTC(), Task: taskID, Event: domain.EventTool,
			Tool: ev.ToolName, Phase: "finished", Status: status, Error: ev.Error,
			Output: shared.TruncateRunes(string(ev.Output), 4000),
		})
	case core.EventBudget:
		if ev.Budget == nil {
			return
		}
		svc.publish(taskID, domain.TaskEvent{
			TS: time.Now().UTC(), Task: taskID, Event: domain.EventWarning,
			WarningCode: string(ev.WarningCode),
			Budget: &domain.BudgetEvent{
				Resource: string(ev.Budget.Resource),
				Limit:    ev.Budget.Limit,
				Used:     ev.Budget.Used,
			},
		})
	case core.EventWarning:
		svc.publish(taskID, domain.TaskEvent{
			TS: time.Now().UTC(), Task: taskID, Event: domain.EventWarning,
			WarningCode: string(ev.WarningCode), Detail: ev.Text,
		})
	}
}

func (r *Runtime) publishUsage(taskID domain.TaskID, result core.SessionResult) {
	if result.InputTokens == 0 && result.OutputTokens == 0 && result.CostUSD == 0 &&
		result.Turns == 0 && result.ToolCalls == 0 && result.ReasoningTokens == 0 &&
		result.CacheReadTokens == 0 && result.CacheWriteTokens == 0 {
		return
	}
	svc, err := r.getService()
	if err != nil {
		return
	}
	if err := svc.recordUsage(context.Background(), taskID, result); err != nil {
		r.logger.Warn("record task usage failed", "task", string(taskID), "error", err)
	}
	published := domain.TaskEvent{
		TS: time.Now().UTC(), Task: taskID, Event: domain.EventUsage,
		InputTokens: result.InputTokens, OutputTokens: result.OutputTokens,
		Cost: result.CostUSD, Currency: result.Currency,
		Turns: result.Turns, ToolCalls: result.ToolCalls,
	}
	if task, err := r.snapshot(taskID); err == nil && task.Usage != nil {
		published.InputTokens = task.Usage.InputTokens
		published.OutputTokens = task.Usage.OutputTokens
		published.Cost = task.Usage.Cost
		published.Currency = task.Usage.Currency
		published.Turns = task.Usage.Turns
		published.ToolCalls = task.Usage.ToolCalls
	}
	svc.publish(taskID, published)
}

func (r *Runtime) sessionStillLive(sessionID string) bool {
	state, err := r.agent.State(context.Background(), sessionID, shared.UserID)
	if err != nil {
		return false
	}
	return state.Status.Live()
}

func cloneSessionResult(result *core.SessionResult) *core.SessionResult {
	copied := *result
	return &copied
}

func verifyRestartReason(result core.SessionResult) domain.FailureReason {
	if result.Reason == core.StopReasonLLMError {
		return domain.FailureLLMError
	}
	return domain.FailureSSHError
}
