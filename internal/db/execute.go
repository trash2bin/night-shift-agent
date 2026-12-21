// execute.go: интерактивная транзакция sql_exec через psql-протокол с маркерами и undo.
package db

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// ExpectedTable — состав строк из preview для сверки перед DML.
type ExpectedTable struct {
	Table        string
	Kind         string
	PrimaryKey   []string
	RowsAffected int64
	Fingerprint  string
}

// ExecuteRequest хранит замороженные параметры исполнения sql_exec.
type ExecuteRequest struct {
	Database    string
	Host        string
	Port        int
	SQL         string
	Expected    []ExpectedTable
	UndoPath    string
	UndoPending string
	Observe     ObserveFunc
}

// ExecutedTable хранит факт исполнения по таблице.
type ExecutedTable struct {
	Table        string
	Kind         string
	RowsAffected int64
	PKs          []map[string]any
	Fingerprint  string
	UndoLog      string
	Before       *domain.TableSnapshot
	After        *domain.TableSnapshot
}

// ExecuteResult хранит итог интерактивного исполнения sql_exec.
type ExecuteResult struct {
	ExitCode      int
	RowsAffected  int64
	Tables        []ExecutedTable
	StdoutSummary string
	Stderr        string
	TimedOut      bool
	DurationMS    int
	UndoLog       string
	PendingUndo   string
	Started       bool
}

type execReader struct{ exec target.Executor }

func (r execReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	return r.exec.Exec(ctx, cmd)
}

type undoRecord struct {
	Action   string         `json:"action"`
	Kind     string         `json:"kind"`
	Table    string         `json:"table"`
	PK       map[string]any `json:"pk"`
	Before   map[string]any `json:"before,omitempty"`
	Inserted map[string]any `json:"inserted,omitempty"`
	Database string         `json:"database"`
}

// Запускает psql-сессию, блокирует before-image, сверяет fingerprint, пишет undo и коммитит.
func (w *PostgresWriter) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	ep, err := w.cfg.ResolveStoredEndpoint(req.Database, req.Host, req.Port)
	if err != nil {
		return ExecuteResult{}, err
	}
	if strings.TrimSpace(req.UndoPath) == "" {
		return ExecuteResult{}, errors.New("db: undo path is required")
	}
	info, err := CheckWrite(req.SQL)
	if err != nil {
		return ExecuteResult{}, err
	}
	pending := req.UndoPending
	if pending == "" {
		pending = req.UndoPath + ".pending"
	}
	expectedByTable := make(map[string]ExpectedTable, len(req.Expected))
	for _, exp := range req.Expected {
		expectedByTable[exp.Table] = exp
	}
	adapter := &Adapter{cfg: w.cfg, reader: execReader{exec: w.executor}}
	_, tables, err := adapter.prepareTarget(ctx, ep, info, req.Observe)
	if err != nil {
		return ExecuteResult{}, err
	}
	expectedFor := make([]ExpectedTable, len(tables))
	for i, table := range tables {
		name := table.Schema + "." + table.Name
		exp, ok := expectedByTable[name]
		if !ok {
			return ExecuteResult{}, &StaleError{Detail: "preview table " + name + " is missing"}
		}
		if len(exp.PrimaryKey) > 0 && !slices.Equal(exp.PrimaryKey, table.PK) {
			return ExecuteResult{}, &StaleError{Detail: "primary key changed for " + name}
		}
		expectedFor[i] = exp
	}
	if len(expectedByTable) != len(tables) {
		return ExecuteResult{}, &StaleError{Detail: "preview tables do not match target"}
	}
	conditions := make([]string, len(tables))
	if info.Kind != "insert" {
		for i, table := range tables {
			conditions[i] = tableCondition(table, info)
		}
	}
	nonce, err := protocolNonce()
	if err != nil {
		return ExecuteResult{}, err
	}
	started := time.Now()
	pump := newProtocolPump(nonce)
	session := &executeSession{
		w: w, ep: ep, info: info, tables: tables, expected: expectedFor,
		conditions: conditions, pending: pending, database: ep.Database, pump: pump,
		stepKind: map[int]string{},
	}
	pump.handler = session.handleStep
	var stderr cappedWriter
	stderr.limit = 64 * 1024
	execCtx, cancel := context.WithTimeout(ctx, w.cfg.ExecTimeout)
	defer cancel()
	initChunk := queryText("exec_init",
		w.cfg.StatementTimeout.Milliseconds(),
		w.cfg.LockTimeout.Milliseconds(),
		w.cfg.IdleInTransactionTimeout.Milliseconds())
	session.start(initChunk)
	res, streamErr := w.streamer.Stream(execCtx, target.Command{Argv: w.interactiveArgv(ep)}, pump, pump, &stderr)
	pump.abort()
	exitCode := target.JournalExitCode(res, streamErr)
	timedOut := res.TimedOut || target.IsTimeoutError(streamErr)
	result := ExecuteResult{
		ExitCode: exitCode, Stderr: stderr.String(), TimedOut: timedOut,
		DurationMS: int(time.Since(started).Milliseconds()),
		Started:    true,
	}
	if streamErr != nil && result.Stderr == "" {
		result.Stderr = streamErr.Error()
	}
	if session.stale != "" {
		removePending(pending)
		result.ExitCode = 0
		return result, &StaleError{Detail: session.stale}
	}
	unconfirmedCommit := session.commitSent && !session.rolledBack && exitCode == 0 && streamErr == nil && !timedOut
	if session.err != nil {
		if unconfirmedCommit && !session.committed {
			result.PendingUndo = pending
			return result, fmt.Errorf("db: commit was not confirmed; pending undo kept at %s", pending)
		}
		removePending(pending)
		if exitCode == 0 {
			result.ExitCode = 1
		}
		return result, session.err
	}
	if streamErr != nil || timedOut || exitCode != 0 || !session.committed {
		if unconfirmedCommit && !session.committed {
			result.PendingUndo = pending
			return result, fmt.Errorf("db: commit was not confirmed; pending undo kept at %s", pending)
		}
		removePending(pending)
		if exitCode == 0 {
			result.ExitCode = 1
		}
		if result.Stderr == "" {
			result.Stderr = "postgres session failed"
		}
		return result, fmt.Errorf("db: sql_exec failed (exit %d)", result.ExitCode)
	}
	if err := finalizeUndo(pending, req.UndoPath); err != nil {
		result.PendingUndo = pending
		return result, fmt.Errorf("db: finalize undo: %w", err)
	}
	result.UndoLog = req.UndoPath
	result.PendingUndo = ""
	result.Tables = session.executedTables(req.UndoPath)
	for _, table := range result.Tables {
		result.RowsAffected += table.RowsAffected
	}
	result.StdoutSummary = fmt.Sprintf("rows=%d", result.RowsAffected)
	return result, nil
}

func (w *PostgresWriter) interactiveArgv(ep Endpoint) []string {
	argv := []string{
		"sudo", "-n", "-u", w.cfg.Superuser,
		"psql", "-X", "-q", "-w", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-d", ep.Database,
	}
	return append(argv, endpointArgs(ep.Host, ep.Port)...)
}

func protocolNonce() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("db: protocol nonce: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func removePending(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

func finalizeUndo(pending, final string) error {
	if pending == final {
		return nil
	}
	return os.Rename(pending, final)
}

type beforeImage struct {
	table *catalogTable
	rows  []map[string]any
	pks   []map[string]any
}

type executeSession struct {
	w          *PostgresWriter
	ep         Endpoint
	info       WriteInfo
	tables     []*catalogTable
	expected   []ExpectedTable
	conditions []string
	pending    string
	database   string
	pump       *protocolPump
	stepKind   map[int]string

	before          []beforeImage
	beforeIndex     int
	snapBefore      []domain.TableSnapshot
	snapAfter       []domain.TableSnapshot
	snapBeforeIndex int
	snapAfterIndex  int
	dmlRows         []map[string]any
	stale           string
	rolledBack      bool
	commitSent      bool
	committed       bool
	err             error
	insertedRows    []map[string]any
}

func (s *executeSession) send(kind, chunk string) {
	step := s.pump.send(chunk)
	s.stepKind[step] = kind
}

func (s *executeSession) start(initChunk string) {
	if s.info.Kind != "insert" {
		s.before = make([]beforeImage, len(s.tables))
	}
	s.snapBefore = make([]domain.TableSnapshot, len(s.tables))
	s.snapAfter = make([]domain.TableSnapshot, len(s.tables))
	s.send("init", initChunk)
}

func (s *executeSession) handleStep(step int, lines []string) {
	kind := s.stepKind[step]
	if s.err != nil {
		return
	}
	switch kind {
	case "init":
		s.handleInit()
	case "snapshot_before":
		s.handleSnapshotBefore(lines)
	case "snapshot_after":
		s.handleSnapshotAfter(lines)
	case "before":
		s.handleBefore(lines)
	case "dml":
		s.handleDML(lines)
	case "commit":
		s.committed = true
		s.pump.closeInput()
	case "rollback":
		s.rolledBack = true
		s.pump.closeInput()
	}
}

func (s *executeSession) sendRollback() {
	s.send("rollback", "ROLLBACK;\n")
}

func (s *executeSession) handleInit() {
	s.sendNextSnapshotBefore()
}

func (s *executeSession) sendNextSnapshotBefore() {
	if s.snapBeforeIndex >= len(s.tables) {
		if s.info.Kind == "insert" {
			s.sendDML()
			return
		}
		s.beforeIndex = 0
		s.sendNextBefore()
		return
	}
	table := s.tables[s.snapBeforeIndex]
	s.send("snapshot_before", snapshotQuery(table, s.w.cfg.SnapshotMaxRows))
}

func (s *executeSession) handleSnapshotBefore(lines []string) {
	payload, err := parseSnapshotLines(lines)
	if err != nil {
		s.err = fmt.Errorf("db: invalid before snapshot: %w", err)
		s.sendRollback()
		return
	}
	table := s.tables[s.snapBeforeIndex]
	snap, err := snapshotResult(table, payload, s.w.cfg.SnapshotMaxRows)
	if err != nil {
		s.err = fmt.Errorf("db: invalid before snapshot: %w", err)
		s.sendRollback()
		return
	}
	s.snapBefore[s.snapBeforeIndex] = snap
	s.snapBeforeIndex++
	s.sendNextSnapshotBefore()
}

func (s *executeSession) sendNextSnapshotAfter() {
	if s.snapAfterIndex >= len(s.tables) {
		s.finishDML()
		return
	}
	table := s.tables[s.snapAfterIndex]
	s.send("snapshot_after", snapshotQuery(table, s.w.cfg.SnapshotMaxRows))
}

func (s *executeSession) handleSnapshotAfter(lines []string) {
	payload, err := parseSnapshotLines(lines)
	if err != nil {
		s.err = fmt.Errorf("db: invalid after snapshot: %w", err)
		s.sendRollback()
		return
	}
	table := s.tables[s.snapAfterIndex]
	snap, err := snapshotResult(table, payload, s.w.cfg.SnapshotMaxRows)
	if err != nil {
		s.err = fmt.Errorf("db: invalid after snapshot: %w", err)
		s.sendRollback()
		return
	}
	s.snapAfter[s.snapAfterIndex] = snap
	s.snapAfterIndex++
	s.sendNextSnapshotAfter()
}

func (s *executeSession) sendNextBefore() {
	if s.beforeIndex >= len(s.tables) {
		s.sendDML()
		return
	}
	table := s.tables[s.beforeIndex]
	query := queryText("exec_before_image", table.qualified(), s.conditions[s.beforeIndex])
	s.send("before", query)
}

func (s *executeSession) handleBefore(lines []string) {
	rows, err := parseJSONLines(lines)
	if err != nil {
		s.err = fmt.Errorf("db: invalid before-image output: %w", err)
		s.sendRollback()
		return
	}
	table := s.tables[s.beforeIndex]
	exp := s.expected[s.beforeIndex]
	pks := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		pk := make(map[string]any, len(table.PK))
		for _, col := range table.PK {
			value, ok := row[col]
			if !ok {
				s.stale = "primary key column is missing in before-image"
				s.sendRollback()
				return
			}
			pk[col] = value
		}
		pks = append(pks, pk)
	}
	fingerprint := FingerprintPKs(pks)
	if int64(len(rows)) != exp.RowsAffected || fingerprint != exp.Fingerprint {
		s.stale = "row set changed since approval"
		s.sendRollback()
		return
	}
	s.before[s.beforeIndex] = beforeImage{table: table, rows: rows, pks: pks}
	s.beforeIndex++
	if s.beforeIndex < len(s.tables) {
		s.sendNextBefore()
		return
	}
	s.sendDML()
}

func (s *executeSession) sendDML() {
	canonical := trimStatement(s.info.Canonical)
	var wrapper string
	if s.info.Kind == "insert" {
		wrapper = queryText("exec_dml_insert", canonical)
	} else {
		cols := quoteIdents(s.tables[0].PK)
		wrapper = queryText("exec_dml_rows", canonical, strings.Join(cols, ", "))
	}
	s.send("dml", wrapper)
}

func (s *executeSession) handleDML(lines []string) {
	rows, err := parseJSONLines(lines)
	if err != nil {
		s.err = fmt.Errorf("db: invalid DML output: %w", err)
		s.sendRollback()
		return
	}
	targetExp := s.expected[0]
	if int64(len(rows)) != targetExp.RowsAffected {
		s.stale = "affected row count changed since approval"
		s.sendRollback()
		return
	}
	if s.info.Kind == "insert" {
		s.insertedRows = rows
	} else {
		pks := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			pk := make(map[string]any, len(s.tables[0].PK))
			for _, col := range s.tables[0].PK {
				pk[col] = row[col]
			}
			pks = append(pks, pk)
		}
		if targetExp.Fingerprint != "" && FingerprintPKs(pks) != targetExp.Fingerprint {
			s.stale = "affected primary keys changed since approval"
			s.sendRollback()
			return
		}
		s.dmlRows = rows
	}
	s.snapAfterIndex = 0
	s.sendNextSnapshotAfter()
}

func (s *executeSession) finishDML() {
	records := s.undoRecords()
	if err := writeUndoPending(s.pending, records); err != nil {
		s.err = fmt.Errorf("db: write undo: %w", err)
		s.sendRollback()
		return
	}
	s.commitSent = true
	s.send("commit", "COMMIT;\n")
}

func (s *executeSession) undoRecords() []undoRecord {
	records := make([]undoRecord, 0)
	if s.info.Kind == "insert" {
		table := s.tables[0]
		for _, row := range s.insertedRows {
			records = append(records, undoRecord{
				Action: "insert", Kind: "target", Table: table.Schema + "." + table.Name,
				PK: pkFromRow(table.PK, row), Inserted: row, Database: s.database,
			})
		}
		return records
	}
	for _, before := range s.before {
		table := before.table
		for i, row := range before.rows {
			records = append(records, undoRecord{
				Action: s.info.Kind, Kind: table.Kind, Table: table.Schema + "." + table.Name,
				PK: before.pks[i], Before: row, Database: s.database,
			})
		}
	}
	return records
}

func pkFromRow(pkCols []string, row map[string]any) map[string]any {
	pk := make(map[string]any, len(pkCols))
	for _, col := range pkCols {
		pk[col] = row[col]
	}
	return pk
}

func (s *executeSession) executedTables(undoPath string) []ExecutedTable {
	out := make([]ExecutedTable, 0, len(s.tables))
	if s.info.Kind == "insert" {
		table := s.tables[0]
		pks := make([]map[string]any, 0, len(s.insertedRows))
		for _, row := range s.insertedRows {
			pks = append(pks, pkFromRow(table.PK, row))
		}
		out = append(out, ExecutedTable{
			Table: table.Schema + "." + table.Name, Kind: "target",
			RowsAffected: int64(len(s.insertedRows)), PKs: pks, Fingerprint: "", UndoLog: undoPath,
			Before: snapshotAt(s.snapBefore, 0), After: snapshotAt(s.snapAfter, 0),
		})
		return out
	}
	for i, before := range s.before {
		table := before.table
		out = append(out, ExecutedTable{
			Table: table.Schema + "." + table.Name, Kind: table.Kind,
			RowsAffected: int64(len(before.rows)), PKs: before.pks,
			Fingerprint: FingerprintPKs(before.pks), UndoLog: undoPath,
			Before: snapshotAt(s.snapBefore, i), After: snapshotAt(s.snapAfter, i),
		})
	}
	return out
}

func snapshotAt(snapshots []domain.TableSnapshot, index int) *domain.TableSnapshot {
	if index < 0 || index >= len(snapshots) {
		return nil
	}
	copy := snapshots[index]
	return &copy
}

func parseJSONLines(lines []string) ([]map[string]any, error) {
	rows := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		if row == nil {
			return nil, errors.New("row is null")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func writeUndoPending(path string, records []undoRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(dir, ".undo-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
