// recorder.go: общий рекордер команд для вызывающего слоя: артефакт вывода и запись command.
package journal

import (
	"errors"
	"fmt"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Пишет команды в журнал и сохраняет полный вывод; адаптеры не знают о журнале.
type Recorder struct {
	writer  *Writer
	outputs *Outputs
}

// Создаёт рекордер поверх открытого журнала и хранилища артефактов вывода.
func NewRecorder(writer *Writer, outputs *Outputs) (*Recorder, error) {
	if writer == nil {
		return nil, errors.New("journal recorder: writer is required")
	}
	if outputs == nil {
		return nil, errors.New("journal recorder: outputs store is required")
	}
	return &Recorder{writer: writer, outputs: outputs}, nil
}

// Дописывает готовое событие журнала.
func (r *Recorder) Append(ev Event) error {
	if err := r.writer.Append(ev); err != nil {
		return fmt.Errorf("journal recorder: %w", err)
	}
	return nil
}

// Записывает command с кодом возврата, дайджестом и файлом полного вывода.
func (r *Recorder) Record(
	task domain.TaskID,
	actor Actor,
	command string,
	exitCode int,
	stdout, stderr []byte,
) (Output, error) {
	saved, err := r.outputs.Save(task, stdout, stderr)
	if err != nil {
		return Output{}, err
	}
	ev := NewCommandEvent(task, actor, command, exitCode, saved.Digest, saved.Path)
	if err := r.writer.Append(ev); err != nil {
		return saved, fmt.Errorf("journal recorder: %w", err)
	}
	return saved, nil
}
