// reads.go: детерминированный без ФС сбор статических путей чтения из shell и argv.
package gate

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// статический путь чтения с эффективным пользователем команды.
// Пустое User означает пользователя target по умолчанию; Redirect — путь из read-редиректа.
type ReadPath struct {
	Path     string
	Raw      string
	User     string
	Redirect bool
}

// результат сбора путей чтения и fail-closed причин без обращения к ФС.
type ReadAnalysis struct {
	Reads    []ReadPath
	Reasons  []string
	NeedsCwd bool
}

func (a *ReadAnalysis) addReason(format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = sprintf(format, args...)
	}
	if !slices.Contains(a.Reasons, msg) {
		a.Reasons = append(a.Reasons, msg)
	}
}

func (a *ReadAnalysis) addRead(item ReadPath) {
	for _, existing := range a.Reads {
		if existing.Path == item.Path && existing.User == item.User && existing.Redirect == item.Redirect {
			return
		}
	}
	a.Reads = append(a.Reads, item)
}

// AnalyzeShellReads собирает статические пути чтения из shell-команды встроенной политикой.
func AnalyzeShellReads(command, cwd string) ReadAnalysis {
	return defaultEngine.AnalyzeShellReads(command, cwd)
}

// AnalyzeShellReads собирает статические пути чтения из shell-команды политикой движка.
func (e *Engine) AnalyzeShellReads(command, cwd string) ReadAnalysis {
	var out ReadAnalysis
	file, err := parseFile(command)
	if err != nil {
		out.addReason("read-path-syntax")
		return out
	}
	w := readWalker{engine: e, cwd: cwd, out: &out}
	w.stmts(file.Stmts)
	return out
}

// AnalyzeShellReads собирает пути чтения текущим движком с горячей перезагрузкой.
func (r *Reloader) AnalyzeShellReads(command, cwd string) ReadAnalysis {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.AnalyzeShellReads(command, cwd)
}

// AnalyzeReads собирает статические пути чтения из argv встроенной политикой.
func AnalyzeReads(argv []string, cwd string) ReadAnalysis {
	return defaultEngine.AnalyzeReads(argv, cwd)
}

// AnalyzeReads собирает статические пути чтения из argv политикой движка.
func (e *Engine) AnalyzeReads(argv []string, cwd string) ReadAnalysis {
	var out ReadAnalysis
	if len(argv) == 0 {
		out.addReason("read-path-empty-argv")
		return out
	}
	uw := e.unwrapCommand(argv, cwd)
	if len(uw.Reasons) > 0 {
		for _, reason := range uw.Reasons {
			if reason == "relative-cwd-unknown" || reason == "relative-command-unknown-cwd" {
				out.NeedsCwd = true
			}
			out.addReason("%s", reason)
		}
		return out
	}
	if uw.Lookup {
		return out
	}
	if len(uw.Effective) == 0 {
		out.addReason("read-path-no-effective")
		return out
	}
	e.collectEffectiveReads(&out, staticArgs(uw.Effective...), uw.Context, cwd)
	return out
}

// AnalyzeReads собирает пути чтения текущим движком с горячей перезагрузкой.
func (r *Reloader) AnalyzeReads(argv []string, cwd string) ReadAnalysis {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.AnalyzeReads(argv, cwd)
}

// readWalker обходит AST, собирая read-редиректы и операнды read-команд.
type readWalker struct {
	engine *Engine
	cwd    string
	out    *ReadAnalysis
}

func (w *readWalker) stmts(stmts []*syntax.Stmt) {
	for _, stmt := range stmts {
		w.stmt(stmt)
	}
}

func (w *readWalker) stmt(stmt *syntax.Stmt) {
	if stmt == nil {
		return
	}
	for _, redir := range stmt.Redirs {
		w.redirect(redir)
		w.substs(redir)
	}
	if stmt.Cmd != nil {
		w.command(stmt.Cmd)
	}
}

func (w *readWalker) redirect(redir *syntax.Redirect) {
	if redir == nil || redir.Word == nil {
		return
	}
	if redir.Op != syntax.RdrIn && redir.Op != syntax.RdrInOut {
		return
	}
	targetPath, static := wordValue(redir.Word)
	if !static || hasPathExpansion(targetPath) || strings.ContainsRune(targetPath, 0) {
		w.out.addReason("read-path-dynamic: %s", redirectSource(redir))
		return
	}
	w.addPath(targetPath, targetPath, "", true, w.cwd)
}

func redirectSource(redir *syntax.Redirect) string {
	if redir == nil || redir.Word == nil {
		return "<redirect>"
	}
	if src := wordSource(redir.Word); src != "" {
		return src
	}
	return "<redirect>"
}

func (w *readWalker) command(cmd syntax.Command) {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		w.call(c)
	case *syntax.BinaryCmd:
		w.stmt(c.X)
		w.stmt(c.Y)
	case *syntax.Subshell:
		w.stmts(c.Stmts)
	case *syntax.Block:
		w.stmts(c.Stmts)
	case *syntax.IfClause:
		w.ifClause(c)
	case *syntax.WhileClause:
		w.stmts(c.Cond)
		w.stmts(c.Do)
	case *syntax.ForClause:
		w.stmts(c.Do)
		w.substs(c.Loop)
	case *syntax.RepeatClause:
		w.stmts(c.Do)
		w.substs(c.Count)
	case *syntax.CaseClause:
		for _, item := range c.Items {
			w.stmts(item.Stmts)
		}
		w.substs(c.Word)
	case *syntax.TryClause:
		if c.Try != nil {
			w.stmts(c.Try.Stmts)
		}
		if c.Always != nil {
			w.stmts(c.Always.Stmts)
		}
	case *syntax.FuncDecl:
		w.stmt(c.Body)
	case *syntax.TimeClause:
		w.stmt(c.Stmt)
	case *syntax.CoprocClause:
		w.stmt(c.Stmt)
	case *syntax.TestClause:
		w.substs(cmd)
	case *syntax.ArithmCmd:
		w.substs(cmd)
	case *syntax.DeclClause:
		w.substs(cmd)
	case *syntax.LetClause:
		w.substs(cmd)
	case *syntax.TestDecl:
		w.substs(cmd)
	}
}

func (w *readWalker) ifClause(c *syntax.IfClause) {
	for c != nil {
		w.stmts(c.Cond)
		w.stmts(c.Then)
		c = c.Else
	}
}

func (w *readWalker) substs(node syntax.Node) {
	if node == nil {
		return
	}
	syntax.Walk(node, func(n syntax.Node) bool {
		switch c := n.(type) {
		case *syntax.CmdSubst:
			w.stmts(c.Stmts)
			return false
		case *syntax.ProcSubst:
			w.stmts(c.Stmts)
			return false
		}
		return true
	})
}

func (w *readWalker) call(call *syntax.CallExpr) {
	w.substs(call)
	if call == nil || len(call.Args) == 0 {
		return
	}
	args := argsFromWords(call.Args)
	effective, ctx, reasons, lookup := w.engine.unwrapReadArgs(args, w.cwd)
	if len(reasons) > 0 {
		for _, reason := range reasons {
			if reason == "relative-cwd-unknown" || reason == "relative-command-unknown-cwd" {
				w.out.NeedsCwd = true
			}
			w.out.addReason("%s", reason)
		}
		return
	}
	if lookup || len(effective) == 0 {
		return
	}
	w.engine.collectEffectiveReads(w.out, effective, ctx, w.cwd)
}

// unwrapReadArgs снимает обёртки, сохраняя метаданные статичности исходных аргументов.
func (e *Engine) unwrapReadArgs(args []arg, cwd string) ([]arg, CommandContext, []string, bool) {
	values := make([]string, len(args))
	for i, a := range args {
		switch {
		case a.static:
			values[i] = a.value
		case a.raw != "":
			values[i] = a.raw
		default:
			values[i] = a.value
		}
	}
	uw := e.unwrapCommand(values, cwd)
	if len(uw.Reasons) > 0 {
		return nil, uw.Context, uw.Reasons, uw.Lookup
	}
	if uw.Lookup || len(uw.Effective) == 0 {
		return nil, uw.Context, nil, uw.Lookup
	}
	offset := len(args) - len(uw.Effective)
	if offset < 0 || offset > len(args) {
		return nil, uw.Context, []string{"read-path-wrapper"}, false
	}
	return args[offset:], uw.Context, nil, false
}

// collectEffectiveReads извлекает операнды read-команды и проверяет пути на статичность/cwd.
func (e *Engine) collectEffectiveReads(out *ReadAnalysis, effective []arg, ctx CommandContext, cwd string) {
	if len(effective) == 0 {
		return
	}
	res := e.matchArgs(effective)
	if res.Class != Read {
		return
	}
	operands, readPaths := e.readOperandsForArgs(res.Rule, effective)
	if ctx.Chroot != "" {
		out.addReason("read-path-chroot: %s", ctx.Chroot)
		return
	}
	for _, a := range operands {
		raw := a.value
		if raw == "" {
			raw = a.raw
		}
		if raw == "" || raw == "-" {
			continue
		}
		if !readPaths {
			if looksLikeReadURL(raw) {
				continue
			}
			if a.static && !hasPathExpansion(raw) && !looksLikePathOperand(raw) && !e.sensitiveMatch(raw) {
				continue
			}
			if !a.static || hasPathExpansion(raw) || strings.ContainsRune(raw, 0) {
				// Для команд без path_args (find, curl, df, ...) короткий шаблон/URL
				// не является путём чтения; переменные и пути с / остаются fail-closed.
				if !looksLikePathOperand(raw) && !strings.ContainsAny(raw, "$`~") {
					continue
				}
				out.addReason("read-path-dynamic: %s", operandSource(a))
				continue
			}
		}
		if !a.static || hasPathExpansion(raw) || strings.ContainsRune(raw, 0) {
			out.addReason("read-path-dynamic: %s", operandSource(a))
			continue
		}
		if e.stdinSource(path.Clean(raw)) {
			continue
		}
		abs, ok := resolveReadOperand(raw, ctx, cwd)
		if !ok {
			out.NeedsCwd = true
			out.addReason("read-path-unknown-cwd: %s", raw)
			continue
		}
		out.addRead(ReadPath{Path: abs, Raw: raw, User: ctx.User})
	}
}

func (e *Engine) readOperandsForArgs(ruleName string, effective []arg) ([]arg, bool) {
	if rule, ok := e.ruleByName(ruleName); ok && rule.PathArgs != nil {
		return pathArgsFrom(rule, effective[1:]), true
	}
	return genericPathOperands(effective[1:]), false
}

func (e *Engine) sensitiveMatch(raw string) bool {
	_, ok := e.policy.sensitiveRead(raw)
	return ok
}

func looksLikeReadURL(raw string) bool {
	idx := strings.Index(raw, "://")
	return idx > 0 && !strings.ContainsAny(raw[:idx], "/\\")
}

func operandSource(a arg) string {
	if a.raw != "" {
		return a.raw
	}
	if a.value != "" {
		return a.value
	}
	return "<dynamic>"
}

func resolveReadOperand(raw string, ctx CommandContext, cwd string) (string, bool) {
	if strings.HasPrefix(raw, "/") {
		return path.Clean(raw), true
	}
	base := ctx.effectiveCwd(cwd)
	if base == "" || !strings.HasPrefix(base, "/") {
		return "", false
	}
	return path.Clean(path.Join(base, raw)), true
}

// addPath добавляет путь чтения или fail-closed причину, если cwd неизвестен.
func (w *readWalker) addPath(abs, raw, user string, redirect bool, cwd string) {
	if abs == "" || raw == "" || strings.ContainsRune(abs, 0) {
		w.out.addReason("read-path-empty: %s", raw)
		return
	}
	if strings.HasPrefix(abs, "/") {
		w.out.addRead(ReadPath{Path: path.Clean(abs), Raw: raw, User: user, Redirect: redirect})
		return
	}
	if cwd == "" || !strings.HasPrefix(cwd, "/") {
		w.out.NeedsCwd = true
		w.out.addReason("read-path-unknown-cwd: %s", raw)
		return
	}
	w.out.addRead(ReadPath{Path: path.Clean(path.Join(cwd, abs)), Raw: raw, User: user, Redirect: redirect})
}
