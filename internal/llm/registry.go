// registry.go: строгая загрузка реестра моделей ядра и сверка model/pool на старте.
package llm

import (
	"errors"
	"fmt"
	"strings"

	corellm "github.com/trash2bin/agentygo/llm"
)

// LoadRegistry читает реестр моделей строго (DisallowUnknownFields) и проверяет его схему.
func LoadRegistry(path string) (corellm.Registry, error) {
	registry, err := corellm.LoadRegistry(path)
	if err != nil {
		return corellm.Registry{}, fmt.Errorf("load model registry %s: %w", path, err)
	}
	return registry, nil
}

// CheckModelPool проверяет значения ключей model и pool по загруженному реестру.
func CheckModelPool(registry corellm.Registry, model, pool string) error {
	if strings.TrimSpace(model) == "" {
		return errors.New(`config field "model": must not be empty`)
	}
	if _, ok := registry.Models[model]; !ok {
		return fmt.Errorf(`config field "model": model %q is not in the model registry`, model)
	}
	if strings.TrimSpace(pool) == "" {
		return errors.New(`config field "pool": must not be empty`)
	}
	if _, ok := registry.Pools[pool]; !ok {
		return fmt.Errorf(`config field "pool": pool %q is not in the model registry`, pool)
	}
	return nil
}
