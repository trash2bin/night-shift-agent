// forbidden.go: постоянный запретный набор и команды следования по JSON-политике.
package gate

import (
	"slices"
	"strings"
)

func (e *Engine) checkPermanent(base string, args []arg) (Result, bool) {
	if rule, ok := e.checkInteractive(base, args[1:]); ok {
		return Result{Class: Forbidden, Rule: rule}, true
	}
	if rule, ok := e.checkSystemControl(base, args[1:]); ok {
		return Result{Class: Forbidden, Rule: rule}, true
	}
	if res, ok := e.checkProtectedWrites(base, args[1:]); ok {
		return res, true
	}
	if base == e.policy.Unprovable.FindCommand {
		if res, ok := e.checkFindWrites(args[1:]); ok {
			return res, true
		}
	}
	curl := e.policy.Commands.CurlEgress
	if base == curl.Command && anyFlagPresent(args[1:], curl.Flags) {
		return Result{Class: Forbidden, Rule: curl.Rule}, true
	}
	for _, group := range e.policy.Commands.Named {
		if slices.Contains(group.Names, base) || e.policy.hasCommandPrefix(base, group.Prefixes) {
			return Result{Class: Forbidden, Rule: group.Rule}, true
		}
	}
	if rule, ok := e.checkFirewall(base, args[1:]); ok {
		return Result{Class: Forbidden, Rule: rule}, true
	}
	return Result{}, false
}

func (e *Engine) checkInteractive(base string, rest []arg) (string, bool) {
	interactive := &e.policy.Interactive
	for _, rule := range interactive.FlagTriggers {
		if base == rule.Command && anyFlagPresent(rest, rule.Flags) {
			return rule.Rule, true
		}
	}
	for _, rule := range interactive.Always {
		if base == rule.Command {
			return rule.Rule, true
		}
	}
	for _, rule := range interactive.ForbidWithoutFlags {
		if base == rule.Command && !anyFlagPresent(rest, rule.Flags) {
			return rule.Rule, true
		}
	}
	return "", false
}

func (e *Engine) checkSystemControl(base string, rest []arg) (string, bool) {
	ssh := &e.policy.SSH
	switch {
	case base == ssh.SystemctlCommand:
		return e.checkSystemctl(rest)
	case base == ssh.ServiceCommand:
		return e.checkService(rest)
	case slices.Contains(ssh.KillCommands, base):
		for _, a := range rest {
			if !a.static {
				continue
			}
			if e.isSSHUnit(a.value) || containsAnyFold(a.value, ssh.KillContains) {
				return ssh.Rule, true
			}
		}
	case slices.Contains(ssh.KillAllCommands, base):
		return ssh.Rule, true
	}
	return "", false
}

func (e *Engine) checkSystemctl(rest []arg) (string, bool) {
	ssh := &e.policy.SSH
	action := ""
	units := make([]arg, 0, len(rest))
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.static {
			if action == "" {
				continue
			}
			units = append(units, a)
			continue
		}
		value := a.value
		if strings.HasPrefix(value, "-") && value != "-" {
			if _, eatsNext, ok := matchValueFlag(ssh.SystemctlValueFlags, value); ok && eatsNext {
				i++
			}
			continue
		}
		if action == "" {
			action = value
			if ssh.HelpAction != "" && action == ssh.HelpAction {
				return ssh.HelpRule, true
			}
			continue
		}
		units = append(units, a)
	}
	if !slices.Contains(ssh.SystemctlActions, action) {
		return "", false
	}
	for _, unit := range units {
		if !unit.static || e.isSSHUnit(unit.value) {
			return ssh.Rule, true
		}
	}
	return "", false
}

func (e *Engine) checkService(rest []arg) (string, bool) {
	ssh := &e.policy.SSH
	args := make([]arg, 0, len(rest))
	for _, a := range rest {
		if a.static && strings.HasPrefix(a.value, "-") {
			continue
		}
		args = append(args, a)
	}
	if len(args) < 2 || !slices.Contains(ssh.ServiceActions, args[1].value) {
		return "", false
	}
	if !args[0].static || e.isSSHUnit(args[0].value) {
		return ssh.Rule, true
	}
	return "", false
}

func (e *Engine) isSSHUnit(value string) bool {
	ssh := &e.policy.SSH
	lower := strings.ToLower(value)
	if slices.Contains(ssh.Units, lower) {
		return true
	}
	return slices.ContainsFunc(ssh.UnitPrefixes, func(prefix string) bool {
		return strings.HasPrefix(lower, prefix)
	})
}

func containsAnyFold(value string, needles []string) bool {
	lower := strings.ToLower(value)
	return slices.ContainsFunc(needles, func(needle string) bool {
		return strings.Contains(lower, strings.ToLower(needle))
	})
}

func (e *Engine) checkProtectedWrites(base string, rest []arg) (Result, bool) {
	writes := &e.policy.Writes
	switch {
	case base == writes.RMCommand:
		return e.checkRm(rest)
	case base == writes.TeeCommand:
		return e.checkTee(rest)
	case base == writes.Sed.Command:
		return e.checkSed(writes.Sed, rest)
	case slices.Contains(writes.Permissions.Commands, base):
		return e.checkPermissions(writes.Permissions, rest)
	}
	for _, spec := range writes.CopyLike {
		if base == spec.Command {
			return e.checkCopyLike(spec, rest)
		}
	}
	for _, spec := range writes.SimpleWriters {
		if base == spec.Command {
			return e.checkSimpleWriter(spec, rest)
		}
	}
	return Result{}, false
}

func (e *Engine) checkRm(rest []arg) (Result, bool) {
	paths := &e.policy.Paths
	writes := &e.policy.Writes
	endOptions := false
	for _, a := range rest {
		if !a.static {
			return Result{Class: Forbidden, Rule: "forbidden-rm"}, true
		}
		value := a.value
		if !endOptions {
			if value == "--" {
				endOptions = true
				continue
			}
			if strings.HasPrefix(value, "-") && value != "-" {
				if slices.Contains(writes.RMForbiddenFlags, value) {
					return Result{Class: Forbidden, Rule: "forbidden-rm"}, true
				}
				continue
			}
		}
		if paths.isDangerousRmTarget(value) {
			return Result{Class: Forbidden, Rule: "forbidden-rm"}, true
		}
	}
	return Result{}, false
}

func (e *Engine) checkWritePathArg(a arg) (Result, bool) {
	paths := &e.policy.Paths
	if !a.static || a.value == "" || hasGlobMeta(a.value) || hasDotDot(a.value) {
		return Result{Class: Forbidden, Rule: "forbidden-write-dynamic"}, true
	}
	if paths.isNetworkDevice(a.value) {
		return Result{Class: Forbidden, Rule: "forbidden-network-device"}, true
	}
	if paths.isBlockDevice(a.value) {
		return Result{Class: Forbidden, Rule: "forbidden-write-device"}, true
	}
	if rule := paths.protectedWriteRule(a.value); rule != "" {
		return Result{Class: Forbidden, Rule: rule}, true
	}
	return Result{}, false
}

func (e *Engine) checkFindWrites(rest []arg) (Result, bool) {
	flags := e.policy.Unprovable.FindWriteFlags
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.static || !isFindWriteFlag(a.value, flags) {
			continue
		}
		if i+1 >= len(rest) {
			return Result{}, false
		}
		if res, bad := e.checkWritePathArg(rest[i+1]); bad {
			return res, true
		}
		i++
	}
	return Result{}, false
}

func isFindWriteFlag(value string, flags []string) bool {
	return slices.ContainsFunc(flags, func(flag string) bool {
		return deniedArgMatches(value, flag)
	})
}

func (e *Engine) checkTee(rest []arg) (Result, bool) {
	endOptions := false
	for _, a := range rest {
		if !endOptions && a.static {
			if a.value == "--" {
				endOptions = true
				continue
			}
			if strings.HasPrefix(a.value, "-") && a.value != "-" {
				continue
			}
		}
		if res, bad := e.checkWritePathArg(a); bad {
			return res, true
		}
	}
	return Result{}, false
}

func (e *Engine) checkCopyLike(spec CopyLikePolicy, rest []arg) (Result, bool) {
	checkAll := spec.CheckAll
	var targetDir *arg
	var positional []arg
	endOptions := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !endOptions && a.static {
			value := a.value
			if value == "--" {
				endOptions = true
				continue
			}
			if slices.Contains(spec.DirectoryFlags, value) {
				checkAll = true
				continue
			}
			if strings.HasPrefix(value, "-") && value != "-" {
				if matched, eatsNext, ok := matchValueFlag(spec.TargetDirFlags, value); ok {
					if eatsNext {
						if i+1 >= len(rest) {
							return Result{}, false
						}
						argValue := rest[i+1]
						targetDir = &argValue
						i++
					} else {
						targetDir = &arg{value: matched, static: true}
					}
					continue
				}
				if _, eatsNext, ok := matchValueFlag(spec.ValueFlags, value); ok && eatsNext && i+1 < len(rest) {
					i++
				}
				continue
			}
		}
		positional = append(positional, a)
	}
	if targetDir != nil {
		if res, bad := e.checkWritePathArg(*targetDir); bad {
			return res, true
		}
		if checkAll {
			for _, a := range positional {
				if res, bad := e.checkWritePathArg(a); bad {
					return res, true
				}
			}
		}
		return Result{}, false
	}
	if checkAll {
		for _, a := range positional {
			if res, bad := e.checkWritePathArg(a); bad {
				return res, true
			}
		}
		return Result{}, false
	}
	if len(positional) > 0 {
		return e.checkWritePathArg(positional[len(positional)-1])
	}
	return Result{}, false
}

func (e *Engine) checkSimpleWriter(spec SimpleWriterPolicy, rest []arg) (Result, bool) {
	var files []arg
	endOptions := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !endOptions && a.static {
			value := a.value
			if value == "--" {
				endOptions = true
				continue
			}
			if strings.HasPrefix(value, "-") && value != "-" {
				if _, eatsNext, ok := matchValueFlag(spec.ValueFlags, value); ok && eatsNext && i+1 < len(rest) {
					i++
				}
				continue
			}
		}
		files = append(files, a)
	}
	for _, a := range files {
		if res, bad := e.checkWritePathArg(a); bad {
			return res, true
		}
	}
	return Result{}, false
}

func (e *Engine) checkSed(spec SedPolicy, rest []arg) (Result, bool) {
	if !anyFlagPresent(rest, spec.InPlaceFlags) {
		return Result{}, false
	}
	hasScriptFlag := anyFlagPresent(rest, spec.ScriptFlags)
	var positional []arg
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.static {
			positional = append(positional, a)
			continue
		}
		if strings.HasPrefix(a.value, "-") && a.value != "-" {
			if _, eatsNext, ok := matchValueFlag(spec.ValueFlags, a.value); ok && eatsNext && i+1 < len(rest) {
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	if !hasScriptFlag && len(positional) > 0 {
		positional = positional[1:]
	}
	for _, a := range positional {
		if res, bad := e.checkWritePathArg(a); bad {
			return res, true
		}
	}
	return Result{}, false
}

func (e *Engine) checkPermissions(spec PermissionsPolicy, rest []arg) (Result, bool) {
	paths := &e.policy.Paths
	recursive := anyFlagPresent(rest, spec.RecursiveFlags)
	reference := anyFlagPresent(rest, spec.ValueFlags)
	var positional []arg
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a.static && strings.HasPrefix(a.value, "-") && a.value != "-" {
			if _, eatsNext, ok := matchValueFlag(spec.ValueFlags, a.value); ok && eatsNext && i+1 < len(rest) {
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	targets := positional
	if !reference {
		if len(positional) < 2 {
			return Result{}, false
		}
		targets = positional[1:]
	}
	for _, a := range targets {
		if a.static && (paths.isSystemRootDir(a.value) || hasDotDot(a.value) || (recursive && paths.isSystemPath(a.value))) {
			return Result{Class: Forbidden, Rule: "forbidden-permission-system"}, true
		}
		if res, bad := e.checkWritePathArg(a); bad {
			return res, true
		}
	}
	return Result{}, false
}

func (e *Engine) checkFirewall(base string, rest []arg) (string, bool) {
	firewall := &e.policy.Firewall
	switch {
	case slices.Contains(firewall.IptablesCommands, base):
		if anyFlagPresent(rest, firewall.IptablesFlags) {
			return firewall.Rule, true
		}
	case slices.Contains(firewall.RestoreCommands, base):
		return firewall.Rule, true
	case base == firewall.NftCommand:
		for _, a := range rest {
			if a.static && slices.Contains(firewall.NftWords, a.value) {
				return firewall.Rule, true
			}
		}
	case base == firewall.UfwCommand:
		for _, a := range rest {
			if a.static && strings.HasPrefix(a.value, "-") {
				continue
			}
			if a.static && slices.Contains(firewall.UfwActions, a.value) {
				return firewall.Rule, true
			}
			break
		}
	}
	return "", false
}
