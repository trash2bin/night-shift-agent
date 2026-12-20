// wrappers.go: снятие обёрток и присваивания окружения по JSON-политике.
package gate

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var (
	envNameRE        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	niceAdjustmentRE = regexp.MustCompile(`^[+-][0-9]+$`)
)

func isEnvName(name string) bool {
	return envNameRE.MatchString(name)
}

func isNiceAdjustment(value string) bool {
	return niceAdjustmentRE.MatchString(value)
}

func (e *Engine) isUnsafeEnvVar(name string) bool {
	return slices.Contains(e.policy.Env.UnsafeVars, name)
}

func (e *Engine) isSafeEnvVar(name string) bool {
	if slices.Contains(e.policy.Env.SafeVars, name) {
		return true
	}
	return slices.ContainsFunc(e.policy.Env.SafePrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

func (e *Engine) classifyAssigns(assigns []*syntax.Assign, _ callContext) (Result, bool) {
	changed := false
	for _, assign := range assigns {
		name := ""
		if assign != nil && assign.Name != nil {
			name = assign.Name.Value
		}
		cause := causeForAssign(assign)
		if e.isUnsafeEnvVar(name) {
			return Result{Class: Forbidden, Rule: "forbidden-env-assignment", Cause: cause}, true
		}
		if name == "" || !e.isSafeEnvVar(name) {
			changed = true
		}
	}
	if changed {
		return Result{Class: Mutate, Rule: "assignment", Cause: assignsCause(assigns)}, true
	}
	return Result{}, false
}

func mergeResult(a, b Result) Result {
	if a.Rule == "" {
		return b
	}
	if b.Rule == "" {
		return a
	}
	if b.Class.rank() > a.Class.rank() {
		return b
	}
	if a.Cause == "" && a.Class == b.Class {
		a.Cause = b.Cause
	}
	return a
}

func pathPenalty(res Result, penalize bool) Result {
	if penalize && res.Class.rank() < Mutate.rank() {
		return Result{Class: Mutate, Rule: "wrapper-path"}
	}
	return res
}

func (e *Engine) classifyArgs(args []arg, ctx callContext) (res Result) {
	defer func() { res = finalizeResult(res, args) }()
	if ctx.depth > e.policy.Wrappers.MaxDepth {
		return Result{Class: Forbidden, Rule: "wrapper-depth"}
	}
	if len(args) == 0 {
		return Result{Class: Mutate, Rule: "assignment", Cause: "assignment"}
	}
	if !args[0].static || args[0].value == "" {
		return Result{Class: Forbidden, Rule: "unprovable-dynamic-command"}
	}
	first := args[0].value
	base := path.Base(first)
	next := ctx
	next.depth = ctx.depth + 1
	if res, ok := e.checkPSQL(base); ok {
		return res
	}

	if res, ok := e.matchForbidden(args); ok {
		return res
	}
	if res, ok := e.classifyWrapper(first, base, args[1:], next); ok {
		return res
	}
	if slices.Contains(e.policy.Unprovable.Shells, base) {
		return e.classifyShell(first, base, args[1:], next)
	}
	if res, ok := e.checkUnprovable(base, args); ok {
		return res
	}
	if res, ok := e.checkPermanent(base, args); ok {
		return res
	}
	if first == base && base == "printf" && anyFlagPresent(args[1:], []string{"-v"}) {
		return Result{Class: Forbidden, Rule: "forbidden-shell-builtin"}
	}
	res = e.matchArgs(args)
	if res.Class == Read {
		rule, _ := e.ruleByName(res.Rule)
		if sensitive, changed := e.checkSensitiveReadArgs(rule, args[1:], ctx); changed {
			return sensitive
		}
		if reader, ok := e.stdinReader(base); ok {
			if !e.stdinHasInput(reader, args, rule, ctx.stdinFed) {
				return Result{Class: Forbidden, Rule: "forbidden-stdin"}
			}
		}
	}
	return res
}

func (e *Engine) ruleByName(name string) (Rule, bool) {
	for _, rule := range e.rules {
		if rule.Name == name {
			return rule, true
		}
	}
	return Rule{}, false
}

func (e *Engine) classifyWrapper(first, base string, rest []arg, ctx callContext) (Result, bool) {
	penalize := first != base
	wrappers := &e.policy.Wrappers
	switch base {
	case wrappers.Sudo.Command:
		return pathPenalty(e.classifySudo(rest, ctx), penalize), true
	case wrappers.Env.Command:
		return pathPenalty(e.classifyEnv(rest, ctx), penalize), true
	case wrappers.Nice.Command:
		return pathPenalty(e.classifyNice(rest, ctx), penalize), true
	case wrappers.Timeout.Command:
		return pathPenalty(e.classifyTimeout(rest, ctx), penalize), true
	case wrappers.Command.Command:
		return pathPenalty(e.classifyCommandBuiltin(rest, ctx), penalize), true
	case wrappers.Exec.Command:
		return pathPenalty(e.classifyExec(rest, ctx), penalize), true
	case wrappers.Builtin.Command:
		return pathPenalty(e.classifyBuiltin(rest, ctx), penalize), true
	case wrappers.Busybox.Command:
		return pathPenalty(e.classifyBusybox(rest, ctx), penalize), true
	case wrappers.Nohup.Command:
		return pathPenalty(e.classifySimpleWrapper("nohup", wrappers.Nohup, rest, ctx), penalize), true
	case wrappers.Setsid.Command:
		return pathPenalty(e.classifySimpleWrapper("setsid", wrappers.Setsid, rest, ctx), penalize), true
	case wrappers.Stdbuf.Command:
		return pathPenalty(e.classifySimpleWrapper("stdbuf", wrappers.Stdbuf, rest, ctx), penalize), true
	case wrappers.Ionice.Command:
		return pathPenalty(e.classifySimpleWrapper("ionice", wrappers.Ionice, rest, ctx), penalize), true
	case wrappers.Time.Command:
		return pathPenalty(e.classifySimpleWrapper("time", wrappers.Time, rest, ctx), penalize), true
	}
	return Result{}, false
}

func (e *Engine) classifySimpleWrapper(
	name string,
	spec OptionPolicy,
	rest []arg,
	ctx callContext,
) Result {
	index, actions, errKind := scanOptions(rest, spec)
	if errKind != "" {
		return wrapperError(name, errKind)
	}
	if len(actions) != 0 {
		return Result{Class: Forbidden, Rule: "wrapper-" + name + "-flag"}
	}
	if index >= len(rest) {
		return Result{Class: Forbidden, Rule: "wrapper-" + name + "-no-command"}
	}
	return e.classifyArgs(rest[index:], ctx)
}

func wrapperError(prefix, kind string) Result {
	return Result{Class: Forbidden, Rule: "wrapper-" + prefix + "-" + kind}
}

func lookupPolicyFlag(spec OptionPolicy, flag string) (kind, action string) {
	if slices.Contains(spec.ValueFlags, flag) {
		return "value", ""
	}
	if slices.Contains(spec.OptionalValueFlags, flag) {
		return "optional", ""
	}
	if slices.Contains(spec.BoolFlags, flag) {
		return "bool", ""
	}
	for _, entry := range spec.Actions {
		if slices.Contains(entry.Flags, flag) {
			return "action", entry.Action
		}
	}
	return "", ""
}

func scanOptions(rest []arg, spec OptionPolicy) (int, []string, string) {
	parser := policyOptionParser{rest: rest, spec: spec}
	if errKind := parser.parse(); errKind != "" {
		return 0, nil, errKind
	}
	return parser.index, parser.actions, ""
}

type policyOptionParser struct {
	rest    []arg
	spec    OptionPolicy
	index   int
	actions []string
}

func (p *policyOptionParser) parse() string {
	for p.index < len(p.rest) {
		a := p.rest[p.index]
		if !a.static {
			return "dynamic"
		}
		value := a.value
		if value == "--" {
			p.index++
			return ""
		}
		if p.skipLegacyAdjustment(value) {
			continue
		}
		if value == "-" || !strings.HasPrefix(value, "-") {
			return ""
		}
		var errKind string
		if strings.HasPrefix(value, "--") {
			errKind = p.parseLongFlag(value)
		} else {
			errKind = p.parseShortCluster(value)
		}
		if errKind != "" {
			return errKind
		}
	}
	return ""
}

func (p *policyOptionParser) skipLegacyAdjustment(value string) bool {
	if !p.spec.LegacyAdjustment || !isNiceAdjustment(value) {
		return false
	}
	p.index++
	return true
}

// Длинные флаги ищутся точно (без префикса); имя отделяется только по '='.
func (p *policyOptionParser) parseLongFlag(value string) string {
	name, _, hasValue := strings.Cut(value[2:], "=")
	flag := "--" + name
	kind, action := lookupPolicyFlag(p.spec, flag)
	switch kind {
	case "value":
		return p.consumeLongValue(hasValue)
	case "optional":
		p.index++
		return ""
	case "bool":
		if hasValue {
			return "flag"
		}
		p.index++
		return ""
	case "action":
		if hasValue {
			return "flag"
		}
		p.actions = append(p.actions, action)
		p.index++
		return ""
	default:
		return "flag"
	}
}

func (p *policyOptionParser) consumeLongValue(hasValue bool) string {
	if hasValue {
		p.index++
		return ""
	}
	if p.index+1 >= len(p.rest) || !p.rest[p.index+1].static {
		return "value"
	}
	p.index += 2
	return ""
}

func (p *policyOptionParser) parseShortCluster(value string) string {
	consumedNext, errKind := p.parseShortClusterFlags(value[1:])
	if errKind != "" {
		return errKind
	}
	if consumedNext {
		p.index += 2
	} else {
		p.index++
	}
	return ""
}

func (p *policyOptionParser) parseShortClusterFlags(cluster string) (bool, string) {
	consumedNext := false
	for j := 0; j < len(cluster); {
		flag := "-" + string(cluster[j])
		kind, action := lookupPolicyFlag(p.spec, flag)
		switch kind {
		case "value":
			if j+1 < len(cluster) {
				j = len(cluster)
				continue
			}
			if p.index+1 >= len(p.rest) || !p.rest[p.index+1].static {
				return false, "value"
			}
			consumedNext = true
			j = len(cluster)
		case "optional":
			_, width := shortOptionalValue(cluster, j)
			j += width
		case "bool":
			j++
		case "action":
			p.actions = append(p.actions, action)
			j++
		default:
			return false, "flag"
		}
	}
	return consumedNext, ""
}

func assignmentToken(token string) (string, bool) {
	if !strings.Contains(token, "=") {
		return "", false
	}
	name, _, _ := strings.Cut(token, "=")
	if !isEnvName(name) {
		return "", false
	}
	return name, true
}

func (e *Engine) assignmentEffect(name, token string) (Result, bool) {
	if e.isUnsafeEnvVar(name) {
		return Result{Class: Forbidden, Rule: "forbidden-env-assignment", Cause: token}, true
	}
	if !e.isSafeEnvVar(name) {
		return Result{Class: Mutate, Rule: "assignment", Cause: token}, true
	}
	return Result{}, false
}

func (e *Engine) classifySudo(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Sudo)
	if errKind != "" {
		return wrapperError("sudo", errKind)
	}
	next := ctx
	if reason := applyClassifyChdir(&next, classifyWrapperFlags(rest[:index], e.policy.Wrappers.Sudo), "-D", "--chdir"); reason != "" {
		return Result{Class: Forbidden, Rule: "wrapper-sudo-" + reason}
	}
	var side Result
	for _, action := range actions {
		switch action {
		case "interactive":
			return Result{Class: Forbidden, Rule: "wrapper-sudo-interactive"}
		case "edit":
			return Result{Class: Forbidden, Rule: "wrapper-sudo-edit"}
		case "background":
			side = mergeResult(side, Result{Class: Mutate, Rule: "wrapper-sudo-background"})
		default:
			return Result{Class: Forbidden, Rule: "wrapper-sudo-flag"}
		}
	}
	for index < len(rest) {
		a := rest[index]
		if !a.static {
			return Result{Class: Forbidden, Rule: "wrapper-sudo-dynamic"}
		}
		name, ok := assignmentToken(a.value)
		if !ok {
			break
		}
		if effect, changed := e.assignmentEffect(name, a.value); changed {
			if effect.Class == Forbidden {
				return effect
			}
			side = mergeResult(side, effect)
		}
		index++
	}
	return e.finishSudo(rest[index:], side, next)
}

func (e *Engine) finishSudo(inner []arg, side Result, ctx callContext) Result {
	if len(inner) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-sudo-no-command"}
	}
	next := ctx
	next.privileged = true
	return mergeResult(e.classifyArgs(inner, next), side)
}

// classifyWrapperFlags повторно разбирает уже проверенные опции обёртки в значения флагов.
func classifyWrapperFlags(rest []arg, spec OptionPolicy) []wrapperFlag {
	values := make([]string, 0, len(rest))
	for _, a := range rest {
		values = append(values, a.value)
	}
	_, flags, _, _ := scanWrapperArgs(values, spec)
	return flags
}

// applyClassifyChdir переносит эффективный cwd обёртки в контекст классификации.
func applyClassifyChdir(ctx *callContext, flags []wrapperFlag, names ...string) string {
	value, ok := wrapperFlagValue(flags, names...)
	if !ok {
		return ""
	}
	if value == "" {
		return "chdir-empty"
	}
	if strings.HasPrefix(value, "/") {
		ctx.cwd = path.Clean(value)
		ctx.cwdChdir = true
		ctx.cwdUnknown = false
		return ""
	}
	if ctx.cwdChdir && !ctx.cwdUnknown && strings.HasPrefix(ctx.cwd, "/") {
		ctx.cwd = path.Clean(path.Join(ctx.cwd, value))
		return ""
	}
	ctx.cwd = ""
	ctx.cwdChdir = true
	ctx.cwdUnknown = true
	return ""
}

func (e *Engine) classifyEnv(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Env)
	if errKind != "" {
		return wrapperError("env", errKind)
	}
	next := ctx
	if reason := applyClassifyChdir(&next, classifyWrapperFlags(rest[:index], e.policy.Wrappers.Env), "-C", "--chdir"); reason != "" {
		return Result{Class: Forbidden, Rule: "wrapper-env-" + reason}
	}
	var side Result
	for _, action := range actions {
		switch action {
		case "split":
			return Result{Class: Forbidden, Rule: "wrapper-env-split"}
		default:
			return Result{Class: Forbidden, Rule: "wrapper-env-flag"}
		}
	}
	for index < len(rest) {
		a := rest[index]
		if !a.static {
			return Result{Class: Forbidden, Rule: "wrapper-env-dynamic"}
		}
		name, ok := assignmentToken(a.value)
		if !ok {
			break
		}
		if effect, changed := e.assignmentEffect(name, a.value); changed {
			if effect.Class == Forbidden {
				return effect
			}
			side = mergeResult(side, effect)
		}
		index++
	}
	if index >= len(rest) {
		return Result{Class: Forbidden, Rule: "wrapper-env-no-command"}
	}
	return mergeResult(e.classifyArgs(rest[index:], next), side)
}

func (e *Engine) classifyNice(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Nice)
	if errKind != "" {
		return wrapperError("nice", errKind)
	}
	if len(actions) != 0 {
		return Result{Class: Forbidden, Rule: "wrapper-nice-flag"}
	}
	if index >= len(rest) {
		return Result{Class: Forbidden, Rule: "wrapper-nice-no-command"}
	}
	return e.classifyArgs(rest[index:], ctx)
}

func (e *Engine) classifyTimeout(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Timeout)
	if errKind != "" {
		return wrapperError("timeout", errKind)
	}
	if len(actions) != 0 {
		return Result{Class: Forbidden, Rule: "wrapper-timeout-flag"}
	}
	if index >= len(rest) {
		return Result{Class: Forbidden, Rule: "wrapper-timeout-duration"}
	}
	duration := rest[index]
	if !duration.static || duration.value == "" {
		return Result{Class: Forbidden, Rule: "wrapper-timeout-duration"}
	}
	inner := rest[index+1:]
	if len(inner) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-timeout-no-command"}
	}
	if !inner[0].static {
		return Result{Class: Forbidden, Rule: "wrapper-timeout-dynamic"}
	}
	return e.classifyArgs(inner, ctx)
}

func (e *Engine) classifyCommandBuiltin(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Command)
	if errKind != "" {
		return wrapperError("command", errKind)
	}
	if slices.Contains(actions, "lookup") {
		return Result{Class: Read, Rule: "wrapper-command-lookup"}
	}
	if len(actions) != 0 {
		return Result{Class: Forbidden, Rule: "wrapper-command-flag"}
	}
	inner := rest[index:]
	if len(inner) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-command-no-command"}
	}
	return e.classifyArgs(inner, ctx)
}

func (e *Engine) classifyExec(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Exec)
	if errKind != "" {
		return wrapperError("exec", errKind)
	}
	var side Result
	for _, action := range actions {
		if action != "mutate" {
			return Result{Class: Forbidden, Rule: "wrapper-exec-flag"}
		}
		side = mergeResult(side, Result{Class: Mutate, Rule: "wrapper-exec-flag"})
	}
	inner := rest[index:]
	if len(inner) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-exec-no-command"}
	}
	return mergeResult(e.classifyArgs(inner, ctx), side)
}

func (e *Engine) classifyBuiltin(rest []arg, ctx callContext) Result {
	index, actions, errKind := scanOptions(rest, e.policy.Wrappers.Builtin)
	if errKind != "" {
		return wrapperError("builtin", errKind)
	}
	if len(actions) != 0 {
		return Result{Class: Forbidden, Rule: "wrapper-builtin-flag"}
	}
	inner := rest[index:]
	if len(inner) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-builtin-no-command"}
	}
	return e.classifyArgs(inner, ctx)
}

func (e *Engine) classifyBusybox(rest []arg, ctx callContext) Result {
	if len(rest) == 0 {
		return Result{Class: Forbidden, Rule: "wrapper-busybox-no-command"}
	}
	if !rest[0].static {
		return Result{Class: Forbidden, Rule: "wrapper-busybox-dynamic"}
	}
	if strings.HasPrefix(rest[0].value, "-") {
		return Result{Class: Forbidden, Rule: "wrapper-busybox-flag"}
	}
	return e.classifyArgs(rest, ctx)
}

// IsScriptCommand сообщает, что argv запускает оболочку или интерпретатор из политики.
// Планировщик не допускает такие command-действия: код на target идёт только через script.
func (e *Engine) IsScriptCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := path.Base(argv[0])
	unprovable := &e.policy.Unprovable
	return slices.Contains(unprovable.Shells, base) ||
		slices.Contains(unprovable.Interpreters, base) ||
		slices.ContainsFunc(unprovable.LoaderPrefixes, func(prefix string) bool {
			return strings.HasPrefix(base, prefix)
		}) ||
		slices.ContainsFunc(unprovable.InterpreterPrefixes, func(prefix string) bool {
			return strings.HasPrefix(base, prefix)
		})
}

// EffectiveArgv снимает ведущие обёртки и присваивания окружения по текущей политике и
// возвращает эффективный argv для планировщика (теги риска, предусловия). Второе значение
// false, если обёртка разобрана не до конца: вызывающий остаётся на исходном argv.
func (e *Engine) EffectiveArgv(argv []string) ([]string, bool) {
	args := make([]arg, len(argv))
	for i, value := range argv {
		args[i] = arg{static: true, value: value}
	}
	stripped, ok := e.stripWrappers(args, 0)
	if !ok {
		return nil, false
	}
	out := make([]string, len(stripped))
	for i, item := range stripped {
		out[i] = item.value
	}
	return out, true
}

func (e *Engine) stripWrappers(args []arg, depth int) ([]arg, bool) {
	wrappers := &e.policy.Wrappers
	if depth > wrappers.MaxDepth || len(args) == 0 {
		return nil, false
	}
	if !args[0].static || args[0].value == "" {
		return nil, false
	}
	var spec *OptionPolicy
	skipDuration := false
	switch path.Base(args[0].value) {
	case wrappers.Sudo.Command:
		spec = &wrappers.Sudo
	case wrappers.Env.Command:
		spec = &wrappers.Env
	case wrappers.Nice.Command:
		spec = &wrappers.Nice
	case wrappers.Timeout.Command:
		spec = &wrappers.Timeout
		skipDuration = true
	case wrappers.Command.Command:
		spec = &wrappers.Command
	case wrappers.Exec.Command:
		spec = &wrappers.Exec
	case wrappers.Builtin.Command:
		spec = &wrappers.Builtin
	case wrappers.Busybox.Command:
		spec = &wrappers.Busybox
	case wrappers.Nohup.Command:
		spec = &wrappers.Nohup
	case wrappers.Setsid.Command:
		spec = &wrappers.Setsid
	case wrappers.Stdbuf.Command:
		spec = &wrappers.Stdbuf
	case wrappers.Ionice.Command:
		spec = &wrappers.Ionice
	case wrappers.Time.Command:
		spec = &wrappers.Time
	default:
		return args, true
	}
	index, _, errKind := scanOptions(args[1:], *spec)
	if errKind != "" {
		return nil, false
	}
	rest := args[1+index:]
	if skipDuration {
		if len(rest) == 0 || !rest[0].static || rest[0].value == "" {
			return nil, false
		}
		rest = rest[1:]
	}
	for len(rest) > 0 {
		if !rest[0].static {
			return nil, false
		}
		name, ok := assignmentToken(rest[0].value)
		if !ok {
			break
		}
		if e.isUnsafeEnvVar(name) {
			return nil, false
		}
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return nil, false
	}
	return e.stripWrappers(rest, depth+1)
}
