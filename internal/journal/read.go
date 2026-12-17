// read.go: чтение журнала с игнорированием недописанного хвоста в конце файла.
package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Читает журнал: полные строки проверяются по схеме, недописанный хвост без завершающего
// перевода строки игнорируется. Битые строки в середине файла считаются ошибкой.
func Read(path string) ([]Event, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("journal %s: %w", path, err)
	}
	lines := bytes.Split(data, []byte("\n"))
	events := make([]Event, 0, len(lines))
	for i, line := range lines {
		if i == len(lines)-1 {
			// Последний фрагмент без перевода строки: хвост прерванной записи.
			break
		}
		if len(line) == 0 {
			return nil, fmt.Errorf("journal %s: line %d: empty line", path, i+1)
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("journal %s: line %d: %w", path, i+1, err)
		}
		if err := ev.Validate(); err != nil {
			return nil, fmt.Errorf("journal %s: line %d: %w", path, i+1, err)
		}
		events = append(events, ev)
	}
	return events, nil
}
