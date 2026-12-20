// walk.go: рекурсивный обход AST с контекстом пайпов и stdin.
package gate

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type callContext struct {
	stdinFed   bool
	privileged bool
	depth      int
	cwd        string // абсолютный cwd после обёрток с chdir
	cwdChdir   bool   // обёртка меняла cwd
	cwdUnknown bool   // cwd после chdir относительный/неизвестный
}

type walker struct {
	engine *Engine
	result Result
	seen   bool
}

func (w *walker) merge(next Result) {
	w.seen = true
	if next.Class.rank() > w.result.Class.rank() {
		w.result = next
	} else if w.result.Rule == "" {
		w.result = next
	}
}

func parseFile(command string) (*syntax.File, error) {
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	return parser.Parse(strings.NewReader(command), "")
}

func (w *walker) stmts(stmts []*syntax.Stmt, ctx callContext) {
	for _, stmt := range stmts {
		w.stmt(stmt, ctx)
	}
}

func (w *walker) stmt(stmt *syntax.Stmt, ctx callContext) {
	if stmt == nil {
		return
	}
	if stmt.Background || stmt.Coprocess || stmt.Disown {
		cause := "background"
		if stmt.Coprocess {
			cause = "coproc"
		}
		w.merge(Result{Class: Mutate, Rule: "background", Cause: cause})
	}
	stdinFed := ctx.stdinFed
	for _, redir := range stmt.Redirs {
		if inputRedirect(redir) {
			stdinFed = true
		}
		w.redirect(redir)
		w.substs(redir, ctx)
	}
	if stmt.Cmd == nil {
		return
	}
	next := ctx
	next.stdinFed = stdinFed
	w.command(stmt.Cmd, next)
}

func inputRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.RdrIn, syntax.RdrInOut, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.DplIn:
		return true
	}
	return false
}

func (w *walker) redirect(r *syntax.Redirect) {
	if r == nil || r.Word == nil {
		return
	}
	paths := &w.engine.policy.Paths
	target, static := wordValue(r.Word)
	cause := redirectCause(r)
	if static && paths.isNetworkDevice(target) {
		w.merge(Result{Class: Forbidden, Rule: "forbidden-network-device", Cause: cause})
		return
	}
	if r.Op == syntax.RdrIn || r.Op == syntax.RdrInOut {
		if !static || (static && hasPathExpansion(target)) {
			if r.Op == syntax.RdrIn {
				w.merge(Result{Class: Mutate, Rule: "sensitive-read-dynamic", Cause: cause})
				return
			}
		} else if r.Op == syntax.RdrIn && !strings.HasPrefix(target, "/") && hasDotDot(target) {
			w.merge(Result{Class: Mutate, Rule: "sensitive-read-dynamic", Cause: cause})
			return
		} else if match, ok := w.engine.policy.sensitiveRead(target); ok {
			class := Mutate
			if match.Mode == SensitiveReadModeForbid {
				class = Forbidden
			}
			w.merge(Result{Class: class, Rule: match.Rule, Cause: match.Cause})
			if r.Op == syntax.RdrIn {
				return
			}
		}
	}
	if !writeRedirect(r) {
		return
	}
	if !static {
		w.merge(Result{Class: Mutate, Rule: "redirect-write", Cause: cause})
		return
	}
	if hasDotDot(target) {
		w.merge(Result{Class: Forbidden, Rule: "forbidden-write-dynamic", Cause: cause})
		return
	}
	if paths.isSafeDevice(target) {
		return
	}
	if paths.isNetworkDevice(target) {
		return
	}
	if paths.isBlockDevice(target) {
		w.merge(Result{Class: Forbidden, Rule: "forbidden-write-device", Cause: cause})
		return
	}
	if hasGlobMeta(target) {
		w.merge(Result{Class: Forbidden, Rule: "forbidden-write-dynamic", Cause: cause})
		return
	}
	if rule := paths.protectedWriteRule(target); rule != "" {
		w.merge(Result{Class: Forbidden, Rule: rule, Cause: cause})
		return
	}
	w.merge(Result{Class: Mutate, Rule: "redirect-write", Cause: cause})
}

func writeRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob,
		syntax.RdrInOut, syntax.RdrAll, syntax.RdrAllClob,
		syntax.AppAll, syntax.AppAllClob:
		return true
	case syntax.DplOut:
		if r.N != nil {
			return false
		}
		value, ok := wordValue(r.Word)
		if !ok {
			return true
		}
		return !isFdWord(value)
	}
	return false
}

func (w *walker) command(cmd syntax.Command, ctx callContext) {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		w.classifyCall(c, ctx)
		w.substs(c, ctx)
	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.Pipe, syntax.PipeAll:
			w.stmt(c.X, ctx)
			next := ctx
			next.stdinFed = true
			w.stmt(c.Y, next)
		default:
			w.stmt(c.X, ctx)
			w.stmt(c.Y, ctx)
		}
	case *syntax.IfClause:
		w.ifClause(c, ctx)
	case *syntax.WhileClause:
		w.stmts(c.Cond, ctx)
		w.stmts(c.Do, ctx)
	case *syntax.ForClause:
		if c.Select {
			w.merge(Result{Class: Forbidden, Rule: "forbidden-stdin", Cause: "select"})
		}
		w.substs(c.Loop, ctx)
		w.stmts(c.Do, ctx)
	case *syntax.RepeatClause:
		w.substs(c.Count, ctx)
		w.stmts(c.Do, ctx)
	case *syntax.CaseClause:
		w.substs(c.Word, ctx)
		for _, item := range c.Items {
			for _, pattern := range item.Patterns {
				w.substs(pattern, ctx)
			}
			w.stmts(item.Stmts, ctx)
		}
	case *syntax.Subshell:
		w.stmts(c.Stmts, ctx)
	case *syntax.Block:
		w.stmts(c.Stmts, ctx)
	case *syntax.TryClause:
		if c.Try != nil {
			w.stmts(c.Try.Stmts, ctx)
		}
		if c.Always != nil {
			w.stmts(c.Always.Stmts, ctx)
		}
	case *syntax.FuncDecl:
		name := ""
		if c.Name != nil {
			name = c.Name.Value
		}
		w.merge(Result{Class: Mutate, Rule: "shell-construct", Cause: normalizeCause("function " + name)})
		w.stmt(c.Body, ctx)
	case *syntax.TimeClause:
		if c.Stmt == nil {
			w.merge(Result{Class: Mutate, Rule: "shell-construct", Cause: "time"})
			return
		}
		w.stmt(c.Stmt, ctx)
	case *syntax.CoprocClause:
		w.merge(Result{Class: Mutate, Rule: "shell-construct", Cause: "coproc"})
		w.substs(c.Name, ctx)
		w.stmt(c.Stmt, ctx)
	case *syntax.TestClause:
		w.merge(Result{Class: Read, Rule: "test"})
		w.substs(cmd, ctx)
	case *syntax.ArithmCmd:
		w.merge(Result{Class: Mutate, Rule: "shell-construct", Cause: "arithmetic"})
		w.substs(cmd, ctx)
	case *syntax.DeclClause:
		w.merge(Result{Class: Forbidden, Rule: "forbidden-shell-builtin", Cause: nodeCause(cmd, "declaration")})
		w.substs(cmd, ctx)
	case *syntax.LetClause:
		w.merge(Result{Class: Forbidden, Rule: "forbidden-shell-builtin", Cause: nodeCause(cmd, "let")})
		w.substs(cmd, ctx)
	case *syntax.TestDecl:
		w.merge(Result{Class: Mutate, Rule: "shell-construct", Cause: "test-declaration"})
		w.substs(cmd, ctx)
	}
}

func (w *walker) ifClause(c *syntax.IfClause, ctx callContext) {
	w.stmts(c.Cond, ctx)
	w.stmts(c.Then, ctx)
	if c.Else != nil {
		w.ifClause(c.Else, ctx)
	}
}

func (w *walker) substs(node syntax.Node, ctx callContext) {
	if node == nil {
		return
	}
	nested := callContext{depth: ctx.depth}
	syntax.Walk(node, func(n syntax.Node) bool {
		switch c := n.(type) {
		case *syntax.CmdSubst:
			w.stmts(c.Stmts, nested)
			return false
		case *syntax.ProcSubst:
			w.stmts(c.Stmts, nested)
			return false
		}
		return true
	})
}

func (w *walker) classifyCall(call *syntax.CallExpr, ctx callContext) {
	if len(call.Args) == 0 {
		res, changed := w.engine.classifyAssigns(call.Assigns, ctx)
		if changed && res.Class == Forbidden {
			w.merge(res)
			return
		}
		w.merge(Result{Class: Mutate, Rule: "assignment", Cause: assignsCause(call.Assigns)})
		return
	}
	if res, changed := w.engine.classifyAssigns(call.Assigns, ctx); changed {
		w.merge(res)
	}
	args := argsFromWords(call.Args)
	w.merge(w.engine.classifyArgs(args, ctx))
}
