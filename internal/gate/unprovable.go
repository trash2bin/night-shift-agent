// unprovable.go: недоказуемые конструкции по JSON-политике.
package gate

import (
	"slices"
	"strings"
)

func (e *Engine) classifyShell(first, base string, rest []arg, ctx callContext) Result {
	penalty := first != base
	if ctx.privileged {
		return Result{Class: Forbidden, Rule: "wrapper-sudo-shell"}
	}
	if len(rest) == 0 {
		return Result{Class: Forbidden, Rule: "unprovable-shell-script"}
	}
	if !rest[0].static || rest[0].value != "-c" {
		if rest[0].static && strings.HasPrefix(rest[0].value, "-") {
			return pathPenalty(Result{Class: Forbidden, Rule: "unprovable-shell-flags"}, penalty)
		}
		return pathPenalty(Result{Class: Forbidden, Rule: "unprovable-shell-script"}, penalty)
	}
	if len(rest) < 2 || !rest[1].static {
		return pathPenalty(Result{Class: Forbidden, Rule: "unprovable-shell-body"}, penalty)
	}
	res := e.classifyCommand(rest[1].value, ctx)
	return pathPenalty(res, penalty)
}

func (e *Engine) checkUnprovable(base string, args []arg) (Result, bool) {
	unprovable := &e.policy.Unprovable
	first := args[0].value
	if strings.HasPrefix(first, "./") || strings.HasPrefix(first, "../") ||
		slices.ContainsFunc(unprovable.ScriptExtensions, func(ext string) bool {
			return strings.HasSuffix(base, ext)
		}) {
		return Result{Class: Forbidden, Rule: "unprovable-script"}, true
	}
	if rule, ok := unprovable.Commands[base]; ok {
		return Result{Class: Forbidden, Rule: rule}, true
	}
	if slices.ContainsFunc(unprovable.LoaderPrefixes, func(prefix string) bool {
		return strings.HasPrefix(base, prefix)
	}) {
		return Result{Class: Forbidden, Rule: "unprovable-loader"}, true
	}
	if slices.Contains(unprovable.Interpreters, base) ||
		slices.ContainsFunc(unprovable.InterpreterPrefixes, func(prefix string) bool {
			return strings.HasPrefix(base, prefix)
		}) {
		return Result{Class: Forbidden, Rule: "unprovable-interpreter"}, true
	}
	switch base {
	case unprovable.HashCommand:
		if anyFlagPresent(args[1:], unprovable.HashPathFlags) {
			return Result{Class: Forbidden, Rule: "unprovable-hash"}, true
		}
	case unprovable.FindCommand:
		return checkFindUnprovable(unprovable, args[1:])
	case unprovable.IPCommand:
		return checkIPUnprovable(unprovable, args[1:])
	case unprovable.NginxCommand:
		return checkNginxUnprovable(unprovable, args[1:])
	case unprovable.FlockCommand:
		if anyFlagPresent(args[1:], unprovable.FlockFlags) {
			return Result{Class: Forbidden, Rule: "unprovable-flock"}, true
		}
	case unprovable.OpenSSLCommand:
		if anyFlagPresent(args[1:], unprovable.OpenSSLModuleFlags) {
			return Result{Class: Forbidden, Rule: "unprovable-openssl-module"}, true
		}
	}
	return Result{}, false
}

func checkFindUnprovable(p *UnprovablePolicy, args []arg) (Result, bool) {
	for _, a := range args {
		if !a.static || slices.Contains(p.FindFlags, a.value) {
			return Result{Class: Forbidden, Rule: "unprovable-find"}, true
		}
	}
	return Result{}, false
}

func checkIPUnprovable(p *UnprovablePolicy, args []arg) (Result, bool) {
	nextNetns := 0
	for _, a := range args {
		if !a.static {
			continue
		}
		if slices.Contains(p.IPBatchFlags, a.value) {
			return Result{Class: Forbidden, Rule: "unprovable-ip"}, true
		}
		if nextNetns < len(p.IPNetnsExec) && a.value == p.IPNetnsExec[nextNetns] {
			nextNetns++
			if nextNetns == len(p.IPNetnsExec) {
				return Result{Class: Forbidden, Rule: "unprovable-ip"}, true
			}
		}
	}
	return Result{}, false
}

func checkNginxUnprovable(p *UnprovablePolicy, args []arg) (Result, bool) {
	for _, a := range args {
		if !a.static {
			return Result{Class: Forbidden, Rule: "unprovable-nginx-config"}, true
		}
		if _, _, ok := matchValueFlag(p.NginxConfigFlags, a.value); ok {
			return Result{Class: Forbidden, Rule: "unprovable-nginx-config"}, true
		}
	}
	return Result{}, false
}
