// read.go: исполнение читающих команд verify-сессии с журналом и мост target_read.
package verify

import (
	"context"
	"errors"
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
		t.logger.Warn("target_read rejected by gate", "task", string(t.taskID), "rule", result.Rule)
		t.noteCode("gate refused target_read (rule " + result.Rule + "): " + shared.TruncateRunes(command, 200))
		return sandbox.ReadResult{}, errors.New("command is forbidden by rule " + result.Rule)
	default:
		t.logger.Warn("target_read rejected by gate", "task", string(t.taskID), "reason", "plan required")
		t.noteCode("gate required a plan for target_read: " + shared.TruncateRunes(command, 200))
		return sandbox.ReadResult{}, errors.New("command requires a plan")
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
