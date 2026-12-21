// event.go: схема записи журнала, допустимые акторы и типы, проверка полей.
package journal

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Кто совершил действие в журнале.
type Actor string

const (
	ActorHuman   Actor = "human"
	ActorOps     Actor = "ops"
	ActorVerify  Actor = "verify"
	ActorWatcher Actor = "watcher"
	ActorSystem  Actor = "system"
)

// Тип записи журнала.
type EventType string

const (
	TypeTask      EventType = "task"
	TypePlan      EventType = "plan"
	TypeApproval  EventType = "approval"
	TypeRejection EventType = "rejection"
	TypeQuestion  EventType = "question"
	TypeReply     EventType = "reply"
	TypeCommand   EventType = "command"
	TypeVerify    EventType = "verify"
	TypeResult    EventType = "result"
)

// Одна строка журнала. Текст задачи допустим только у task, preflight — только у command.
type Event struct {
	Ts         time.Time `json:"ts"`
	Task       string    `json:"task"`
	Actor      Actor     `json:"actor"`
	Type       EventType `json:"type"`
	Content    string    `json:"content"`
	Text       string    `json:"text,omitempty"`
	Preflight  bool      `json:"preflight,omitempty"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Output     string    `json:"output,omitempty"`
	OutputFile string    `json:"output_file,omitempty"`
}

// Сообщает, входит ли актор в контрактный набор.
func (a Actor) Valid() bool {
	switch a {
	case ActorHuman, ActorOps, ActorVerify, ActorWatcher, ActorSystem:
		return true
	}
	return false
}

// Сообщает, входит ли тип в контрактный набор.
func (t EventType) Valid() bool {
	switch t {
	case TypeTask, TypePlan, TypeApproval, TypeRejection, TypeQuestion,
		TypeReply, TypeCommand, TypeVerify, TypeResult:
		return true
	}
	return false
}

// Проверяет схему записи перед дописыванием: актор, тип, десятичный task,
// соответствие actor/type и правило exit_code только у command.
func (e Event) Validate() error {
	if e.Ts.IsZero() {
		return errors.New("journal ts is required")
	}
	if _, err := strconv.ParseUint(e.Task, 10, 64); err != nil {
		return fmt.Errorf("journal task %q: must be a decimal string", e.Task)
	}
	if !e.Actor.Valid() {
		return fmt.Errorf("journal actor %q: unknown", e.Actor)
	}
	if !e.Type.Valid() {
		return fmt.Errorf("journal type %q: unknown", e.Type)
	}
	if !actorAllowed(e.Type, e.Actor) {
		return fmt.Errorf("journal type %q cannot have actor %q", e.Type, e.Actor)
	}
	if e.Text != "" && e.Type != TypeTask {
		return fmt.Errorf("journal %s event must not have task text", e.Type)
	}
	if e.Preflight && e.Type != TypeCommand {
		return fmt.Errorf("journal %s event must not be preflight", e.Type)
	}
	if e.Type == TypeCommand {
		if e.Text != "" {
			return errors.New("journal command event must not have task text")
		}
		if e.ExitCode == nil {
			return errors.New("journal command event requires exit_code")
		}
		return nil
	}
	if e.Preflight {
		return fmt.Errorf("journal %s event must not be preflight", e.Type)
	}
	if e.ExitCode != nil {
		return fmt.Errorf("journal %s event must not have exit_code", e.Type)
	}
	if e.Output != "" || e.OutputFile != "" {
		return fmt.Errorf("journal %s event must not have output or output_file", e.Type)
	}
	return nil
}

func actorAllowed(typ EventType, actor Actor) bool {
	switch typ {
	case TypeTask, TypeResult:
		return actor == ActorSystem
	case TypePlan, TypeQuestion:
		return actor == ActorOps
	case TypeApproval, TypeRejection, TypeReply:
		return actor == ActorHuman
	case TypeCommand:
		return actor == ActorOps || actor == ActorVerify || actor == ActorWatcher || actor == ActorSystem
	case TypeVerify:
		return actor == ActorVerify
	}
	return false
}

func now() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}
