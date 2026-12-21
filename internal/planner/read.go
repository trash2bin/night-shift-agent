// read.go: чтения планировщика через адаптер target с журналом command (actor: ops).
package planner

import (
	"context"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// taskReader — target.Reader с задачей и журналом чтений планировщика.
type taskReader struct {
	p    *Planner
	task domain.TaskID
}

func (r taskReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	return r.p.read(ctx, r.task, cmd.Argv, cmd.Stdin)
}

// read исполняет читающую команду на сервере и пишет запись command с actor: ops.
func (p *Planner) read(ctx context.Context, task domain.TaskID, argv []string, stdin []byte) (target.Result, error) {
	return p.readMode(ctx, task, argv, stdin, false)
}

// readRedacted читает команду, но не сохраняет её stdout/stderr в журнал и артефакты:
// используется для чтения старого содержимого чувствительного file_write.
func (p *Planner) readRedacted(ctx context.Context, task domain.TaskID, argv []string, stdin []byte) (target.Result, error) {
	return p.readMode(ctx, task, argv, stdin, true)
}

func (p *Planner) readMode(
	ctx context.Context,
	task domain.TaskID,
	argv []string,
	stdin []byte,
	redact bool,
) (target.Result, error) {
	res, err := p.reader.Read(ctx, target.Command{Argv: argv, Stdin: stdin})
	recorded := res
	if redact {
		recorded.Stdout = nil
		recorded.Stderr = nil
	}
	_, recErr := p.recorder.RecordPreflight(task, journal.ActorOps, target.CommandLine(argv),
		target.JournalExitCode(res, err), recorded.Stdout, recorded.Stderr)
	if recErr != nil {
		return res, fmt.Errorf("planner: record read %s: %w", target.CommandLine(argv), recErr)
	}
	return res, err
}
