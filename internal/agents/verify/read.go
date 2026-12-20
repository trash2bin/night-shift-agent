// read.go: исполнение читающих команд verify-сессии с журналом и мост target_read.
package verify

import (
	"context"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func (t *Toolbox) readCommand(ctx context.Context, command string, timeout time.Duration) (target.Result, error) {
	return shared.ReadCommand(ctx, shared.ReadOptions{
		TaskID: t.taskID, Actor: journal.ActorVerify, Command: command, Timeout: timeout,
		OutputCap: t.limits.ReadOutputCap, Reader: t.reader, Recorder: t.recorder, Logger: t.logger,
	})
}

func (t *Toolbox) targetRead(ctx context.Context, command string) (sandbox.ReadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := t.requireActive(ctx); err != nil {
		return sandbox.ReadResult{}, err
	}
	result := t.classifier.Classify(command)
	switch result.Class {
	case gate.Read:
	case gate.Forbidden:
		t.logger.Warn("target_read rejected by gate", "task", string(t.taskID), "rule", result.Rule, "cause", result.Cause)
		t.noteCode(shared.GateRefusalNote("target_read", result, command))
		return sandbox.ReadResult{}, shared.GateRefusal(result)
	default:
		t.logger.Warn("target_read rejected by gate", "task", string(t.taskID), "rule", result.Rule, "cause", result.Cause)
		t.noteCode(shared.GateRefusalNote("target_read", result, command))
		return sandbox.ReadResult{}, shared.GateRefusal(result)
	}
	refusal, refused, err := t.readGuard(t.limits.CommandTimeout).Check(ctx, command)
	if err != nil {
		return sandbox.ReadResult{}, err
	}
	if refused {
		t.logger.Warn("target_read path refused", "task", string(t.taskID), "rule", refusal.Rule, "cause", refusal.Cause)
		t.noteCode(shared.GateRefusalNote("target_read", refusal, command))
		return sandbox.ReadResult{}, shared.GateRefusal(refusal)
	}
	t.logger.Info("target_read", "task", string(t.taskID), "command", shared.TruncateRunes(command, shared.ArgsSummaryMaxRunes))
	res, err := t.readCommand(ctx, command, t.limits.CommandTimeout)
	if err != nil {
		return sandbox.ReadResult{}, err
	}
	return sandbox.ReadResult{
		ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr,
		Truncated: res.Truncated, TimedOut: res.TimedOut,
	}, nil
}
