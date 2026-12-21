// db.go: read-only тулы db_connect и db_query с журналом command, артефактом 0600 и сводкой.
package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

type DBConnectInput struct {
	Database string `json:"database,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty" jsonschema:"minimum=0"`
}

type DBConnectOutput struct {
	Connected bool     `json:"connected"`
	Database  string   `json:"database"`
	User      string   `json:"user,omitempty"`
	Version   string   `json:"version,omitempty"`
	Databases []string `json:"databases,omitempty"`
	Error     string   `json:"error,omitempty"`
}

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

func (t *Toolbox) dbConnect(ctx context.Context, _ string, in DBConnectInput) (out DBConnectOutput, err error) {
	summary := "database=" + in.Database
	finish := t.startTool("db_connect", shared.TruncateRunes(summary, shared.ArgsSummaryMaxRunes))
	defer func() { finish(err) }()
	if _, err := t.requireActive(ctx); err != nil {
		return DBConnectOutput{}, err
	}
	if t.dbReader == nil {
		return DBConnectOutput{}, errors.New("database access is not configured")
	}
	res, callErr := t.dbReader.Discover(ctx, db.DiscoverRequest{
		Database: in.Database, Host: in.Host, Port: in.Port,
	})
	if callErr != nil {
		return DBConnectOutput{}, callErr
	}
	database := res.Database
	if database == "" {
		database = in.Database
		if database == "" {
			database = t.dbConfig.DefaultDatabase
		}
	}
	output := ""
	if res.Connected {
		output = "connected=true database=" + res.Database + " user=" + res.User + " version=" + res.Version
		if res.ExitCode != 0 {
			output += " error=" + journal.ShortError(res.Error)
		}
	} else {
		output = "connected=false error=" + shortDBError(res.Error)
	}
	outputFile := ""
	if saved, saveErr := t.outputsSavePrivate([]byte(res.Stdout), []byte(res.Stderr)); saveErr == nil {
		outputFile = saved
	}
	ev := journal.NewCommandEvent(t.taskID, journal.ActorOps, "db_connect "+database, res.ExitCode, output, outputFile)
	if appendErr := t.journal.Append(ev); appendErr != nil {
		return DBConnectOutput{}, fmt.Errorf("db_connect failed: %w", appendErr)
	}
	out = DBConnectOutput{
		Connected: res.Connected, Database: res.Database, User: res.User,
		Version: res.Version, Databases: res.Databases, Error: res.Error,
	}
	return out, nil
}

func (t *Toolbox) dbQuery(ctx context.Context, _ string, in DBQueryInput) (out DBQueryOutput, err error) {
	finish := t.startTool("db_query", "database="+in.Database)
	defer func() { finish(err) }()
	if _, err := t.requireActive(ctx); err != nil {
		return DBQueryOutput{}, err
	}
	if t.dbReader == nil {
		return DBQueryOutput{}, errors.New("database access is not configured")
	}
	res, callErr := t.dbReader.Query(ctx, db.QueryRequest{
		Database: in.Database, Host: in.Host, Port: in.Port, SQL: in.SQL,
	})
	if callErr != nil {
		return DBQueryOutput{}, mapDBToolError(callErr)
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
	if saved, saveErr := t.outputsSavePrivate([]byte(res.Stdout), []byte(res.Stderr)); saveErr == nil {
		outputFile = saved
	}
	ev := journal.NewDBQueryEvent(t.taskID, journal.ActorOps, database, query,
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
	out = DBQueryOutput{
		ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr,
		Truncated: res.Truncated, TimedOut: res.TimedOut,
		Columns: cols, Rows: rows, RowCount: res.RowCount, DurationMS: res.DurationMS,
	}
	code := out.ExitCode
	t.observe(Event{
		Kind: "command", Tool: "db_query", Command: "db_query " + database, ExitCode: &code, Status: "ok",
		Stdout:    shared.TruncateRunes(out.Stdout, observeOutputMaxRunes),
		Stderr:    shared.TruncateRunes(out.Stderr, observeOutputMaxRunes),
		Truncated: out.Truncated, TimedOut: out.TimedOut,
	})
	return out, nil
}

func mapDBToolError(err error) error {
	if guardErr, ok := errors.AsType[*db.GuardError](err); ok {
		return fmt.Errorf("sql_refused: %w", guardErr)
	}
	return err
}

func shortDBError(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if len([]rune(text)) > 120 {
		runes := []rune(text)
		text = string(runes[:120])
	}
	if text == "" {
		return "connection failed"
	}
	return text
}

func (t *Toolbox) outputsSavePrivate(stdout, stderr []byte) (string, error) {
	if t.outputs == nil {
		return "", errors.New("outputs store is not configured")
	}
	saved, err := t.outputs.SavePrivate(t.taskID, stdout, stderr)
	if err != nil {
		return "", err
	}
	return saved.Path, nil
}
