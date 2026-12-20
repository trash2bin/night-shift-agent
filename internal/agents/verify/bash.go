// bash.go: читающий тул bash verify-сессии без доступа к мутациям.
package verify

import (
	"context"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/gate"
)

// аргументы verify-тула bash по контракту.
type BashInput struct {
	Command   string `json:"command" jsonschema:"minLength=1"`
	TimeoutMS *int   `json:"timeout_ms,omitempty"`
}

// результат verify-тула bash по контракту.
type BashOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
	Source    string `json:"source"`
}

func (t *Toolbox) bash(ctx context.Context, _ string, in BashInput) (BashOutput, error) {
	if _, err := t.requireActive(ctx); err != nil {
		return BashOutput{}, err
	}
	timeout, err := t.resolveTimeout(in.TimeoutMS)
	if err != nil {
		return BashOutput{}, err
	}
	result := t.classifier.Classify(in.Command)
	switch result.Class {
	case gate.Read:
	case gate.Forbidden:
		t.logger.Warn("gate refused command", "task", string(t.taskID), "rule", result.Rule, "cause", result.Cause)
		t.noteCode(shared.GateRefusalNote("command", result, in.Command))
		return BashOutput{}, shared.GateRefusal(result)
	default:
		t.logger.Warn("gate required a plan", "task", string(t.taskID), "rule", result.Rule, "cause", result.Cause)
		t.noteCode(shared.GateRefusalNote("command", result, in.Command))
		return BashOutput{}, shared.GateRefusal(result)
	}
	refusal, refused, err := t.readGuard(timeout).Check(ctx, in.Command)
	if err != nil {
		return BashOutput{}, err
	}
	if refused {
		t.logger.Warn("read path refused", "task", string(t.taskID), "rule", refusal.Rule, "cause", refusal.Cause)
		t.noteCode(shared.GateRefusalNote("command", refusal, in.Command))
		return BashOutput{}, shared.GateRefusal(refusal)
	}
	res, err := t.readCommand(ctx, in.Command, timeout)
	if err != nil {
		return BashOutput{}, err
	}
	return BashOutput{
		ExitCode: res.ExitCode, Stdout: string(res.Stdout), Stderr: string(res.Stderr),
		Truncated: res.Truncated, TimedOut: res.TimedOut, Source: in.Command,
	}, nil
}
