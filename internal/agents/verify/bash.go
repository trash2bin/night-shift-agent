// bash.go: читающий тул bash verify-сессии без доступа к мутациям.
package verify

import (
	"context"
	"errors"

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
		t.noteCode("gate refused command (rule " + result.Rule + "): " + shared.TruncateRunes(in.Command, 200))
		return BashOutput{}, errors.New("command is forbidden by rule " + result.Rule)
	default:
		t.noteCode("gate required a plan for command: " + shared.TruncateRunes(in.Command, 200))
		return BashOutput{}, errors.New("command requires a plan")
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
