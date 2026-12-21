// record.go: журналирование команд вызывающим слоем: запись command с exit_code и артефактом вывода.
package executor

import (
	"context"
	"errors"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Записывает команды в журнал задач и артефакты вывода; адаптер target журнал не ведёт.
type Recorder struct {
	inner *journal.Recorder
}

// Создаёт рекордер поверх открытого журнала и хранилища артефактов вывода.
func NewRecorder(writer *journal.Writer, outputs *journal.Outputs) (*Recorder, error) {
	inner, err := journal.NewRecorder(writer, outputs)
	if err != nil {
		return nil, err
	}
	return &Recorder{inner: inner}, nil
}

// Код возврата для журнала: обрыв транспорта — 255, таймаут — 124, иначе код результата.
func JournalExitCode(res target.Result, callErr error) int {
	return target.JournalExitCode(res, callErr)
}

// Пишет запись command с дайджестом и файлом полного вывода; правило одно для всех команд.
func (r *Recorder) RecordCommand(
	task domain.TaskID,
	actor journal.Actor,
	command string,
	res target.Result,
	callErr error,
) (journal.Output, error) {
	return r.inner.Record(task, actor, command, JournalExitCode(res, callErr), res.Stdout, res.Stderr)
}

// Пишет служебную preflight-команду с пометкой preflight: true.
func (r *Recorder) RecordCommandPreflight(
	task domain.TaskID,
	actor journal.Actor,
	command string,
	res target.Result,
	callErr error,
) (journal.Output, error) {
	return r.inner.RecordPreflight(task, actor, command, JournalExitCode(res, callErr), res.Stdout, res.Stderr)
}

// Читающий адаптер с журналированием: обёртка вызывающего слоя вокруг target.Reader.
type JournaledReader struct {
	Reader    target.Reader
	Recorder  *Recorder
	Task      domain.TaskID
	Actor     journal.Actor
	Preflight bool
}

// Читает с меткой команды для журнала по умолчанию — CommandLine(argv).
func (j *JournaledReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	return j.ReadLabeled(ctx, cmd, target.CommandLine(cmd.Argv))
}

// Читает команду и пишет в журнал явную строку (например, исходную команду bash без обёртки).
func (j *JournaledReader) ReadLabeled(ctx context.Context, cmd target.Command, label string) (target.Result, error) {
	res, err := j.Reader.Read(ctx, cmd)
	if recErr := j.record(label, res, err); recErr != nil {
		return res, errors.Join(err, recErr)
	}
	return res, err
}

// Мутирующий адаптер с журналированием для исполнения действий плана.
type JournaledExecutor struct {
	Executor target.Executor
	Recorder *Recorder
	Task     domain.TaskID
	Actor    journal.Actor
}

// Исполняет команду и пишет в журнал строку команды.
func (j *JournaledExecutor) Exec(ctx context.Context, cmd target.Command) (target.Result, error) {
	return j.ExecLabeled(ctx, cmd, target.CommandLine(cmd.Argv))
}

// Исполняет команду и пишет в журнал явную строку.
func (j *JournaledExecutor) ExecLabeled(ctx context.Context, cmd target.Command, label string) (target.Result, error) {
	res, err := j.Executor.Exec(ctx, cmd)
	if recErr := j.record(label, res, err); recErr != nil {
		return res, errors.Join(err, recErr)
	}
	return res, err
}

func (j *JournaledReader) record(label string, res target.Result, err error) error {
	if j.Recorder == nil {
		return errors.New("executor journaled reader: recorder is required")
	}
	var recErr error
	if j.Preflight {
		_, recErr = j.Recorder.RecordCommandPreflight(j.Task, j.Actor, label, res, err)
	} else {
		_, recErr = j.Recorder.RecordCommand(j.Task, j.Actor, label, res, err)
	}
	return recErr
}

func (j *JournaledExecutor) record(label string, res target.Result, err error) error {
	if j.Recorder == nil {
		return errors.New("executor journaled executor: recorder is required")
	}
	_, recErr := j.Recorder.RecordCommand(j.Task, j.Actor, label, res, err)
	return recErr
}
