// router.go: сборка роутера ядра с общим OpenAI-совместимым клиентом для провайдеров реестра.
package llm

import (
	"fmt"
	"log/slog"

	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/store"
)

// NewRouter собирает роутер ядра: один клиент обслуживает все провайдеры реестра,
// потому что приложение знает только один совместимый endpoint из окружения.
func NewRouter(
	registry corellm.Registry,
	apiKey, baseURL string,
	usage store.UsageSink,
	metrics meter.Meter,
	logger *slog.Logger,
) (*corellm.Router, error) {
	client, err := NewClient(apiKey, baseURL)
	if err != nil {
		return nil, err
	}
	clients := make(map[string]corellm.Client, len(registry.Providers))
	for name := range registry.Providers {
		clients[name] = client
	}
	router, err := corellm.NewRouter(registry, clients, usage, metrics, logger)
	if err != nil {
		return nil, fmt.Errorf("build llm router: %w", err)
	}
	return router, nil
}
