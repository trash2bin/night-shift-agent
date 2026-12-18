// backup.go: бэкап оригинала file_write на volume состояния с проверкой чтения и записью в журнал.
package planner

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func (p *Planner) writeBackup(task domain.TaskID, backupPath string, content []byte, sum string) error {
	writeErr := writeBackupFile(backupPath, content)
	if writeErr == nil {
		readBack, err := os.ReadFile(backupPath)
		if err != nil {
			writeErr = err
		} else if !bytes.Equal(readBack, content) || sha256Hex(readBack) != sum {
			writeErr = fmt.Errorf("backup content verification failed")
		}
	}
	exitCode := 0
	if writeErr != nil {
		exitCode = 1
	}
	ev := journal.NewBackupEvent(task, backupPath, int64(len(content)), sum, exitCode)
	if err := p.journal.Append(ev); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		return fmt.Errorf("backup %s: %w", backupPath, writeErr)
	}
	return nil
}

func writeBackupFile(backupPath string, content []byte) error {
	dir := filepath.Dir(backupPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".backup-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, backupPath); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
