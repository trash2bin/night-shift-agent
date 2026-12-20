// plan.go: план, действия command/file_write/script, предпросмотр и уровни риска.
package domain

// Значения Action.Kind. sql_exec появится в фазе 2.
const (
	ActionKindCommand   = "command"
	ActionKindFileWrite = "file_write"
	ActionKindScript    = "script"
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
	Summary  string   `json:"summary"`   // из модели, обрезана кодом до 500 символов
	Risk     Risk     `json:"risk"`      // считается кодом по тегам риска действий
	Actions  []Action `json:"actions"`   // порядок и index назначает код
	PlanHash string   `json:"plan_hash"` // hex(sha256(json.Marshal(actions)))
}

// Одно действие плана: команда, запись файла или явный скрипт на target.
type Action struct {
	Index   int            `json:"index"`             // 1-based внутри плана
	Kind    string         `json:"kind"`              // command | file_write | script
	Command *CommandAction `json:"command,omitempty"` // для kind=command
	File    *FileAction    `json:"file,omitempty"`    // для kind=file_write
	Script  *ScriptAction  `json:"script,omitempty"`  // для kind=script
	Reason  string         `json:"reason,omitempty"`  // зачем действие; входит в plan_hash
	Repeat  int            `json:"repeat"`            // сколько раз разрешено исполнить; входит в plan_hash
	Preview Preview        `json:"preview"`           // считается кодом и в plan_hash не входит
}

// Действие-команда: argv без оболочки и необязательный stdin.
type CommandAction struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
}

// Действие записи файла: полное новое содержимое.
type FileAction struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Явный скрипт на target: интерпретатор и полное содержимое, которое видит человек.
type ScriptAction struct {
	Interpreter string `json:"interpreter"` // bash | python3
	Content     string `json:"content"`
}

// Предпросмотр действия, посчитанный кодом до одобрения плана. Модель эти поля не задаёт.
type Preview struct {
	Diff                string         `json:"diff"`                      // unified diff a/ b/, 3 строки контекста
	NewFile             bool           `json:"new_file"`                  // файла до записи не существовало
	SizeBefore          int            `json:"size_before"`               // размер оригинала в байтах
	SHA256Before        string         `json:"sha256_before"`             // hex sha256 оригинала
	Backup              string         `json:"backup"`                    // путь к бэкапу оригинала на volume состояния
	Rollback            string         `json:"rollback"`                  // как откатить действие
	RiskTags            []string       `json:"risk_tags"`                 // теги риска по словарю контракта
	Preconditions       []Precondition `json:"preconditions"`             // проверенные предусловия
	ModelClaimsMismatch []string       `json:"model_claims_mismatch"`     // расхождения цифр модели с посчитанными кодом
	ResolvedArgv        []string       `json:"resolved_argv,omitempty"`   // argv с абсолютными путями исполняемых слотов
	WritePaths          []string       `json:"write_paths,omitempty"`     // вычисленные цели записи действия
	SensitiveReads      []string       `json:"sensitive_reads,omitempty"` // пути чувствительных чтений плана; содержимое не читается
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
