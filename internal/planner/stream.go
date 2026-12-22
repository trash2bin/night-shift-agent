// stream.go: потоковое чтение больших оригиналов через target.Streamer для бэкапов.
package planner

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// limitedBuffer сохраняет не больше limit байт, отбрасывая остальное с признаком превышения.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		if len(p) <= remaining {
			_, _ = b.buf.Write(p)
			return len(p), nil
		}
		_, _ = b.buf.Write(p[:remaining])
	}
	if len(p) > 0 {
		b.exceeded = true
	}
	return len(p), nil
}

func appendStreamStderr(res *target.Result, message string) {
	if len(res.Stderr) > 0 && res.Stderr[len(res.Stderr)-1] != '\n' {
		res.Stderr = append(res.Stderr, '\n')
	}
	res.Stderr = append(res.Stderr, message...)
}

// streamRead читает stdout команды потоково в пределах backupMaxBytes и пишет preflight в журнал;
// для sensitive содержимое stdout/stderr не сохраняется в журнал и артефакты.
func (p *Planner) streamRead(
	ctx context.Context,
	task domain.TaskID,
	argv []string,
	sensitive bool,
) (target.Result, error) {
	streamer, ok := p.reader.(target.Streamer)
	if !ok {
		return target.Result{}, errors.New("target reader does not support streaming")
	}
	out := limitedBuffer{limit: p.backupMaxBytes}
	var stderr bytes.Buffer
	res, callErr := streamer.Stream(ctx, target.Command{Argv: append([]string(nil), argv...)}, nil, &out, &stderr)
	res.Stdout = out.buf.Bytes()
	res.Stderr = stderr.Bytes()
	if callErr != nil {
		if target.IsTimeoutError(callErr) {
			res.TimedOut = true
			res.ExitCode = target.TimeoutExitCode
		} else {
			res.ExitCode = target.TransportExitCode
			appendStreamStderr(&res, callErr.Error())
		}
	}
	if res.TimedOut {
		res.ExitCode = target.TimeoutExitCode
	}
	if out.exceeded {
		res.Truncated = true
		appendStreamStderr(&res, fmt.Sprintf("output exceeds backup limit %d bytes", p.backupMaxBytes))
		if res.ExitCode == 0 {
			res.ExitCode = 1
		}
	}
	recorded := res
	if sensitive {
		recorded.Stdout = nil
		recorded.Stderr = nil
	}
	exitCode := target.JournalExitCode(res, callErr)
	if _, recErr := p.recorder.RecordPreflight(task, journal.ActorOps, target.CommandLine(argv),
		exitCode, recorded.Stdout, recorded.Stderr); recErr != nil {
		return res, fmt.Errorf("planner: record streamed read %s: %w", target.CommandLine(argv), recErr)
	}
	return res, nil
}
