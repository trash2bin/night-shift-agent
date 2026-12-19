// observer.go: события шагов тулов для slog, SSE и watch без расширения схемы журнала.
package ops

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// событие шага приложения (tool или command) для потока задачи и лога.
type Event struct {
	TS              time.Time     `json:"ts"`
	Task            domain.TaskID `json:"task"`
	Kind            string        `json:"event"`
	Tool            string        `json:"tool,omitempty"`
	Phase           string        `json:"phase,omitempty"`
	ArgsSummary     string        `json:"args,omitempty"`
	Status          string        `json:"status,omitempty"`
	Error           string        `json:"error,omitempty"`
	Command         string        `json:"command,omitempty"`
	Output          string        `json:"output,omitempty"`
	Stdout          string        `json:"stdout,omitempty"`
	Stderr          string        `json:"stderr,omitempty"`
	ExitCode        *int          `json:"exit_code,omitempty"`
	PlanID          string        `json:"plan_id,omitempty"`
	Index           int           `json:"index,omitempty"`
	ExecutionsUsed  int           `json:"executions_used,omitempty"`
	ExecutionsLimit int           `json:"executions_limit,omitempty"`
	DurationMS      int64         `json:"duration_ms,omitempty"`
	Truncated       bool          `json:"truncated,omitempty"`
	TimedOut        bool          `json:"timed_out,omitempty"`
	Detail          string        `json:"detail,omitempty"`
}

// EventSink принимает события шагов; оркестратор раздаёт их в SSE и watch.
type EventSink interface {
	Emit(Event)
}

// observeOutputMaxRunes ограничивает вывод команды в событии SSE, чтобы поток оставался лёгким.
const observeOutputMaxRunes = 2000

// SinkFunc адаптирует функцию к EventSink.
type SinkFunc func(Event)

func (f SinkFunc) Emit(ev Event) {
	if f != nil {
		f(ev)
	}
}

// пишет события шагов в slog с идентификатором задачи.
type LogSink struct{ logger *slog.Logger }

// создаёт приёмник событий в slog.
func NewLogSink(logger *slog.Logger) *LogSink {
	if logger == nil {
		logger = slog.Default()
	}
	return &LogSink{logger: logger}
}

func (l *LogSink) Emit(ev Event) {
	attrs := []slog.Attr{
		slog.Time("ts", ev.TS),
		slog.String("task", string(ev.Task)),
		slog.String("event", ev.Kind),
		slog.String("tool", ev.Tool),
		slog.String("phase", ev.Phase),
		slog.String("args", ev.ArgsSummary),
		slog.String("status", ev.Status),
		slog.String("error", ev.Error),
		slog.String("command", ev.Command),
		slog.String("plan_id", ev.PlanID),
		slog.Int("index", ev.Index),
		slog.Int("executions_used", ev.ExecutionsUsed),
		slog.Int("executions_limit", ev.ExecutionsLimit),
		slog.Int64("duration_ms", ev.DurationMS),
		slog.Bool("truncated", ev.Truncated),
		slog.Bool("timed_out", ev.TimedOut),
		slog.String("detail", ev.Detail),
	}
	if ev.ExitCode != nil {
		attrs = append(attrs, slog.Int("exit_code", *ev.ExitCode))
	}
	l.logger.LogAttrs(context.Background(), slog.LevelInfo, "task step", attrs...)
}

// EmitPoolReset пишет событие сброса пула одобренных действий при одобрении нового плана.
func EmitPoolReset(sink EventSink, logger *slog.Logger, task domain.TaskID, reset bool) {
	ev := Event{
		TS: time.Now().UTC(), Task: task, Kind: "tool", Tool: "approve_plan",
		Phase: "pool_reset", Status: "ok", Detail: "reset=" + strconv.FormatBool(reset),
	}
	emitExternal(sink, logger, ev)
}

// EmitVerifyRestart пишет событие перезапуска упавшей verify-сессии.
func EmitVerifyRestart(sink EventSink, logger *slog.Logger, task domain.TaskID, reason string) {
	ev := Event{
		TS: time.Now().UTC(), Task: task, Kind: "tool", Tool: "verify",
		Phase: "verify_restart", Status: "ok", Detail: reason,
	}
	emitExternal(sink, logger, ev)
}

func emitExternal(sink EventSink, logger *slog.Logger, ev Event) {
	if logger != nil {
		NewLogSink(logger).Emit(ev)
	}
	if sink != nil {
		sink.Emit(ev)
	}
}
