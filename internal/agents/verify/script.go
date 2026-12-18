// script.go: тул run_script verify-сессии: те же пределы и читающий мост target_read.
package verify

import (
	"context"
	"fmt"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// аргументы run_script по контракту.
type RunScriptInput struct {
	Script    string `json:"script" jsonschema:"minLength=1"`
	Stdin     string `json:"stdin,omitempty"`
	TimeoutMS *int   `json:"timeout_ms,omitempty"`
}

// результат run_script по контракту.
type RunScriptOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

func (t *Toolbox) runScript(ctx context.Context, _ string, in RunScriptInput) (RunScriptOutput, error) {
	if _, err := t.requireActive(ctx); err != nil {
		return RunScriptOutput{}, err
	}
	lines := shared.ScriptLineCount(in.Script)
	if t.limits.ScriptMaxLines != -1 && lines > t.limits.ScriptMaxLines {
		return RunScriptOutput{}, fmt.Errorf("script has %d lines, limit is %d", lines, t.limits.ScriptMaxLines)
	}
	var timeout time.Duration
	if in.TimeoutMS == nil {
		timeout = t.limits.CommandTimeout
	} else {
		var err error
		timeout, err = shared.PositiveTimeout(in.TimeoutMS)
		if err != nil {
			return RunScriptOutput{}, err
		}
	}
	start := time.Now()
	res, err := t.sandbox.Run(ctx, sandbox.Request{
		Script: in.Script, Stdin: []byte(in.Stdin), Timeout: timeout,
		OutputCap: t.limits.ScriptOutputCap, TargetRead: t.targetRead,
	})
	if err != nil {
		t.logger.Warn("run_script failed", "task", string(t.taskID), "error", err)
		return RunScriptOutput{}, fmt.Errorf("run_script failed: %w", err)
	}
	if res.TimedOut {
		res.ExitCode = target.TimeoutExitCode
	}
	stdout, truncOut := shared.CapBytes(res.Stdout, t.limits.ScriptOutputCap, res.Truncated)
	stderr, truncErr := shared.CapBytes(res.Stderr, t.limits.ScriptOutputCap, res.Truncated)
	out := RunScriptOutput{
		ExitCode: res.ExitCode, Stdout: string(stdout), Stderr: string(stderr),
		Truncated: truncOut || truncErr,
	}
	t.logger.Info("run_script completed",
		"task", string(t.taskID), "exit_code", out.ExitCode,
		"truncated", out.Truncated, "timed_out", res.TimedOut,
		"duration_ms", time.Since(start).Milliseconds())
	return out, nil
}
