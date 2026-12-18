// override.go: загрузка файла переопределения правил гейта.
package gate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// LoadOverride читает файл gate_rules и возвращает движок с объединёнными правилами.
// Отсутствующий файл означает отсутствие переопределения; ошибка чтения или разбора
// останавливает запуск сервиса. Предупреждения о проигнорированных правилах пишет вызывающий слой.
func LoadOverride(path string) (*Engine, []string, error) {
	if path == "" {
		return defaultEngine, nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return defaultEngine, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read gate rules %s: %w", path, err)
	}
	engine, warnings, err := newEngineForPolicy(defaultPolicy, data, true)
	if err != nil {
		return nil, nil, fmt.Errorf("gate rules %s: %w", path, err)
	}
	return engine, warnings, nil
}

func newEngineForPolicy(policy *Policy, overrideData []byte, overrideExists bool) (*Engine, []string, error) {
	baseRules, err := parseRules(defaultRulesJSON)
	if err != nil {
		return nil, nil, err
	}
	probe := &Engine{policy: policy, rules: baseRules}
	if !overrideExists {
		return &Engine{policy: policy, rules: baseRules}, nil, nil
	}
	rules, err := parseRules(overrideData)
	if err != nil {
		return nil, nil, err
	}
	seen := make(map[string]bool, len(baseRules)+len(rules))
	for _, rule := range baseRules {
		seen[rule.Name] = true
	}
	merged := append([]Rule(nil), baseRules...)
	var warnings []string
	for _, rule := range rules {
		if seen[rule.Name] {
			return nil, nil, fmt.Errorf("rule %q is duplicated", rule.Name)
		}
		seen[rule.Name] = true
		if rule.Class == Read {
			res := probe.classifyArgs(staticArgs(rule.ArgvPrefix...), callContext{})
			if res.Class == Forbidden {
				warnings = append(warnings, fmt.Sprintf("gate override rule %q ignored: %s", rule.Name, res.Rule))
				continue
			}
			if readRuleRestricted(policy, rule) {
				warnings = append(warnings, fmt.Sprintf("gate override rule %q ignored: read rule for restricted command", rule.Name))
				continue
			}
		}
		merged = append(merged, rule)
	}
	return &Engine{policy: policy, rules: merged}, warnings, nil
}

func readRuleRestricted(policy *Policy, rule Rule) bool {
	if len(rule.ArgvPrefix) == 0 {
		return true
	}
	base := path.Base(rule.ArgvPrefix[0])
	if base == policy.SSH.SystemctlCommand {
		return len(rule.ArgvPrefix) < 2 || strings.HasPrefix(rule.ArgvPrefix[1], "-")
	}
	writes := &policy.Writes
	if base == writes.RMCommand || base == writes.TeeCommand || base == writes.Sed.Command ||
		slices.Contains(writes.Permissions.Commands, base) {
		return true
	}
	for _, spec := range writes.CopyLike {
		if base == spec.Command {
			return true
		}
	}
	for _, spec := range writes.SimpleWriters {
		if base == spec.Command {
			return true
		}
	}
	unprovable := &policy.Unprovable
	if _, ok := unprovable.Commands[base]; ok ||
		slices.Contains(unprovable.Shells, base) ||
		slices.Contains(unprovable.Interpreters, base) ||
		slices.ContainsFunc(unprovable.InterpreterPrefixes, func(prefix string) bool {
			return strings.HasPrefix(base, prefix)
		}) {
		return true
	}
	switch base {
	case unprovable.HashCommand, unprovable.FindCommand, unprovable.IPCommand,
		unprovable.NginxCommand, unprovable.FlockCommand, unprovable.OpenSSLCommand:
		return true
	}
	for _, rule := range policy.Interactive.FlagTriggers {
		if base == rule.Command {
			return true
		}
	}
	for _, rule := range policy.Interactive.Always {
		if base == rule.Command {
			return true
		}
	}
	for _, rule := range policy.Interactive.ForbidWithoutFlags {
		if base == rule.Command {
			return true
		}
	}
	commands := &policy.Commands
	if base == commands.CurlEgress.Command {
		return true
	}
	for _, group := range commands.Named {
		if slices.Contains(group.Names, base) || policy.hasCommandPrefix(base, group.Prefixes) {
			return true
		}
	}
	ssh := &policy.SSH
	if base == ssh.ServiceCommand || slices.Contains(ssh.KillCommands, base) || slices.Contains(ssh.KillAllCommands, base) {
		return true
	}
	firewall := &policy.Firewall
	if slices.Contains(firewall.IptablesCommands, base) ||
		slices.Contains(firewall.RestoreCommands, base) ||
		base == firewall.NftCommand || base == firewall.UfwCommand {
		return true
	}
	wrappers := &policy.Wrappers
	for _, wrapper := range []OptionPolicy{
		wrappers.Sudo, wrappers.Env, wrappers.Nice, wrappers.Timeout,
		wrappers.Command, wrappers.Exec, wrappers.Builtin, wrappers.Busybox,
	} {
		if base == wrapper.Command {
			return true
		}
	}
	return false
}
