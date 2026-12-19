// class.go: классы команд и итог классификации.
package gate

// Класс команды; порядок read < mutate < forbidden задаёт максимум по дереву.
type Class string

const (
	Read      Class = "read"
	Mutate    Class = "mutate"
	Forbidden Class = "forbidden"
)

func (c Class) rank() int {
	switch c {
	case Read:
		return 0
	case Mutate:
		return 1
	case Forbidden:
		return 2
	}
	return 1
}

// Итог классификации: класс, имя сработавшего правила и причина для не-read атома.
type Result struct {
	Class Class
	Rule  string
	Cause string
}

// Классифицирует команду встроенным набором правил.
func Classify(command string) Result {
	return defaultEngine.Classify(command)
}

// Классифицирует команду правилами движка; ошибка разбора даёт forbidden.
func (e *Engine) Classify(command string) Result {
	return e.classifyCommand(command, callContext{})
}

func (e *Engine) classifyCommand(command string, ctx callContext) Result {
	file, err := parseFile(command)
	if err != nil {
		return Result{Class: Forbidden, Rule: "syntax", Cause: "syntax"}
	}
	w := walker{engine: e}
	w.stmts(file.Stmts, ctx)
	if !w.seen {
		return Result{Class: Mutate, Rule: "empty", Cause: "empty"}
	}
	if w.result.Rule == "" {
		return Result{Class: Read, Rule: "read"}
	}
	if w.result.Class == Read {
		w.result.Cause = ""
		return w.result
	}
	if w.result.Cause == "" {
		w.result.Cause = normalizeCause(w.result.Rule)
	}
	return w.result
}

// ClassifyEffectiveArgv снимает обёртки встроенным движком (для планировщика и тестов).
func ClassifyEffectiveArgv(argv []string) ([]string, bool) {
	return defaultEngine.EffectiveArgv(argv)
}

// IsScriptCommand сообщает, что argv запускает оболочку или интерпретатор (встроенная политика).
func IsScriptCommand(argv []string) bool {
	return defaultEngine.IsScriptCommand(argv)
}
