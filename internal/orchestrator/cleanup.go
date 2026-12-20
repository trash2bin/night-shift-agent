// cleanup.go: удаление дампа, meta и undo-логов плана после успешной проверки по флагу решения.
package orchestrator

import (
	"errors"
	"os"
	"sort"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func (a *taskActor) cleanupPlanBackups(task domain.Task) {
	if task.Plan == nil || task.Decision == nil || !task.Decision.DeleteBackupAfterVerify {
		return
	}
	seen := map[string]bool{}
	paths := make([]string, 0)
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		paths = append(paths, path)
	}
	for _, action := range task.Plan.Actions {
		if action.Kind != domain.ActionKindSQLExec {
			continue
		}
		add(action.Preview.Backup)
		if action.Preview.Backup != "" {
			add(action.Preview.Backup + ".meta.json")
		}
		if action.Preview.SQL != nil {
			add(action.Preview.SQL.UndoLog)
			add(action.Preview.SQL.UndoPending)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		exitCode := 0
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			exitCode = 1
			a.svc.logger.Warn("backup cleanup failed", "task", string(task.ID), "path", path, "error", err)
		}
		a.appendJournal(journal.NewBackupDeleteEvent(task.ID, path, exitCode))
	}
}
