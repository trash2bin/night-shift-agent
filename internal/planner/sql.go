// sql.go: действие sql_exec, параметры подключения и предпросмотр с путями бэкапа/undo.
package planner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func (p *Planner) parseSQLActionInput(input ActionInput, index int, reason string) (domain.Action, error) {
	if input.SQL == nil || input.Command != nil || input.File != nil || input.Script != nil {
		return domain.Action{}, errors.New("schema_error: sql_exec action requires only sql field")
	}
	if input.Repeat != nil && *input.Repeat != 1 {
		return domain.Action{}, errors.New("schema_error: sql_exec repeat must be 1")
	}
	database := strings.TrimSpace(input.SQL.Database)
	if database == "" {
		return domain.Action{}, errors.New("schema_error: database is required for sql_exec")
	}
	rawSQL := strings.TrimSpace(input.SQL.SQL)
	if rawSQL == "" {
		return domain.Action{}, errors.New("schema_error: sql is required for sql_exec")
	}
	ep, err := p.dbConfig.ResolveEndpoint(database, strings.TrimSpace(input.SQL.Host), input.SQL.Port)
	if err != nil {
		return domain.Action{}, err
	}
	if _, err := db.CheckWrite(rawSQL); err != nil {
		return domain.Action{}, fmt.Errorf("schema_error: %w", err)
	}
	return domain.Action{
		Index: index,
		Kind:  domain.ActionKindSQLExec,
		SQL: &domain.SQLAction{
			Database: ep.Database,
			SQL:      rawSQL,
			Host:     ep.Host,
			Port:     ep.Port,
		},
		Reason: reason,
		Repeat: 1,
	}, nil
}

func (p *Planner) validateSQLAction(
	ctx context.Context,
	taskID domain.TaskID,
	action domain.Action,
) error {
	if p.dbReader == nil {
		return errors.New("schema_error: database reader is not configured")
	}
	if action.SQL == nil {
		return errors.New("schema_error: sql_exec action is missing sql field")
	}
	ep, err := p.dbConfig.ResolveStoredEndpoint(action.SQL.Database, action.SQL.Host, action.SQL.Port)
	if err != nil {
		return err
	}
	_, err = p.dbReader.Preview(ctx, db.PreviewRequest{
		Database: ep.Database, Host: ep.Host, Port: ep.Port,
		SQL: action.SQL.SQL, Full: false,
		Observe: p.dbObserver(taskID, ep.Database),
	})
	if err != nil {
		return mapDBPlanError(err)
	}
	return nil
}

func (p *Planner) previewSQLAction(
	ctx context.Context,
	taskID domain.TaskID,
	planID string,
	action domain.Action,
) (domain.Preview, error) {
	if action.SQL == nil {
		return domain.Preview{}, errors.New("schema_error: sql_exec action is missing sql field")
	}
	if p.dbReader == nil {
		return domain.Preview{}, errors.New("schema_error: database reader is not configured")
	}
	ep, err := p.dbConfig.ResolveStoredEndpoint(action.SQL.Database, action.SQL.Host, action.SQL.Port)
	if err != nil {
		return domain.Preview{}, err
	}
	preview, err := p.dbReader.Preview(ctx, db.PreviewRequest{
		Database: ep.Database, Host: ep.Host, Port: ep.Port,
		SQL: action.SQL.SQL, Full: true,
		Observe: p.dbObserver(taskID, ep.Database),
	})
	if err != nil {
		return domain.Preview{}, mapDBPlanError(err)
	}
	sqlPreview := &domain.SQLPreview{
		Database:     ep.Database,
		Statement:    preview.Statement,
		Tables:       make([]domain.SQLTablePreview, 0, len(preview.Tables)),
		RowsAffected: preview.RowsAffected,
	}
	dir := filepath.Join(p.backupsRoot, string(taskID), "db", planID, db.SanitizeName(ep.Database))
	backupPath := p.dbConfig.BackupPath(string(taskID), planID, ep)
	undoLog := filepath.Join(dir, fmt.Sprintf("undo-%d.jsonl", action.Index))
	undoPending := undoLog + ".pending"
	sqlPreview.UndoLog = undoLog
	sqlPreview.UndoPending = undoPending
	for _, table := range preview.Tables {
		pks := table.PKs
		if pks == nil {
			pks = []map[string]any{}
		}
		examples := table.Examples
		if examples == nil {
			examples = []map[string]any{}
		}
		primaryKey := table.PrimaryKey
		if primaryKey == nil {
			primaryKey = []string{}
		}
		sqlPreview.Tables = append(sqlPreview.Tables, domain.SQLTablePreview{
			Table: table.Table, Kind: table.Kind, PrimaryKey: primaryKey,
			RowsAffected: table.RowsAffected, PKs: pks, Fingerprint: table.Fingerprint, Examples: examples,
			Before: table.Before,
		})
	}
	rollback := buildSQLRollback(ep.Database, backupPath, undoLog, preview)
	return domain.Preview{
		Backup:              backupPath,
		Rollback:            rollback,
		RiskTags:            []string{"data_write"},
		ModelClaimsMismatch: []string{},
		SQL:                 sqlPreview,
	}, nil
}

func buildSQLRollback(database, backupPath, undoLog string, preview db.Preview) string {
	parts := []string{
		fmt.Sprintf("restore database %s manually from backup %s or apply undo log %s", database, backupPath, undoLog),
		"sequences are not rolled back",
	}
	if preview.Statement == "delete" && len(preview.Tables) > 1 {
		names := make([]string, 0, len(preview.Tables)-1)
		for _, table := range preview.Tables[1:] {
			names = append(names, table.Table)
		}
		parts = append(parts, "cascade deletes affect "+strings.Join(names, ", "))
	}
	parts = append(parts, "backup stays in the state volume and must be restored by an operator")
	return strings.Join(parts, "; ")
}

func mapDBPlanError(err error) error {
	if guardErr, ok := errors.AsType[*db.GuardError](err); ok {
		return fmt.Errorf("schema_error: %w", guardErr)
	}
	return err
}

func (p *Planner) dbObserver(taskID domain.TaskID, database string) db.ObserveFunc {
	return func(obs db.QueryObservation) {
		if p.outputs == nil || p.journal == nil {
			return
		}
		saved, err := p.outputs.SavePrivate(taskID, obs.Stdout, obs.Stderr)
		outputFile := ""
		if err == nil {
			outputFile = saved.Path
		}
		ev := journal.NewDBQueryEvent(taskID, journal.ActorOps, database, obs.SQL,
			obs.ExitCode, obs.Rows, len(obs.Columns), obs.Truncated, outputFile, string(obs.Stderr))
		_ = p.journal.Append(ev)
	}
}
