// analyze.go: доказательный разбор argv команды: снятие обёрток, контекст, цели записи.
package gate

import (
	"path"
	"slices"
	"strings"
)

// Роли исполняемых слотов цепочки обёрток.
const (
	ExecRoleWrapper = "wrapper"
	ExecRoleCommand = "command"
)

// контекст исполнения слота после уже снятых обёрток.
type CommandContext struct {
	User          string   // эффективный пользователь; пусто — пользователь SSH (ops)
	Group         string   // эффективная группа sudo -g, если задана
	Sudo          bool     // слот исполняется через sudo
	PreserveEnv   bool     // sudo -E/--preserve-env сохраняет PATH
	Cwd           string   // абсолютный cwd команды; пусто — cwd target по умолчанию
	CwdRelative   string   // относительный cwd обёртки, требующий cwd target
	PathMode      string   // ops | sudo | default
	PathAmbiguous bool     // PATH неоднозначен (env -u PATH, PATH=...): fail-closed
	EnvCleared    bool     // env -i/exec -c
	Chroot        string   // sudo -R: пути несравнимы с хостом
	Background    bool     // sudo -b
	DefaultPath   []string // PATH по умолчанию из политики для env -i/command -p
}

func (c CommandContext) clone() CommandContext {
	next := c
	next.DefaultPath = append([]string(nil), c.DefaultPath...)
	return next
}

// исполняемый слот argv (обёртка или эффективная команда).
type CommandExecutable struct {
	ArgvIndex int            // индекс в исходном argv
	Argv0     string         // как в argv
	Role      string         // wrapper | command
	Context   CommandContext // контекст резолва этого слота
}

// доказанная цель записи/изменения пути из command-argv.
type WriteTarget struct {
	Command    string   // эффективная команда (tee, cp, dd, sed, ...)
	Raw        string   // операнд как в argv
	Path       string   // абсолютный cleaned путь; пусто, если cwd неизвестен
	Op         string   // write|modify|remove|chmod|chown|chgrp|mkdir|link|move|move-src|install|truncate|shred|touch|patch
	FromStdin  bool     // содержимое берётся из stdin действия
	Executable bool     // запись создаёт/помечает исполняемый файл
	Remove     bool     // операция удаляет путь
	Recursive  bool     // рекурсивная операция
	Candidates []string // альтернативные абсолютные пути (dest как каталог)
	Relative   bool     // исходный операнд относительный
	Device     bool     // путь устройства
	Stream     bool     // поток, а не файл
	LinkKind   string   // symlink | hardlink для операций-ссылок
	Sources    []string // абсолютные разрешённые источники ссылки
}

// результат разбора одного command-действия без запуска команд.
type CommandAnalysis struct {
	Original       []string
	Effective      []string
	Context        CommandContext
	Executables    []CommandExecutable
	Targets        []WriteTarget
	Reasons        []string // короткие машинные причины fail-closed
	StdinFed       bool
	Lookup         bool       // command -v/sudo -l: исполнения команды нет
	NeedsCwd       bool       // относительный путь требует cwd target (pwd)
	SensitiveReads []string   // пути чувствительных чтений из правил sensitive_reads
	Reads          []ReadPath // все статические пути чтения эффективной команды
}

func (a *CommandAnalysis) addReason(format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = sprintf(format, args...)
	}
	if !slices.Contains(a.Reasons, msg) {
		a.Reasons = append(a.Reasons, msg)
	}
}

// разбирает argv встроенной политикой; cwd — известный cwd target
// (пусто, если ещё не прочитан: относительные пути дают fail-closed причину и NeedsCwd).
func AnalyzeCommand(argv []string, stdin, cwd string) CommandAnalysis {
	return defaultEngine.AnalyzeCommand(argv, stdin, cwd)
}

// разбирает argv политикой движка.
func (e *Engine) AnalyzeCommand(argv []string, stdin, cwd string) CommandAnalysis {
	res := CommandAnalysis{
		Original: append([]string(nil), argv...),
		StdinFed: stdin != "",
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		res.addReason("empty-argv")
		return res
	}
	uw := e.unwrapCommand(argv, cwd)
	res.Context = uw.Context
	res.Executables = uw.Executables
	res.Lookup = uw.Lookup
	res.NeedsCwd = uw.NeedsCwd
	for _, reason := range uw.Reasons {
		res.addReason("%s", reason)
	}
	if cwd == "" {
		for _, exec := range res.Executables {
			if strings.Contains(exec.Argv0, "/") && !strings.HasPrefix(exec.Argv0, "/") &&
				exec.Context.Cwd == "" && exec.Context.CwdRelative == "" {
				res.NeedsCwd = true
				res.addReason("relative-command-unknown-cwd")
			}
		}
	}
	if len(uw.Effective) > 0 {
		res.Effective = append([]string(nil), uw.Effective...)
	} else if len(uw.Reasons) == 0 {
		res.addReason("no-effective-argv")
		return res
	}
	if len(uw.Reasons) > 0 || len(uw.Effective) == 0 {
		return res
	}
	ctx := uw.Context
	if ctx.Chroot != "" {
		res.addReason("sudo-chroot: paths are relative to chroot %q", ctx.Chroot)
	}
	for _, side := range uw.SideWrites {
		e.addWriteTarget(&res, side.ctx, cwd, "time", side.path, "write", false, false)
	}
	e.extractCommandTargets(&res, ctx, cwd, stdin != "")
	reads, dynamic, needsCwd := e.sensitiveReadsFromEffective(res.Effective, ctx, cwd)
	res.SensitiveReads = reads
	var readPaths ReadAnalysis
	e.collectEffectiveReads(&readPaths, staticArgs(res.Effective...), ctx, cwd)
	res.Reads = readPaths.Reads
	if needsCwd {
		res.NeedsCwd = true
	}
	for _, cause := range dynamic {
		res.addReason("sensitive-read-dynamic: %s", cause)
	}
	return res
}

// возвращает PATH-каталоги исполняемых файлов из встроенной политики.
func ExecDirs() []string {
	return defaultEngine.ExecDirs()
}

// возвращает копию списка writes.exec_dirs политики движка.
func (e *Engine) ExecDirs() []string {
	return append([]string(nil), e.policy.Writes.ExecDirs...)
}

// возвращает writes.exec_dirs текущего движка с горячей перезагрузкой.
func (r *Reloader) ExecDirs() []string {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.ExecDirs()
}

// разбирает argv текущим движком с горячей перезагрузкой.
func (r *Reloader) AnalyzeCommand(argv []string, stdin, cwd string) CommandAnalysis {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.AnalyzeCommand(argv, stdin, cwd)
}

// возвращает копию resolve.default_path встроенной политики.
func DefaultPath() []string {
	return append([]string(nil), defaultPolicy.Resolve.DefaultPath...)
}

func shellName(policy *UnprovablePolicy, name string) bool {
	return slices.Contains(policy.ShellNames, name)
}

func (e *Engine) scriptInterpreterRisk(base string) (string, bool) {
	unprovable := &e.policy.Unprovable
	switch {
	case slices.Contains(unprovable.Shells, base):
		return "script-shell: " + base, true
	case slices.Contains(unprovable.Interpreters, base) ||
		slices.ContainsFunc(unprovable.InterpreterPrefixes, func(prefix string) bool {
			return strings.HasPrefix(base, prefix)
		}):
		return "script-interpreter: " + base, true
	case slices.ContainsFunc(unprovable.LoaderPrefixes, func(prefix string) bool {
		return strings.HasPrefix(base, prefix)
	}):
		return "loader: " + base, true
	}
	return "", false
}

func (e *Engine) opaqueWriter(base string, args []string) (string, bool) {
	for _, rule := range e.policy.Unprovable.OpaqueWriters {
		if rule.Command != base {
			continue
		}
		if len(rule.Flags) == 0 && len(rule.Words) == 0 {
			return "opaque-writer: " + base, true
		}
		for _, flag := range rule.Flags {
			if slices.ContainsFunc(args, func(token string) bool {
				return flagMatches(token, flag)
			}) {
				return "opaque-writer: " + base, true
			}
		}
		for _, word := range rule.Words {
			if slices.Contains(args, word) {
				return "opaque-writer: " + base, true
			}
		}
	}
	return "", false
}

func (p *PathPolicy) isStream(raw string) bool {
	clean := path.Clean(raw)
	if slices.Contains(p.StreamDevices, clean) || slices.Contains(p.SafeDevices, clean) {
		return true
	}
	return hasAnyPrefix(clean, p.StreamPrefixes)
}

// сообщает, что путь в операнде читает stdin, а не файл.
func (e *Engine) stdinSource(clean string) bool {
	if clean == "-" {
		return false
	}
	return slices.Contains(e.policy.Stdin.StdinPaths, clean)
}
