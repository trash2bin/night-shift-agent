// db.go: read-only db_query verify-сессии с журналом actor verify и артефактом 0600.
package verify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type DBQueryInput struct {
	SQL      string `json:"sql" jsonschema:"minLength=1"`
	Database string `json:"database,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty" jsonschema:"minimum=0"`
}

type DBQueryOutput struct {
	ExitCode   int        `json:"exit_code"`
	Stdout     string     `json:"stdout"`
	Stderr     string     `json:"stderr"`
	Truncated  bool       `json:"truncated"`
	TimedOut   bool       `json:"timed_out"`
	Columns    []string   `json:"columns"`
	Rows       [][]string `json:"rows"`
	RowCount   int        `json:"row_count"`
	DurationMS int        `json:"duration_ms"`
}

func (t *Toolbox) dbQuery(ctx context.Context, _ string, in DBQueryInput) (DBQueryOutput, error) {
	if _, err := t.requireActive(ctx); err != nil {
		return DBQueryOutput{}, err
	}
	if t.dbReader == nil {
		return DBQueryOutput{}, errors.New("database access is not configured")
	}
	res, err := t.dbReader.Query(ctx, db.QueryRequest{
		Database: in.Database, Host: in.Host, Port: in.Port, SQL: in.SQL,
	})
	if err != nil {
		if guardErr, ok := errors.AsType[*db.GuardError](err); ok {
			return DBQueryOutput{}, fmt.Errorf("sql_refused: %w", guardErr)
		}
		return DBQueryOutput{}, err
	}
	database := in.Database
	if strings.TrimSpace(database) == "" {
		database = t.dbConfig.DefaultDatabase
	}
	query := res.Canonical
	if strings.TrimSpace(query) == "" {
		query = in.SQL
	}
	outputFile := ""
	if t.outputs != nil {
		if saved, saveErr := t.outputs.SavePrivate(t.taskID, []byte(res.Stdout), []byte(res.Stderr)); saveErr == nil {
			outputFile = saved.Path
		}
	}
	ev := journal.NewDBQueryEvent(t.taskID, journal.ActorVerify, database, query,
		res.ExitCode, res.RowCount, len(res.Columns), res.Truncated, outputFile, res.Stderr)
	if appendErr := t.journal.Append(ev); appendErr != nil {
		return DBQueryOutput{}, fmt.Errorf("db_query failed: %w", appendErr)
	}
	cols := res.Columns
	if cols == nil {
		cols = []string{}
	}
	rows := res.Rows
	if rows == nil {
		rows = [][]string{}
	}
	return DBQueryOutput{
		ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr,
		Truncated: res.Truncated, TimedOut: res.TimedOut,
		Columns: cols, Rows: rows, RowCount: res.RowCount, DurationMS: res.DurationMS,
	}, nil
}
