// filestore.go: адаптер ядрового filestore для сессий, планов, диалогов и sink-ов.
package store

import (
	"errors"
	"fmt"

	"github.com/trash2bin/agentygo/core"
	agentstore "github.com/trash2bin/agentygo/store"
	"github.com/trash2bin/agentygo/store/filestore"
)

// Адаптер файлового хранилища ядра ко всем store-интерфейсам.
type FileStore struct {
	*filestore.Store
}

var (
	_ agentstore.SessionStore      = (*FileStore)(nil)
	_ agentstore.ConversationStore = (*FileStore)(nil)
	_ agentstore.SessionIndex      = (*FileStore)(nil)
	_ agentstore.PlanResolver      = (*FileStore)(nil)
	_ agentstore.SessionSink       = (*FileStore)(nil)
	_ agentstore.UsageSink         = (*FileStore)(nil)
	_ agentstore.UsageReader       = (*FileStore)(nil)
)

// Открывает файловое хранилище с каталогом состояния и планом по умолчанию.
func OpenFileStore(root string, defaultBudget core.Budget) (*FileStore, error) {
	if defaultBudget.MaxTurns < 1 || defaultBudget.MaxDurationMillis < 1 ||
		defaultBudget.Model == "" || defaultBudget.Pool == "" {
		return nil, errors.New("filestore default budget is incomplete")
	}
	inner, err := filestore.Open(filestore.Config{
		Root:          root,
		DefaultBudget: defaultBudget,
	})
	if err != nil {
		return nil, fmt.Errorf("open filestore %s: %w", root, err)
	}
	return &FileStore{Store: inner}, nil
}
