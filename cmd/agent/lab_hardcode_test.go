// Тест-страж: код агента не должен знать имена и пути учебного сервера.
package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var labLayoutTokens = []string{
	"labapp",
	"lab-app",
	"lab-app.env",
	"/etc/lab-app",
	"/opt/lab-app",
	"/var/backups/labapp",
	"lab-db-init",
	"lab-db-backup",
	"lab_backup",
	"lab-backup",
	"bonus_ledger",
	"lab_app_",
	"storeapp",
	"store-app",
	"store_app",
	"store-setup",
	"/opt/store-app",
	"/etc/store-app",
	"/var/backups/storeapp",
}

func TestAgentDoesNotHardcodeLabLayout(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "internal"))
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lower := strings.ToLower(string(body))
		for _, token := range labLayoutTokens {
			if strings.Contains(lower, token) {
				t.Errorf("%s: contains lab layout token %q", path, token)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
