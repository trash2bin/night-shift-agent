// trigger_test.go: проверяет на живом target S12, что guard/планировщик отклоняет таблицу с пользовательским триггером.
package s12stand_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestS12TriggerRejectedByPlannerGuard(t *testing.T) {
	addr := os.Getenv("S12_SSH_ADDR")
	key := os.Getenv("S12_SSH_KEY")
	if addr == "" || key == "" {
		t.Skip("S12_SSH_ADDR/S12_SSH_KEY are not set; use run.sh")
	}
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pinner, err := memory.NewStore(dir, 4096, logger)
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := target.NewSSH(target.SSHOptions{
		Host: "s12-target", Addr: addr, User: "ops", KeyPath: key,
		OutputCap: 262144, Pinner: pinner, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := db.Config{
		DefaultDatabase: "storeapp", Superuser: "postgres",
		AllowedHosts: []string{"localhost", "127.0.0.1", "::1"},
		QueryMaxRows: 10, PreviewExamplesMax: 2, MaxRowsPerAction: 10, SnapshotMaxRows: 10,
		StatementTimeout: 10 * time.Second, LockTimeout: 2 * time.Second,
		IdleInTransactionTimeout: 15 * time.Second, QueryTimeout: 15 * time.Second,
		ExecTimeout: 60 * time.Second, DumpTimeout: 600 * time.Second,
		RestoreTimeout: 600 * time.Second, DumpLockTimeout: 30 * time.Second,
		ReadOutputCap: 4096, BackupsRoot: dir,
	}
	reader, err := db.NewReader(cfg, ssh)
	if err != nil {
		t.Fatal(err)
	}
	_, err = reader.Preview(context.Background(), db.PreviewRequest{
		Database: "storeapp", SQL: "UPDATE bonus_ledger SET amount = amount + 1 WHERE id = 1", Full: false,
	})
	var guardErr *db.GuardError
	if !errors.As(err, &guardErr) || guardErr.Kind != "trigger" {
		t.Fatalf("trigger table preview error = %v, want GuardError trigger", err)
	}
}
