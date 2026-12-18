// bash.go: тул bash: гейт, немедленное чтение с журналом и отказы на мутации и запреты.
package ops

import (
	"context"
	"errors"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
)

// аргументы тула bash по контракту.
type BashInput struct {
	Command   string `json:"command" jsonschema:"minLength=1"`
	TimeoutMS *int   `json:"timeout_ms,omitempty"`
}

// результат тула bash по контракту.
type BashOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
	Source    string `json:"source"`
}

func (t *Toolbox) bash(ctx context.Context, _ string, in BashInput) (out BashOutput, err error) {
	finish := t.startTool("bash", shared.TruncateRunes(in.Command, shared.ArgsSummaryMaxRunes))
	defer func() { finish(err) }()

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
		return BashOutput{}, fmt.Errorf("command is forbidden by rule %s", result.Rule)
	default:
		t.noteCode("gate required a plan for command: " + shared.TruncateRunes(in.Command, 200))
		return BashOutput{}, errors.New("command requires a plan")
	}
	res, err := t.readCommand(ctx, in.Command, timeout)
	if err != nil {
		return BashOutput{}, err
	}
	out = BashOutput{
		ExitCode:  res.ExitCode,
		Stdout:    string(res.Stdout),
		Stderr:    string(res.Stderr),
		Truncated: res.Truncated,
		TimedOut:  res.TimedOut,
		Source:    in.Command,
	}
	code := out.ExitCode
	t.observe(Event{
		Kind: "command", Tool: "bash", Command: in.Command, ExitCode: &code, Status: "ok",
		Truncated: out.Truncated, TimedOut: out.TimedOut,
	})
	return out, nil
}

// мост target_read для run_script: тот же гейт, Reader и журнал с актором ops.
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
		return sandbox.ReadResult{}, fmt.Errorf("command is forbidden by rule %s", result.Rule)
	default:
		t.logger.Warn("target_read rejected by gate", "task", string(t.taskID), "rule", result.Rule)
		t.noteCode("gate required a plan for target_read: " + shared.TruncateRunes(command, 200))
		return sandbox.ReadResult{}, errors.New("command requires a plan")
	}
	t.logger.Info("target_read", "task", string(t.taskID), "command", shared.TruncateRunes(command, shared.ArgsSummaryMaxRunes))
	res, err := t.readCommand(ctx, command, t.limits.CommandTimeout)
	if err != nil {
		return sandbox.ReadResult{}, err
	}
	return sandbox.ReadResult{
		ExitCode:  res.ExitCode,
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Truncated: res.Truncated,
		TimedOut:  res.TimedOut,
	}, nil
}
