// registry_env.go: helper старта, который подхватывает необязательный DEEPSEEK_MODEL и дополняет реестр по схеме ядра.
package llm

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"

	corellm "github.com/trash2bin/agentygo/llm"
)

// LoadRegistryForModel читает реестр строго; если envModel задан и отсутствует в models,
// добавляет модель в структуру models/providers/pools ядра (цены нулевые до правки JSON).
func LoadRegistryForModel(path, envModel, pool string) (corellm.Registry, error) {
	registry, err := LoadRegistry(path)
	if err != nil {
		return corellm.Registry{}, err
	}
	model := strings.TrimSpace(envModel)
	if model == "" {
		return registry, nil
	}
	if _, ok := registry.Models[model]; ok {
		return registry, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return corellm.Registry{}, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return corellm.Registry{}, err
	}
	models := map[string]json.RawMessage{}
	if err := json.Unmarshal(doc["models"], &models); err != nil {
		return corellm.Registry{}, err
	}
	providers := map[string]json.RawMessage{}
	if err := json.Unmarshal(doc["providers"], &providers); err != nil {
		return corellm.Registry{}, err
	}
	pools := map[string][]string{}
	if err := json.Unmarshal(doc["pools"], &pools); err != nil {
		return corellm.Registry{}, err
	}

	poolName := strings.TrimSpace(pool)
	if poolName == "" {
		poolName = "smart"
	}
	provider := chooseProvider(providers, pools[poolName])
	if _, ok := providers[provider]; !ok {
		raw, err := json.Marshal(map[string]any{
			"name": provider, "retries": 2, "timeout_ms": 120000, "error_patterns": []any{},
		})
		if err != nil {
			return corellm.Registry{}, err
		}
		providers[provider] = raw
	}
	if chain, ok := pools[poolName]; !ok {
		pools[poolName] = []string{provider}
	} else if !slices.Contains(chain, provider) {
		pools[poolName] = append(chain, provider)
	}

	modelSpec, err := json.Marshal(map[string]any{
		"id":           model,
		"provider":     provider,
		"capabilities": map[string]any{"streaming": true, "tool_calling": true},
		"pricing":      map[string]any{},
	})
	if err != nil {
		return corellm.Registry{}, err
	}
	models[model] = modelSpec
	if doc["models"], err = json.Marshal(models); err != nil {
		return corellm.Registry{}, err
	}
	if doc["providers"], err = json.Marshal(providers); err != nil {
		return corellm.Registry{}, err
	}
	if doc["pools"], err = json.Marshal(pools); err != nil {
		return corellm.Registry{}, err
	}
	merged, err := json.Marshal(doc)
	if err != nil {
		return corellm.Registry{}, err
	}
	return corellm.DecodeRegistry(bytes.NewReader(merged))
}

func chooseProvider(providers map[string]json.RawMessage, chain []string) string {
	if _, ok := providers["deepseek"]; ok {
		return "deepseek"
	}
	if len(chain) > 0 {
		return chain[0]
	}
	if len(providers) == 1 {
		for name := range providers {
			return name
		}
	}
	return "deepseek"
}
