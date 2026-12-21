// writer.go: db.Writer поверх target.Executor и target.Streamer: Dump и Restore с проверкой.
package db

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Writer даёт мутирующий доступ к PostgreSQL.
type Writer interface {
	Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error)
	Dump(ctx context.Context, req DumpRequest) (DumpResult, error)
	Restore(ctx context.Context, req RestoreRequest) (RestoreResult, error)
}

// DumpRequest описывает создание дампа в state volume.
type DumpRequest struct {
	Database string
	Host     string
	Port     int
	Path     string
}

// DumpResult хранит итог pg_dump; OK=false при ошибке psql или транспорта.
type DumpResult struct {
	OK         bool
	Path       string
	Database   string
	Size       int64
	SHA256     string
	ExitCode   int
	Stderr     string
	TimedOut   bool
	DurationMS int
}

// RestoreRequest описывает проверку восстановления во временную базу.
type RestoreRequest struct {
	Database string
	Host     string
	Port     int
	Path     string
}

// RestoreResult хранит итог проверки восстановления.
type RestoreResult struct {
	Verified   bool
	ExitCode   int
	Stderr     string
	TimedOut   bool
	DurationMS int
}

// PostgresWriter реализует Writer через SSH target.Executor и target.Streamer.
type PostgresWriter struct {
	cfg      Config
	executor target.Executor
	streamer target.Streamer
}

var _ Writer = (*PostgresWriter)(nil)

// Создаёт writer и проверяет зависимости и таймауты.
func NewWriter(cfg Config, executor target.Executor, streamer target.Streamer) (*PostgresWriter, error) {
	if executor == nil || streamer == nil {
		return nil, errors.New("db: target executor and streamer are required")
	}
	if cfg.ExecTimeout <= 0 || cfg.DumpTimeout <= 0 || cfg.RestoreTimeout <= 0 || cfg.DumpLockTimeout <= 0 {
		return nil, errors.New("db: exec/dump/restore timeouts must be positive")
	}
	if cfg.SnapshotMaxRows <= 0 {
		return nil, errors.New("db: snapshot max rows must be positive")
	}
	if cfg.DefaultDatabase == "" {
		cfg.DefaultDatabase = "postgres"
	}
	if err := ValidateSuperuser(cfg.Superuser); err != nil {
		return nil, err
	}
	return &PostgresWriter{cfg: cfg, executor: executor, streamer: streamer}, nil
}

func (w *PostgresWriter) Config() Config { return w.cfg }

func (w *PostgresWriter) sudoArgv(argv ...string) []string {
	return append([]string{"sudo", "-n", "-u", w.cfg.Superuser}, argv...)
}

func endpointArgs(host string, port int) []string {
	var out []string
	if host != "" {
		out = append(out, "-h", host)
	}
	if port != 0 {
		out = append(out, "-p", strconv.Itoa(port))
	}
	return out
}

func (w *PostgresWriter) dumpArgv(ep Endpoint) []string {
	argv := []string{
		"pg_dump", "-Fc", "-Z1", "--no-owner", "--no-privileges",
		"--lock-wait-timeout=" + strconv.FormatInt(w.cfg.DumpLockTimeout.Milliseconds(), 10),
		"-d", ep.Database,
	}
	return w.sudoArgv(append(argv, endpointArgs(ep.Host, ep.Port)...)...)
}

func (w *PostgresWriter) createdbArgv(tempdb string, ep Endpoint) []string {
	argv := []string{"createdb", "--template=template0"}
	argv = append(argv, endpointArgs(ep.Host, ep.Port)...)
	argv = append(argv, tempdb)
	return w.sudoArgv(argv...)
}

func (w *PostgresWriter) restoreArgv(tempdb string, ep Endpoint) []string {
	argv := []string{"pg_restore", "--no-owner", "--no-privileges", "--exit-on-error", "--dbname", tempdb}
	argv = append(argv, endpointArgs(ep.Host, ep.Port)...)
	return w.sudoArgv(argv...)
}

func (w *PostgresWriter) dropdbArgv(tempdb string, ep Endpoint) []string {
	argv := []string{"dropdb", "--if-exists"}
	argv = append(argv, endpointArgs(ep.Host, ep.Port)...)
	argv = append(argv, tempdb)
	return w.sudoArgv(argv...)
}

type hashWriter struct {
	w io.Writer
	h io.Writer
	n int64
}

func (hw *hashWriter) Write(p []byte) (int, error) {
	n, err := hw.w.Write(p)
	if n > 0 && hw.h != nil {
		_, _ = hw.h.Write(p[:n])
	}
	hw.n += int64(n)
	return n, err
}

// Создаёт сжатый дамп во временный файл, считает sha256 и пишет meta.
func (w *PostgresWriter) Dump(ctx context.Context, req DumpRequest) (DumpResult, error) {
	ep, err := w.cfg.ResolveStoredEndpoint(req.Database, req.Host, req.Port)
	if err != nil {
		return DumpResult{}, err
	}
	if req.Path == "" {
		return DumpResult{}, errors.New("db: dump path is required")
	}
	dir := filepath.Dir(req.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return DumpResult{Database: ep.Database}, fmt.Errorf("db: dump dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return DumpResult{Database: ep.Database}, fmt.Errorf("db: dump dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".dump-*")
	if err != nil {
		return DumpResult{Database: ep.Database}, fmt.Errorf("db: dump temp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return DumpResult{Database: ep.Database}, fmt.Errorf("db: dump temp: %w", err)
	}
	started := time.Now()
	hasher := sha256.New()
	hw := &hashWriter{w: tmp, h: hasher}
	stderr := &cappedWriter{limit: 64 * 1024}
	dumpCtx, cancel := context.WithTimeout(ctx, w.cfg.DumpTimeout)
	defer cancel()
	res, streamErr := w.streamer.Stream(dumpCtx, target.Command{Argv: w.dumpArgv(ep)}, nil, hw, stderr)
	exitCode := target.JournalExitCode(res, streamErr)
	timedOut := res.TimedOut || target.IsTimeoutError(streamErr)
	result := DumpResult{
		Path: req.Path, Database: ep.Database, ExitCode: exitCode,
		Stderr: stderr.String(), TimedOut: timedOut, DurationMS: int(time.Since(started).Milliseconds()),
	}
	if streamErr != nil && result.Stderr == "" {
		result.Stderr = streamErr.Error()
	}
	if streamErr != nil || res.ExitCode != 0 || res.TimedOut {
		cleanup()
		return result, nil
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return result, fmt.Errorf("db: dump fsync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return result, fmt.Errorf("db: dump close: %w", err)
	}
	if err := os.Rename(tmpName, req.Path); err != nil {
		_ = os.Remove(tmpName)
		return result, fmt.Errorf("db: dump rename: %w", err)
	}
	result.OK = true
	result.ExitCode = 0
	result.Size = hw.n
	result.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	meta := BackupMeta{
		SHA256: result.SHA256, Size: result.Size, Database: ep.Database,
		Host: ep.Host, Port: ep.Port, Verified: false,
	}
	if err := WriteBackupMeta(req.Path, meta); err != nil {
		return result, fmt.Errorf("db: dump meta: %w", err)
	}
	return result, nil
}

// Проверяет дамп восстановлением во временную БД и удаляет её.
func (w *PostgresWriter) Restore(ctx context.Context, req RestoreRequest) (RestoreResult, error) {
	ep, err := w.cfg.ResolveStoredEndpoint(req.Database, req.Host, req.Port)
	if err != nil {
		return RestoreResult{}, err
	}
	if req.Path == "" {
		return RestoreResult{}, errors.New("db: restore dump path is required")
	}
	if meta, metaErr := ReadBackupMeta(req.Path); metaErr == nil {
		if err := VerifyBackupFile(req.Path, meta); err != nil {
			return RestoreResult{ExitCode: 1, Stderr: err.Error()}, nil
		}
	}
	started := time.Now()
	result := RestoreResult{}
	tempdb, err := tempDatabaseName()
	if err != nil {
		return RestoreResult{}, err
	}
	createCtx, createCancel := context.WithTimeout(ctx, w.cfg.RestoreTimeout)
	createRes, createErr := w.executor.Exec(createCtx, target.Command{Argv: w.createdbArgv(tempdb, ep)})
	createCancel()
	if createErr != nil || createRes.ExitCode != 0 || createRes.TimedOut {
		result.ExitCode = target.JournalExitCode(createRes, createErr)
		result.TimedOut = createRes.TimedOut || target.IsTimeoutError(createErr)
		result.Stderr = strings.TrimSpace(string(createRes.Stderr))
		if createErr != nil {
			if result.Stderr != "" {
				result.Stderr += "\n"
			}
			result.Stderr += createErr.Error()
		}
		result.DurationMS = int(time.Since(started).Milliseconds())
		if result.Stderr == "" {
			result.Stderr = "createdb failed"
		}
		return result, nil
	}
	defer w.dropTempDatabase(ctx, tempdb, ep)
	dumpFile, err := os.Open(req.Path)
	if err != nil {
		return result, fmt.Errorf("db: open dump: %w", err)
	}
	defer dumpFile.Close()
	stderr := &cappedWriter{limit: 64 * 1024}
	restoreCtx, restoreCancel := context.WithTimeout(ctx, w.cfg.RestoreTimeout)
	defer restoreCancel()
	cmd := target.Command{Argv: w.restoreArgv(tempdb, ep)}
	res, streamErr := w.streamer.Stream(restoreCtx, cmd, dumpFile, io.Discard, stderr)
	result.ExitCode = target.JournalExitCode(res, streamErr)
	result.TimedOut = res.TimedOut || target.IsTimeoutError(streamErr)
	result.Stderr = stderr.String()
	if streamErr != nil && result.Stderr == "" {
		result.Stderr = streamErr.Error()
	}
	result.DurationMS = int(time.Since(started).Milliseconds())
	if streamErr != nil || res.ExitCode != 0 || res.TimedOut {
		return result, nil
	}
	result.Verified = true
	result.ExitCode = 0
	meta, metaErr := ReadBackupMeta(req.Path)
	if metaErr != nil {
		sum, size, err := FileSHA256(req.Path)
		if err != nil {
			return result, fmt.Errorf("db: backup meta: %w", err)
		}
		meta = BackupMeta{SHA256: sum, Size: size, Database: ep.Database, Host: ep.Host, Port: ep.Port}
	}
	meta.Verified = true
	if err := WriteBackupMeta(req.Path, meta); err != nil {
		return result, fmt.Errorf("db: write backup meta: %w", err)
	}
	return result, nil
}

func (w *PostgresWriter) dropTempDatabase(ctx context.Context, tempdb string, ep Endpoint) {
	dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.cfg.RestoreTimeout)
	defer cancel()
	_, _ = w.executor.Exec(dropCtx, target.Command{Argv: w.dropdbArgv(tempdb, ep)})
}

func tempDatabaseName() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("db: temp database name: %w", err)
	}
	return "agent_verify_" + hex.EncodeToString(buf[:]), nil
}

type cappedWriter struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	remaining := c.limit - c.buf.Len()
	if remaining > 0 {
		if len(p) < remaining {
			remaining = len(p)
		}
		_, _ = c.buf.Write(p[:remaining])
	}
	return len(p), nil
}

func (c *cappedWriter) String() string { return c.buf.String() }
