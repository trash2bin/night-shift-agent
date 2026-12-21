// execution.go: факт одного исполнения одобренного действия для входа проверки.
package domain

// Эхо файла действия без содержимого — для факта исполнения.
type ExecutionFileEcho struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Эхо скрипта действия без содержимого — для факта исполнения.
type ExecutionScriptEcho struct {
	Interpreter string `json:"interpreter"`
	Size        int    `json:"size"`
	SHA256      string `json:"sha256"`
}

// факт исполнения по одной таблице sql_exec.
type ExecutionSQLTable struct {
	Table        string           `json:"table"`
	RowsAffected int64            `json:"rows_affected"`
	PKs          []map[string]any `json:"pks,omitempty"`
	Fingerprint  string           `json:"fingerprint,omitempty"`
	UndoLog      string           `json:"undo_log,omitempty"`
	Before       *TableSnapshot   `json:"before,omitempty"`
	After        *TableSnapshot   `json:"after,omitempty"`
}

// SQL-факт исполнения для verify.
type ExecutionSQLFact struct {
	Database     string              `json:"database"`
	SQL          string              `json:"sql"`
	RowsAffected int64               `json:"rows_affected"`
	Tables       []ExecutionSQLTable `json:"tables"`
}

// Один результат исполнения действия плана; хранится в файле задачи, чтобы
// verify-сессия видела факты без чтения истории ops и журнала. Stdout и Stderr
// содержат дайджест потоков (20 строк или 2048 байт каждого).
type ExecutionFact struct {
	PlanID          string               `json:"plan_id"`
	Index           int                  `json:"index"` // 1-based index действия в плане
	Kind            string               `json:"kind"`
	Command         *CommandAction       `json:"command,omitempty"`
	File            *ExecutionFileEcho   `json:"file,omitempty"`
	Script          *ExecutionScriptEcho `json:"script,omitempty"`
	SQL             *ExecutionSQLFact    `json:"sql,omitempty"`
	Reason          string               `json:"reason,omitempty"`
	Repeat          int                  `json:"repeat"`
	ExitCode        int                  `json:"exit_code"`
	Stdout          string               `json:"stdout,omitempty"`
	Stderr          string               `json:"stderr,omitempty"`
	Truncated       bool                 `json:"truncated,omitempty"`
	TimedOut        bool                 `json:"timed_out,omitempty"`
	DurationMS      int                  `json:"duration_ms"`
	ExecutionsUsed  int                  `json:"executions_used"`
	ExecutionsLimit int                  `json:"executions_limit"`
}
