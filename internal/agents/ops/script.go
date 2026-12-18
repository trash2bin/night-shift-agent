// script.go: тул run_script: лимиты, делегирование в песочницу и мост target_read.
package ops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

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

func (t *Toolbox) runScript(ctx context.Context, _ string, in RunScriptInput) (out RunScriptOutput, err error) {
	finish := t.startTool("run_script", "lines="+strconv.Itoa(scriptLineCount(in.Script)))
	defer func() { finish(err) }()

	if _, err := t.requireActive(ctx); err != nil {
		return RunScriptOutput{}, err
	}
	lines := scriptLineCount(in.Script)
	if t.limits.ScriptMaxLines != -1 && lines > t.limits.ScriptMaxLines {
		return RunScriptOutput{}, fmt.Errorf("script has %d lines, limit is %d", lines, t.limits.ScriptMaxLines)
	}
	timeout, err := t.resolveScriptTimeout(in.TimeoutMS)
	if err != nil {
		return RunScriptOutput{}, err
	}
	start := time.Now()
	res, err := t.sandbox.Run(ctx, sandbox.Request{
		Script:     in.Script,
		Stdin:      []byte(in.Stdin),
		Timeout:    timeout,
		OutputCap:  t.limits.ScriptOutputCap,
		TargetRead: t.targetRead,
	})
	if err != nil {
		t.logger.Warn("run_script failed", "task", string(t.taskID), "error", err)
		return RunScriptOutput{}, fmt.Errorf("run_script failed: %w", err)
	}
	if res.TimedOut {
		res.ExitCode = target.TimeoutExitCode
	}
	stdout, truncOut := capBytes(res.Stdout, t.limits.ScriptOutputCap, res.Truncated)
	stderr, truncErr := capBytes(res.Stderr, t.limits.ScriptOutputCap, res.Truncated)
	out = RunScriptOutput{
		ExitCode:  res.ExitCode,
		Stdout:    string(stdout),
		Stderr:    string(stderr),
		Truncated: truncOut || truncErr,
	}
	t.logger.Info("run_script completed",
		"task", string(t.taskID), "exit_code", out.ExitCode,
		"truncated", out.Truncated, "timed_out", res.TimedOut,
		"duration_ms", time.Since(start).Milliseconds())
	return out, nil
}

func (t *Toolbox) resolveScriptTimeout(timeoutMS *int) (time.Duration, error) {
	if timeoutMS == nil {
		return t.limits.CommandTimeout, nil
	}
	return positiveTimeout(timeoutMS)
}

func scriptLineCount(script string) int {
	if script == "" {
		return 0
	}
	count := strings.Count(script, "\n")
	if !strings.HasSuffix(script, "\n") {
		count++
	}
	return count
}
