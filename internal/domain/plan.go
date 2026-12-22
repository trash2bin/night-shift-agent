// plan.go: план, действия command/file_write/script/sql_exec, предпросмотр и уровни риска.
package domain

// Значения Action.Kind.
const (
	ActionKindCommand   = "command"
	ActionKindFileWrite = "file_write"
	ActionKindScript    = "script"
	ActionKindSQLExec   = "sql_exec"
)

// Уровень риска плана, вычисленный кодом по тегам риска; модель его не передаёт.
type Risk string

const (
	RiskLow    Risk = "low"    // только теги без записи на сервер
	RiskMedium Risk = "medium" // есть запись: config_write, file_overwrite, new_file или package_install
	RiskHigh   Risk = "high"   // есть service_restart, target_script, executable_write или data_write
)

// Сообщает, входит ли значение в словарь low/medium/high.
func (r Risk) Valid() bool {
	return r == RiskLow || r == RiskMedium || r == RiskHigh
}

// Замороженный план изменений, одобряемый человеком целиком.
type Plan struct {
	ID       string   `json:"id"`        // "<task>-<n>", n: 1-based счётчик принятых планов задачи
	Task     TaskID   `json:"task"`      // задача-владелец
	Summary  string   `json:"summary"`   // из модели, обрезана кодом до 2000 рун
	Risk     Risk     `json:"risk"`      // считается кодом по тегам риска действий
	Actions  []Action `json:"actions"`   // порядок и index назначает код
	PlanHash string   `json:"plan_hash"` // hex(sha256(json.Marshal(actions)))
}

// Одно действие плана: команда, запись файла, явный скрипт или sql_exec.
type Action struct {
	Index   int            `json:"index"`             // 1-based внутри плана
	Kind    string         `json:"kind"`              // command | file_write | script | sql_exec
	Command *CommandAction `json:"command,omitempty"` // для kind=command
	File    *FileAction    `json:"file,omitempty"`    // для kind=file_write
	Script  *ScriptAction  `json:"script,omitempty"`  // для kind=script
	SQL     *SQLAction     `json:"sql,omitempty"`     // для kind=sql_exec
	Reason  string         `json:"reason,omitempty"`  // зачем действие; входит в plan_hash
	Repeat  int            `json:"repeat"`            // сколько раз разрешено исполнить; входит в plan_hash
	Preview Preview        `json:"preview"`           // считается кодом и в plan_hash не входит
}

// Действие-команда: argv без оболочки и необязательный stdin.
type CommandAction struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
}

// Действие записи файла: полное новое содержимое и необязательная запись от root.
type FileAction struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Sudo    bool   `json:"sudo,omitempty"`
}

// Явный скрипт на target: интерпретатор и полное содержимое, которое видит человек.
type ScriptAction struct {
	Interpreter string `json:"interpreter"` // bash | python3
	Content     string `json:"content"`
}

// Замороженное действие изменения данных: эффективные database/host/port и канонический SQL.
type SQLAction struct {
	Database string `json:"database"`
	SQL      string `json:"sql"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
}

// Снимок таблицы для проверки неизменности строк: count, sha256 канонических строк и полнота.
type TableSnapshot struct {
	Rows     int64  `json:"rows"`
	SHA256   string `json:"sha256,omitempty"`
	Complete bool   `json:"complete"`
}

// предпросмотр одной таблицы, затронутой sql_exec.
type SQLTablePreview struct {
	Table        string           `json:"table"`
	Kind         string           `json:"kind"` // target | cascade
	PrimaryKey   []string         `json:"primary_key"`
	RowsAffected int64            `json:"rows_affected"`
	PKs          []map[string]any `json:"pks"`
	Fingerprint  string           `json:"fingerprint"`
	Examples     []map[string]any `json:"examples"`
	Before       *TableSnapshot   `json:"before,omitempty"`
}

// посчитанный кодом предпросмотр sql_exec.
type SQLPreview struct {
	Database     string            `json:"database"`
	Statement    string            `json:"statement"` // insert | update | delete
	Tables       []SQLTablePreview `json:"tables"`
	RowsAffected int64             `json:"rows_affected"`
	UndoLog      string            `json:"undo_log"`
	UndoPending  string            `json:"undo_pending"`
}

// Один сохранённый оригинал файла, который меняет command.
type BackupPreview struct {
	Target       string `json:"target"`
	Backup       string `json:"backup"`
	SizeBefore   int    `json:"size_before"`
	SHA256Before string `json:"sha256_before"`
}

// Предпросмотр действия, посчитанный кодом до одобрения плана. Модель эти поля не задаёт.
type Preview struct {
	Diff                string          `json:"diff"`                      // unified diff a/ b/, 3 строки контекста
	NewFile             bool            `json:"new_file"`                  // файла до записи не существовало
	SizeBefore          int             `json:"size_before"`               // размер оригинала в байтах
	SHA256Before        string          `json:"sha256_before"`             // hex sha256 оригинала
	Backup              string          `json:"backup"`                    // путь к бэкапу оригинала на volume состояния
	Backups             []BackupPreview `json:"backups,omitempty"`         // бэкапы целей файловых command
	Rollback            string          `json:"rollback"`                  // как откатить действие
	RiskTags            []string        `json:"risk_tags"`                 // теги риска по словарю контракта
	Preconditions       []Precondition  `json:"preconditions"`             // проверенные предусловия
	ModelClaimsMismatch []string        `json:"model_claims_mismatch"`     // расхождения цифр модели с посчитанными кодом
	ResolvedArgv        []string        `json:"resolved_argv,omitempty"`   // argv с абсолютными путями исполняемых слотов
	WritePaths          []string        `json:"write_paths,omitempty"`     // вычисленные цели записи действия
	SensitiveReads      []string        `json:"sensitive_reads,omitempty"` // пути чувствительных чтений плана; содержимое не читается
	SQL                 *SQLPreview     `json:"sql,omitempty"`             // предпросмотр sql_exec; в plan_hash не входит
}

// Проверенное предусловие действия: unit, dir, file, content_sha256, executable,
// binary_path, binary_sha256, binary_inode, binary_mode, writable, write_path или write_identity.
type Precondition struct {
	Kind     string `json:"kind"`           // вид предусловия по словарю контракта
	Target   string `json:"target"`         // что проверяется: имя юнита, путь и т. п.
	Expected string `json:"expected"`       // ожидаемое значение
	OK       bool   `json:"ok"`             // предусловие выполнено на момент предпросмотра
	User     string `json:"user,omitempty"` // эффективный пользователь; пусто — текущий SSH-пользователь
}
