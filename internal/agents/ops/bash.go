// bash.go: тул bash: гейт, немедленное чтение с журналом и отказы на мутации и запреты.
package ops

import (
	"context"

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
		Stdout:    shared.TruncateRunes(out.Stdout, observeOutputMaxRunes),
		Stderr:    shared.TruncateRunes(out.Stderr, observeOutputMaxRunes),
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
		ExitCode:  res.ExitCode,
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Truncated: res.Truncated,
		TimedOut:  res.TimedOut,
	}, nil
}
