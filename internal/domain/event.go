// event.go: типизированное событие задачи для потока SSE и watch.
package domain

import "time"

// Типы событий потока задачи.
const (
	EventState   = "state"
	EventTool    = "tool"
	EventCommand = "command"
	EventPlan    = "plan"
	EventVerdict = "verdict"
	EventUsage   = "usage"
	EventWarning = "warning"
	EventModel   = "model"
)

// Типизированное предупреждение о лимите бюджета из события ядра.
type BudgetEvent struct {
	Resource string `json:"resource"`
	Limit    int64  `json:"limit,omitempty"`
	Used     int64  `json:"used,omitempty"`
}

// Событие задачи для SSE и watch; ID назначает служба задач монотонным счётчиком.
type TaskEvent struct {
	ID    int64     `json:"-"`
	TS    time.Time `json:"ts"`
	Task  TaskID    `json:"task"`
	Event string    `json:"event"`

	State   State  `json:"state,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Args    string `json:"args,omitempty"`
	Status  string `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
	Command string `json:"command,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Output  string `json:"output,omitempty"`
	Stdout  string `json:"stdout,omitempty"`
	Stderr  string `json:"stderr,omitempty"`

	ExitCode        *int   `json:"exit_code,omitempty"`
	PlanID          string `json:"plan_id,omitempty"`
	PlanHash        string `json:"plan_hash,omitempty"`
	Risk            string `json:"risk,omitempty"`
	Actions         int    `json:"actions,omitempty"`
	Index           int    `json:"index,omitempty"`
	ExecutionsUsed  int    `json:"executions_used,omitempty"`
	ExecutionsLimit int    `json:"executions_limit,omitempty"`
	DurationMS      int64  `json:"duration_ms,omitempty"`
	Truncated       bool   `json:"truncated,omitempty"`
	TimedOut        bool   `json:"timed_out,omitempty"`

	Budget       *BudgetEvent `json:"budget,omitempty"`
	Verdict      *Verdict     `json:"verdict,omitempty"`
	InputTokens  int64        `json:"input_tokens,omitempty"`
	OutputTokens int64        `json:"output_tokens,omitempty"`
	Cost         float64      `json:"cost,omitempty"`
	Currency     string       `json:"currency,omitempty"`
	WarningCode  string       `json:"warning_code,omitempty"`
	Turns        int          `json:"turns,omitempty"`
	ToolCalls    int          `json:"tool_calls,omitempty"`
}
