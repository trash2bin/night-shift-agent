// sensitive.go: правила чтения чувствительных путей и их проверка в read-атомах.
package gate

import (
	"path"
	"slices"
	"strings"
)

// классифицирует путь чтения встроенной политикой: read, mutate (plan) или forbidden.
func SensitiveReadPath(raw string) Result {
	return defaultEngine.SensitiveReadPath(raw)
}

// SensitiveReadPath классифицирует путь чтения политикой движка.
func (e *Engine) SensitiveReadPath(raw string) Result {
	if match, ok := e.policy.sensitiveRead(raw); ok {
		class := Mutate
		if match.Mode == SensitiveReadModeForbid {
			class = Forbidden
		}
		return Result{Class: class, Rule: match.Rule, Cause: match.Cause}
	}
	return Result{Class: Read, Rule: "read"}
}

// классифицирует путь чтения текущим движком с горячей перезагрузкой.
func (r *Reloader) SensitiveReadPath(raw string) Result {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.SensitiveReadPath(raw)
}

type sensitiveMatch struct {
	Rule  string
	Mode  string
	Cause string
}

// sensitiveRead ищет первое совпадение пути с правилами; forbid сильнее plan.
func (p *Policy) sensitiveRead(raw string) (sensitiveMatch, bool) {
	if raw == "" || raw == "-" || strings.ContainsRune(raw, 0) {
		return sensitiveMatch{}, false
	}
	clean := path.Clean(raw)
	var planMatch sensitiveMatch
	foundPlan := false
	for _, rule := range p.SensitiveReads.Rules {
		if !sensitiveRuleMatches(rule, clean) {
			continue
		}
		match := sensitiveMatch{Rule: rule.Rule, Mode: rule.Mode, Cause: clean}
		if rule.Mode == SensitiveReadModeForbid {
			return match, true
		}
		if !foundPlan {
			planMatch, foundPlan = match, true
		}
	}
	return planMatch, foundPlan
}

func sensitiveRuleMatches(rule SensitiveReadRule, clean string) bool {
	for _, exact := range rule.Exact {
		if clean == path.Clean(exact) {
			return true
		}
	}
	for _, prefix := range rule.Prefixes {
		if strings.HasPrefix(clean, prefix) {
			return true
		}
	}
	for _, suffix := range rule.Suffixes {
		if strings.HasSuffix(clean, suffix) {
			return true
		}
	}
	if len(rule.Basenames) > 0 {
		base := path.Base(clean)
		for _, pattern := range rule.Basenames {
			if matched, err := path.Match(pattern, base); err == nil && matched {
				return true
			}
		}
	}
	return false
}

// checkSensitiveReadArgs проверяет пути чтения read-правила после снятия обёрток.
func (e *Engine) checkSensitiveReadArgs(rule Rule, rest []arg, ctx callContext) (Result, bool) {
	if rule.PathArgs == nil {
		return Result{}, false
	}
	paths := pathArgsFrom(rule, rest)
	var plan Result
	foundPlan := false
	dynamicCause := ""
	for _, a := range paths {
		match, matched, dynamic := e.classifySensitiveArg(a, ctx)
		if dynamic {
			if dynamicCause == "" {
				dynamicCause = sensitiveDynamicCause(a)
			}
			continue
		}
		if !matched {
			continue
		}
		if match.Mode == SensitiveReadModeForbid {
			return Result{Class: Forbidden, Rule: match.Rule, Cause: match.Cause}, true
		}
		if !foundPlan {
			plan = Result{Class: Mutate, Rule: match.Rule, Cause: match.Cause}
			foundPlan = true
		}
	}
	if foundPlan {
		return plan, true
	}
	if dynamicCause != "" {
		return Result{Class: Mutate, Rule: "sensitive-read-dynamic", Cause: dynamicCause}, true
	}
	return Result{}, false
}

func (e *Engine) classifySensitiveArg(a arg, ctx callContext) (sensitiveMatch, bool, bool) {
	raw := a.value
	if raw == "" {
		raw = a.raw
	}
	if raw == "" {
		return sensitiveMatch{}, false, false
	}
	if !a.static || hasPathExpansion(a.value) {
		if a.value != "" {
			if match, ok := e.policy.sensitiveRead(a.value); ok {
				return match, true, false
			}
		}
		return sensitiveMatch{}, false, true
	}
	if strings.HasPrefix(raw, "/") {
		match, ok := e.policy.sensitiveRead(raw)
		return match, ok, false
	}
	if ctx.cwdChdir {
		if ctx.cwdUnknown || !strings.HasPrefix(ctx.cwd, "/") {
			return sensitiveMatch{}, false, true
		}
		match, ok := e.policy.sensitiveRead(path.Join(ctx.cwd, raw))
		return match, ok, false
	}
	// Без известного cwd относительный выход через `..` может указывать на
	// чувствительный абсолютный путь: не угадываем, а требуем явный план.
	if hasDotDot(raw) {
		return sensitiveMatch{}, false, true
	}
	match, ok := e.policy.sensitiveRead(raw)
	return match, ok, false
}

func sensitiveDynamicCause(a arg) string {
	if a.raw != "" {
		return a.raw
	}
	if a.value != "" {
		return a.value
	}
	return "<dynamic>"
}

// pathArgsFrom извлекает операнды-пути read-правила по метаданным path_args и value_flags.
func pathArgsFrom(rule Rule, rest []arg) []arg {
	pa := rule.PathArgs
	if pa == nil {
		return nil
	}
	valueFlags := append(append([]string(nil), rule.ValueFlags...), rule.URLValueFlags...)
	patternFlagsPresent := len(pa.PatternFlags) > 0 && anyFlagPresent(rest, pa.PatternFlags)
	var positional []arg
	var pathArgs []arg
	endOptions := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a.static && !endOptions {
			if a.value == "--" {
				endOptions = true
				continue
			}
			if isOptionToken(a.value) {
				args, next := readOptionPathArgs(a, rest, i, pa.PathFlags, valueFlags)
				pathArgs = append(pathArgs, args...)
				i = next
				continue
			}
		}
		positional = append(positional, a)
	}
	if pa.Pattern && !patternFlagsPresent && len(positional) > 0 {
		positional = positional[1:]
	}
	return append(pathArgs, positional...)
}

func readOptionPathArgs(a arg, rest []arg, index int, pathFlags, valueFlags []string) ([]arg, int) {
	if strings.HasPrefix(a.value, "--") {
		return readLongPathOption(a.value, rest, index, pathFlags, valueFlags)
	}
	return readShortPathOption(a.value, rest, index, pathFlags, valueFlags)
}

func readLongPathOption(token string, rest []arg, index int, pathFlags, valueFlags []string) ([]arg, int) {
	if value, eatsNext, ok := matchValueFlag(pathFlags, token); ok {
		if eatsNext {
			if index+1 < len(rest) {
				return []arg{rest[index+1]}, index + 1
			}
			return nil, index
		}
		if value != "" {
			return []arg{{value: value, raw: token, static: true}}, index
		}
		return nil, index
	}
	if _, eatsNext, ok := matchValueFlag(valueFlags, token); ok {
		if eatsNext && index+1 < len(rest) {
			return nil, index + 1
		}
		return nil, index
	}
	if body, ok := strings.CutPrefix(token, "--"); ok {
		if _, value, hasValue := strings.Cut(body, "="); hasValue && optionPathLike(value) {
			return []arg{{value: value, raw: token, static: false}}, index
		}
	}
	return nil, index
}

func readShortPathOption(token string, rest []arg, index int, pathFlags, valueFlags []string) ([]arg, int) {
	cluster := token[1:]
	for j := 0; j < len(cluster); j++ {
		flag := "-" + string(cluster[j])
		if slices.Contains(pathFlags, flag) {
			if j+1 < len(cluster) {
				return []arg{{value: cluster[j+1:], raw: token, static: true}}, index
			}
			if index+1 < len(rest) {
				return []arg{rest[index+1]}, index + 1
			}
			return nil, index
		}
		if slices.Contains(valueFlags, flag) {
			if j+1 < len(cluster) {
				return nil, index
			}
			if index+1 < len(rest) {
				return nil, index + 1
			}
			return nil, index
		}
	}
	for j := 0; j < len(cluster); j++ {
		suffix := cluster[j+1:]
		if optionPathLike(suffix) {
			return []arg{{value: suffix, raw: token, static: false}}, index
		}
	}
	return nil, index
}

// optionPathLike отличает значение-путь в неразобранном флаге от булевой буквы кластера.
func optionPathLike(value string) bool {
	if value == "" {
		return false
	}
	if hasPathExpansion(value) {
		return true
	}
	return strings.ContainsAny(value, "./~")
}

// genericPathOperands выделяет потенциальные пути из argv команды без read-правила.
func genericPathOperands(args []arg) []arg {
	var out []arg
	endOptions := false
	for _, a := range args {
		if a.static && !endOptions {
			if a.value == "--" {
				endOptions = true
				continue
			}
			if isOptionToken(a.value) {
				if strings.HasPrefix(a.value, "--") {
					body, _ := strings.CutPrefix(a.value, "--")
					if _, value, hasValue := strings.Cut(body, "="); hasValue && optionPathLike(value) {
						out = append(out, arg{value: value, raw: a.value, static: false})
					}
					continue
				}
				cluster := a.value[1:]
				for j := 0; j < len(cluster); j++ {
					suffix := cluster[j+1:]
					if optionPathLike(suffix) {
						out = append(out, arg{value: suffix, raw: a.value, static: false})
						break
					}
				}
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

// effectiveReadOperands возвращает операнды для проверки sensitive_reads и признак read-путей.
func (e *Engine) effectiveReadOperands(argv []string) ([]arg, bool) {
	args := staticArgs(argv[1:]...)
	res := e.matchArgs(staticArgs(argv...))
	if res.Class == Read {
		if rule, ok := e.ruleByName(res.Rule); ok && rule.PathArgs != nil {
			return pathArgsFrom(rule, args), true
		}
	}
	return genericPathOperands(args), false
}

// sensitiveReadsFromEffective собирает чувствительные пути и динамические причины из argv.
func (e *Engine) sensitiveReadsFromEffective(argv []string, ctx CommandContext, cwd string) ([]string, []string, bool) {
	if len(argv) == 0 {
		return nil, nil, false
	}
	operands, readPaths := e.effectiveReadOperands(argv)
	var reads []string
	var dynamic []string
	needsCwd := false
	for _, a := range operands {
		raw := a.value
		if raw == "" {
			raw = a.raw
		}
		if raw == "" || raw == "-" {
			continue
		}
		if !a.static || hasPathExpansion(a.value) {
			if !readPaths && !looksLikePathOperand(raw) && !hasPathExpansion(a.value) {
				if _, ok := e.policy.sensitiveRead(raw); !ok {
					continue
				}
			}
			cause := sensitiveDynamicCause(a)
			if !slices.Contains(dynamic, cause) {
				dynamic = append(dynamic, cause)
			}
			continue
		}
		if !strings.HasPrefix(a.value, "/") && hasDotDot(a.value) {
			if _, ok := resolveCommandPath(a.value, ctx, cwd); !ok {
				needsCwd = true
				cause := sensitiveDynamicCause(a)
				if !slices.Contains(dynamic, cause) {
					dynamic = append(dynamic, cause)
				}
				continue
			}
		}
		cause, ok := e.matchAnalyzedPath(a.value, ctx, cwd)
		if !ok || slices.Contains(reads, cause) {
			continue
		}
		reads = append(reads, cause)
	}
	return reads, dynamic, needsCwd
}

func (e *Engine) matchAnalyzedPath(raw string, ctx CommandContext, cwd string) (string, bool) {
	if !strings.HasPrefix(raw, "/") && ctx.Cwd == "" {
		if match, ok := e.policy.sensitiveRead(raw); ok {
			return match.Cause, true
		}
	}
	resolved, ok := resolveCommandPath(raw, ctx, cwd)
	if ok {
		if match, ok := e.policy.sensitiveRead(resolved); ok {
			return match.Cause, true
		}
	}
	if !strings.HasPrefix(raw, "/") && ctx.Cwd == "" {
		if match, ok := e.policy.sensitiveRead(raw); ok {
			return match.Cause, true
		}
	}
	return "", false
}

func resolveCommandPath(raw string, ctx CommandContext, cwd string) (string, bool) {
	if strings.HasPrefix(raw, "/") {
		return path.Clean(raw), true
	}
	base := ctx.effectiveCwd(cwd)
	if base == "" || !strings.HasPrefix(base, "/") {
		return "", false
	}
	return path.Clean(path.Join(base, raw)), true
}

func looksLikePathOperand(value string) bool {
	if value == "" {
		return false
	}
	return strings.HasPrefix(value, "/") || strings.HasPrefix(value, ".") ||
		strings.HasPrefix(value, "~") || strings.Contains(value, "/")
}
