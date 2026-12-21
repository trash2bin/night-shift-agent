// adapter.go: read-only доступ к PostgreSQL через target.Reader и psql --csv.
package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type Reader interface {
	Discover(ctx context.Context, req DiscoverRequest) (DiscoverResult, error)
	Query(ctx context.Context, req QueryRequest) (QueryResult, error)
	Preview(ctx context.Context, req PreviewRequest) (Preview, error)
}

type DiscoverRequest struct {
	Database string
	Host     string
	Port     int
}

type DiscoverResult struct {
	Connected  bool
	Database   string
	Stdout     string
	User       string
	Version    string
	Databases  []string
	Error      string
	ExitCode   int
	Stderr     string
	TimedOut   bool
	DurationMS int
}

type QueryRequest struct {
	Database string
	Host     string
	Port     int
	SQL      string
}

type QueryResult struct {
	ExitCode   int
	Canonical  string
	Stdout     string
	Stderr     string
	Truncated  bool
	TimedOut   bool
	Columns    []string
	Rows       [][]string
	RowCount   int
	DurationMS int
}

type QueryObservation struct {
	SQL        string
	ExitCode   int
	Columns    []string
	Rows       int
	Truncated  bool
	TimedOut   bool
	DurationMS int
	Stdout     []byte
	Stderr     []byte
}

type ObserveFunc func(QueryObservation)

// Full=false проверяет только таблицу, PK и каскады, без чтения строк.
type PreviewRequest struct {
	Database string
	Host     string
	Port     int
	SQL      string
	Full     bool
	Observe  ObserveFunc
}

type TablePreview struct {
	Table        string
	Kind         string
	PrimaryKey   []string
	RowsAffected int64
	PKs          []map[string]any
	Fingerprint  string
	Examples     []map[string]any
	Before       *domain.TableSnapshot
}

type Preview struct {
	Statement    string
	Tables       []TablePreview
	RowsAffected int64
}

type Adapter struct {
	cfg    Config
	reader target.Reader
}

var _ Reader = (*Adapter)(nil)

func NewReader(cfg Config, reader target.Reader) (*Adapter, error) {
	if reader == nil {
		return nil, errors.New("db: target reader is required")
	}
	if cfg.QueryMaxRows <= 0 || cfg.MaxRowsPerAction <= 0 || cfg.PreviewExamplesMax <= 0 || cfg.SnapshotMaxRows <= 0 {
		return nil, errors.New("db: row limits must be positive")
	}
	if cfg.QueryTimeout <= 0 || cfg.StatementTimeout <= 0 || cfg.LockTimeout <= 0 || cfg.IdleInTransactionTimeout <= 0 {
		return nil, errors.New("db: timeouts must be positive")
	}
	if cfg.DefaultDatabase == "" {
		cfg.DefaultDatabase = "postgres"
	}
	if err := ValidateSuperuser(cfg.Superuser); err != nil {
		return nil, err
	}
	return &Adapter{cfg: cfg, reader: reader}, nil
}

func (a *Adapter) Config() Config { return a.cfg }

func (a *Adapter) psqlArgv(ep Endpoint, mode string) []string {
	argv := []string{"sudo", "-n", "-u", a.cfg.Superuser, "psql", "-X", "-q", "-w", "-v", "ON_ERROR_STOP=1"}
	switch mode {
	case "csv":
		argv = append(argv, "--csv")
	case "interactive":
		argv = append(argv, "-A", "-t")
	}
	argv = append(argv, "-d", ep.Database)
	if ep.Host != "" {
		argv = append(argv, "-h", ep.Host)
	}
	if ep.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(ep.Port))
	}
	return argv
}

func (a *Adapter) readScript(sql string) string {
	sql = strings.TrimSuffix(strings.TrimSpace(sql), ";")
	return queryText("read_transaction",
		a.cfg.StatementTimeout.Milliseconds(),
		a.cfg.LockTimeout.Milliseconds(),
		a.cfg.IdleInTransactionTimeout.Milliseconds(),
		sql)
}

type readRaw struct {
	ExitCode   int
	Stdout     []byte
	Stderr     []byte
	Truncated  bool
	TimedOut   bool
	DurationMS int
}

func (a *Adapter) runOneShot(ctx context.Context, ep Endpoint, sql string, timeout time.Duration) readRaw {
	started := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	script := a.readScript(sql)
	res, err := a.reader.Read(runCtx, target.Command{Argv: a.psqlArgv(ep, "csv"), Stdin: []byte(script)})
	out := readRaw{
		ExitCode:   res.ExitCode,
		Stdout:     res.Stdout,
		Stderr:     res.Stderr,
		Truncated:  res.Truncated,
		TimedOut:   res.TimedOut,
		DurationMS: int(res.Duration.Milliseconds()),
	}
	if err != nil {
		out.TimedOut = target.IsTimeoutError(err) || res.TimedOut
		out.Stderr = append(append([]byte(nil), res.Stderr...), []byte("\n"+err.Error())...)
	}
	if err != nil || res.TimedOut {
		out.ExitCode = target.JournalExitCode(res, err)
	}
	if out.DurationMS == 0 {
		out.DurationMS = int(time.Since(started).Milliseconds())
	}
	return out
}

func parseCSVResult(raw readRaw) ([]string, [][]string, bool, error) {
	data := raw.Stdout
	truncated := raw.Truncated
	if truncated {
		if idx := bytes.LastIndexByte(data, '\n'); idx >= 0 {
			data = data[:idx+1]
		} else {
			data = nil
		}
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = false
	header, err := reader.Read()
	if err != nil {
		if len(data) == 0 {
			return []string{}, [][]string{}, truncated, nil
		}
		return nil, nil, truncated, err
	}
	cols := append([]string(nil), header...)
	rows := make([][]string, 0)
	for {
		record, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, nil, truncated, err
		}
		row := append([]string(nil), record...)
		for len(row) < len(cols) {
			row = append(row, "")
		}
		rows = append(rows, row)
	}
	return cols, rows, truncated, nil
}

func shortError(stderr []byte) string {
	text := strings.TrimSpace(string(stderr))
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	if len(text) > 160 {
		text = text[:160]
	}
	if text == "" {
		return "database command failed"
	}
	return text
}

// Проверяет подключение, версию сервера и список баз.
func (a *Adapter) Discover(ctx context.Context, req DiscoverRequest) (DiscoverResult, error) {
	database := req.Database
	if strings.TrimSpace(database) == "" {
		database = a.cfg.DefaultDatabase
	}
	ep, err := a.cfg.ResolveEndpoint(database, req.Host, req.Port)
	if err != nil {
		return DiscoverResult{}, err
	}
	raw := a.runOneShot(ctx, ep, queryText("read_discover"), a.cfg.QueryTimeout)
	result := DiscoverResult{
		Database: ep.Database, Stdout: string(raw.Stdout), ExitCode: raw.ExitCode,
		Stderr: shortError(raw.Stderr), TimedOut: raw.TimedOut, DurationMS: raw.DurationMS,
	}
	if raw.ExitCode != 0 || raw.TimedOut {
		result.Error = result.Stderr
		if raw.TimedOut {
			result.Error = "connection timed out"
		}
		return result, nil
	}
	if raw.Truncated {
		result.Error = "probe output was truncated"
		return result, nil
	}
	cols, rows, _, parseErr := parseCSVResult(raw)
	if parseErr != nil || len(rows) == 0 {
		result.Error = "unexpected probe output"
		return result, nil
	}
	index := columnIndex(cols)
	row := rows[0]
	get := func(name string) string {
		if i, ok := index[name]; ok && i < len(row) {
			return row[i]
		}
		return ""
	}
	versionNum, _ := strconv.Atoi(get("server_version_num"))
	result.User = get("user")
	result.Version = get("version")
	if versionNum != 0 && versionNum < 120000 {
		result.Error = "PostgreSQL 12 or newer is required for psql --csv"
		return result, nil
	}
	result.Connected = true
	if strings.TrimSpace(req.Database) == "" {
		databases := []string{}
		for line := range strings.SplitSeq(get("databases"), "\n") {
			if strings.TrimSpace(line) != "" {
				databases = append(databases, line)
			}
		}
		result.Databases = databases
	}
	return result, nil
}

// Выполняет проверенный SELECT в READ ONLY транзакции и разбирает CSV.
func (a *Adapter) Query(ctx context.Context, req QueryRequest) (QueryResult, error) {
	database := req.Database
	if strings.TrimSpace(database) == "" {
		database = a.cfg.DefaultDatabase
	}
	ep, err := a.cfg.ResolveEndpoint(database, req.Host, req.Port)
	if err != nil {
		return QueryResult{}, err
	}
	checked, err := CheckRead(req.SQL, a.cfg.QueryMaxRows)
	if err != nil {
		return QueryResult{}, err
	}
	raw := a.runOneShot(ctx, ep, checked.SQL, a.cfg.QueryTimeout)
	result := QueryResult{
		ExitCode: raw.ExitCode, Canonical: checked.Canonical, Stdout: string(raw.Stdout), Stderr: string(raw.Stderr),
		Truncated: raw.Truncated, TimedOut: raw.TimedOut, DurationMS: raw.DurationMS,
		Columns: []string{}, Rows: [][]string{},
	}
	if raw.ExitCode != 0 || raw.TimedOut {
		return result, nil
	}
	cols, rows, truncated, parseErr := parseCSVResult(raw)
	if parseErr != nil {
		result.ExitCode = 1
		extra := "invalid csv output: " + parseErr.Error()
		if trimmed := strings.TrimSpace(result.Stderr); trimmed != "" {
			extra = trimmed + "\n" + extra
		}
		result.Stderr = extra
		return result, nil
	}
	if truncated || len(rows) > a.cfg.QueryMaxRows {
		result.Truncated = true
	}
	if len(rows) > a.cfg.QueryMaxRows {
		rows = rows[:a.cfg.QueryMaxRows]
	}
	result.Columns = cols
	result.Rows = rows
	result.RowCount = len(rows)
	return result, nil
}

func columnIndex(cols []string) map[string]int {
	index := make(map[string]int, len(cols))
	for i, col := range cols {
		if _, exists := index[col]; !exists {
			index[col] = i
		}
	}
	return index
}

func (a *Adapter) runInternal(ctx context.Context, ep Endpoint, sql string, observe ObserveFunc) ([]string, [][]string, error) {
	raw := a.runOneShot(ctx, ep, sql, a.cfg.QueryTimeout)
	if observe != nil {
		cols, rows, _, _ := parseCSVResult(raw)
		observe(QueryObservation{
			SQL: sql, ExitCode: raw.ExitCode, Columns: cols, Rows: len(rows),
			Truncated: raw.Truncated, TimedOut: raw.TimedOut, DurationMS: raw.DurationMS,
			Stdout: raw.Stdout, Stderr: raw.Stderr,
		})
	}
	if raw.TimedOut {
		return nil, nil, &PreconditionError{Detail: "database query timed out"}
	}
	if raw.ExitCode != 0 {
		return nil, nil, &PreconditionError{Detail: shortError(raw.Stderr)}
	}
	if raw.Truncated {
		return nil, nil, &PreconditionError{Detail: "database output was truncated"}
	}
	cols, rows, _, err := parseCSVResult(raw)
	if err != nil {
		return nil, nil, &PreconditionError{Detail: "invalid database output: " + err.Error()}
	}
	return cols, rows, nil
}

// Проверяет таблицу, PK, каскады и триггеры; при Full считает строки, примеры и fingerprint.
func (a *Adapter) Preview(ctx context.Context, req PreviewRequest) (Preview, error) {
	ep, err := a.cfg.ResolveStoredEndpoint(req.Database, req.Host, req.Port)
	if err != nil {
		return Preview{}, err
	}
	info, err := CheckWrite(req.SQL)
	if err != nil {
		return Preview{}, err
	}
	target, tables, err := a.prepareTarget(ctx, ep, info, req.Observe)
	if err != nil {
		return Preview{}, err
	}
	result := Preview{Statement: info.Kind}
	if !req.Full {
		for _, table := range tables {
			result.Tables = append(result.Tables, TablePreview{
				Table: table.Schema + "." + table.Name, Kind: table.Kind,
				PrimaryKey: append([]string(nil), table.PK...),
			})
		}
		return result, nil
	}
	if info.Kind == "insert" {
		result := a.previewInsert(target, info)
		snap, err := a.tableSnapshot(ctx, ep, target, req.Observe)
		if err != nil {
			return Preview{}, err
		}
		result.Tables[0].Before = &snap
		return result, nil
	}
	total := int64(0)
	for _, table := range tables {
		condition := tableCondition(table, info)
		query := queryText("read_preview_rows", table.qualified(), condition, a.cfg.MaxRowsPerAction+1)
		cols, rows, err := a.runInternal(ctx, ep, query, nil)
		if err != nil {
			return Preview{}, err
		}
		if len(rows) > a.cfg.MaxRowsPerAction {
			return Preview{}, &GuardError{Kind: "limit", Detail: "rows exceed db_max_rows_per_action"}
		}
		tp, err := tableRowsPreview(table, cols, rows, a.cfg.PreviewExamplesMax)
		if err != nil {
			return Preview{}, err
		}
		snap, err := a.tableSnapshot(ctx, ep, table, req.Observe)
		if err != nil {
			return Preview{}, err
		}
		tp.Before = &snap
		result.Tables = append(result.Tables, tp)
		total += tp.RowsAffected
		if total > int64(a.cfg.MaxRowsPerAction) {
			return Preview{}, &GuardError{Kind: "limit", Detail: "rows exceed db_max_rows_per_action"}
		}
	}
	result.RowsAffected = total
	return result, nil
}

func (a *Adapter) previewInsert(target *catalogTable, info WriteInfo) Preview {
	examples := make([]map[string]any, 0, min(len(info.Values), a.cfg.PreviewExamplesMax))
	for i, row := range info.Values {
		if i >= a.cfg.PreviewExamplesMax {
			break
		}
		example := make(map[string]any, len(row))
		for col, val := range row {
			example[col] = val
		}
		examples = append(examples, example)
	}
	tp := TablePreview{
		Table: target.Schema + "." + target.Name, Kind: "target",
		PrimaryKey:   append([]string(nil), target.PK...),
		RowsAffected: int64(len(info.Values)), Examples: examples,
	}
	return Preview{Statement: info.Kind, Tables: []TablePreview{tp}, RowsAffected: tp.RowsAffected}
}

func tableRowsPreview(table *catalogTable, cols []string, rows [][]string, examplesMax int) (TablePreview, error) {
	index := columnIndex(cols)
	pks := make([]map[string]any, 0, len(rows))
	examples := make([]map[string]any, 0, min(len(rows), examplesMax))
	for i, row := range rows {
		pk := make(map[string]any, len(table.PK))
		for _, col := range table.PK {
			pos, ok := index[col]
			if !ok || pos >= len(row) {
				return TablePreview{}, &GuardError{Kind: "table", Detail: "primary key column is missing"}
			}
			pk[col] = row[pos]
		}
		pks = append(pks, pk)
		if i < examplesMax {
			examples = append(examples, rowValues(cols, row))
		}
	}
	return TablePreview{
		Table: table.Schema + "." + table.Name, Kind: table.Kind,
		PrimaryKey:   append([]string(nil), table.PK...),
		RowsAffected: int64(len(rows)), PKs: pks, Fingerprint: FingerprintPKs(pks),
		Examples: examples,
	}, nil
}

func rowValues(cols, row []string) map[string]any {
	values := make(map[string]any, len(cols))
	for i, col := range cols {
		if i < len(row) {
			values[col] = row[i]
		}
	}
	return values
}

// Считает sha256 по отсортированному JSON-представлению PK.
func FingerprintPKs(pks []map[string]any) string {
	if len(pks) == 0 {
		return ""
	}
	lines := make([]string, 0, len(pks))
	for _, pk := range pks {
		normalized := make(map[string]string, len(pk))
		for key, value := range pk {
			normalized[key] = NormalizeValue(value)
		}
		data, err := json.Marshal(normalized)
		if err != nil {
			continue
		}
		lines = append(lines, string(data))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte("[" + strings.Join(lines, ",") + "]"))
	return hex.EncodeToString(sum[:])
}

// Приводит значение из CSV/JSON к строке для fingerprint/undo.
func NormalizeValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	case json.Number:
		return v.String()
	case bool:
		// psql --csv печатает boolean как t/f; JSON before-image — true/false.
		if v {
			return "t"
		}
		return "f"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return strings.Trim(string(data), `"`)
	}
}
