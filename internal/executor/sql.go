// sql.go: исполнение sql_exec с бэкапом, проверкой, undo и журналом.
package executor

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func (e *Executor) executeSQL(
	ctx context.Context,
	task *domain.Task,
	entry *domain.ApprovedAction,
) (execOutcome, error) {
	action := entry.Action
	if action.SQL == nil {
		return execOutcome{}, fmt.Errorf("%w: sql_exec action has no sql parameters", ErrPlanStale)
	}
	if entry.Preview.SQL == nil {
		return execOutcome{}, fmt.Errorf("%w: sql_exec action has no SQL preview", ErrPlanStale)
	}
	if e.dbWriter == nil {
		return execOutcome{}, errors.New("executor: database writer is not configured")
	}
	if err := e.ensureBackup(ctx, task.ID, entry, action.SQL); err != nil {
		return execOutcome{}, err
	}
	expected := make([]db.ExpectedTable, 0, len(entry.Preview.SQL.Tables))
	for _, table := range entry.Preview.SQL.Tables {
		expected = append(expected, db.ExpectedTable{
			Table: table.Table, Kind: table.Kind, PrimaryKey: append([]string(nil), table.PrimaryKey...),
			RowsAffected: table.RowsAffected, Fingerprint: table.Fingerprint,
		})
	}
	req := db.ExecuteRequest{
		Database: action.SQL.Database, Host: action.SQL.Host, Port: action.SQL.Port,
		SQL: action.SQL.SQL, Expected: expected,
		UndoPath: entry.Preview.SQL.UndoLog, UndoPending: entry.Preview.SQL.UndoPending,
		Observe: e.sqlObserver(task.ID, action.SQL.Database),
	}
	res, execErr := e.dbWriter.Execute(ctx, req)
	outputFile := ""
	if res.Started && e.outputs != nil {
		if saved, err := e.outputs.SavePrivate(task.ID, []byte(res.StdoutSummary), []byte(res.Stderr)); err == nil {
			outputFile = saved.Path
		}
	}
	if res.Started {
		exitCode := res.ExitCode
		rows := res.RowsAffected
		undo := res.UndoLog
		if execErr != nil && !errors.Is(execErr, db.ErrPlanStale) {
			rows = 0
			undo = ""
			if exitCode == 0 {
				exitCode = 1
			}
		}
		errText := res.Stderr
		if errText == "" && execErr != nil {
			errText = execErr.Error()
		}
		ev := journal.NewSQLExecEvent(task.ID, action.SQL.Database, action.SQL.SQL, exitCode, rows, undo, outputFile, errText)
		if err := e.writer.Append(ev); err != nil && execErr == nil {
			execErr = fmt.Errorf("executor: journal sql_exec: %w", err)
		}
	}
	if execErr != nil {
		if errors.Is(execErr, db.ErrPlanStale) {
			detail := ""
			if stale, ok := errors.AsType[*db.StaleError](execErr); ok {
				detail = stale.Detail
			}
			return execOutcome{}, fmt.Errorf("%w: %s", ErrPlanStale, detail)
		}
		return execOutcome{}, execErr
	}
	fact := &domain.ExecutionSQLFact{
		Database: action.SQL.Database, SQL: action.SQL.SQL, RowsAffected: res.RowsAffected,
		Tables: make([]domain.ExecutionSQLTable, 0, len(res.Tables)),
	}
	for _, table := range res.Tables {
		fact.Tables = append(fact.Tables, domain.ExecutionSQLTable{
			Table: table.Table, RowsAffected: table.RowsAffected, PKs: table.PKs,
			Fingerprint: table.Fingerprint, UndoLog: table.UndoLog,
			Before: table.Before, After: table.After,
		})
	}
	return execOutcome{
		result: target.Result{ExitCode: res.ExitCode, Stdout: []byte(res.StdoutSummary), Stderr: []byte(res.Stderr),
			TimedOut: res.TimedOut},
		exitCode: res.ExitCode, rowsAffected: res.RowsAffected, sqlFact: fact,
	}, nil
}

func (e *Executor) sqlObserver(taskID domain.TaskID, database string) db.ObserveFunc {
	return func(obs db.QueryObservation) {
		if e.outputs == nil || e.writer == nil {
			return
		}
		saved, err := e.outputs.SavePrivate(taskID, obs.Stdout, obs.Stderr)
		outputFile := ""
		if err == nil {
			outputFile = saved.Path
		}
		ev := journal.NewDBQueryEvent(taskID, journal.ActorOps, database, obs.SQL,
			obs.ExitCode, obs.Rows, len(obs.Columns), obs.Truncated, outputFile, string(obs.Stderr))
		_ = e.writer.Append(ev)
	}
}

func (e *Executor) ensureBackup(
	ctx context.Context,
	taskID domain.TaskID,
	entry *domain.ApprovedAction,
	action *domain.SQLAction,
) error {
	path := entry.Preview.Backup
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: sql_exec action has no backup path", ErrPlanStale)
	}
	if e.backupReusable(path, action) {
		return nil
	}
	dump, dumpErr := e.dbWriter.Dump(ctx, db.DumpRequest{
		Database: action.Database, Host: action.Host, Port: action.Port, Path: path,
	})
	dumpExit := 0
	if dumpErr != nil || !dump.OK {
		dumpExit = 1
	}
	backupEvent := journal.NewDBBackupEvent(taskID, path, action.Database, dump.Size, dump.SHA256, dumpExit)
	if err := e.writer.Append(backupEvent); err != nil && dumpErr == nil {
		dumpErr = fmt.Errorf("executor: journal backup: %w", err)
	}
	if dumpErr != nil {
		return fmt.Errorf("precondition_failed: backup %s: %w", path, dumpErr)
	}
	if !dump.OK {
		return fmt.Errorf("precondition_failed: backup %s failed: %s", path, strings.TrimSpace(dump.Stderr))
	}
	verify, verifyErr := e.dbWriter.Restore(ctx, db.RestoreRequest{
		Database: action.Database, Host: action.Host, Port: action.Port, Path: path,
	})
	ok := verifyErr == nil && verify.Verified
	if err := e.writer.Append(journal.NewBackupVerifyEvent(taskID, path, ok)); err != nil && verifyErr == nil {
		verifyErr = fmt.Errorf("executor: journal backup verify: %w", err)
	}
	if verifyErr != nil || !ok {
		if verifyErr != nil {
			return fmt.Errorf("precondition_failed: backup verify %s: %w", path, verifyErr)
		}
		return fmt.Errorf("precondition_failed: backup verify %s failed: %s", path, strings.TrimSpace(verify.Stderr))
	}
	return nil
}

func (e *Executor) backupReusable(path string, action *domain.SQLAction) bool {
	meta, err := db.ReadBackupMeta(path)
	if err != nil || !meta.Verified {
		return false
	}
	if meta.Database != action.Database || meta.Host != action.Host || meta.Port != action.Port {
		return false
	}
	return db.VerifyBackupFile(path, meta) == nil
}
