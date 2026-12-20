// rules.go: встроенные правила гейта и общий матчер по argv.
package gate

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/tidwall/jsonc"
)

//go:embed default_rules.jsonc
var defaultRulesJSON []byte

// Набор правил по секциям read, mutate и forbid из JSON-файла.
type RuleSet struct {
	Read   []Rule `json:"read"`
	Mutate []Rule `json:"mutate"`
	Forbid []Rule `json:"forbid"`
}

// Правило классификации: префикс argv и необязательные условия по аргументам.
type Rule struct {
	Name            string    `json:"name,omitempty"`
	ArgvPrefix      []string  `json:"argv_prefix"`
	RequireFlagsAny []string  `json:"require_flags_any,omitempty"`
	DenyFlags       []string  `json:"deny_flags,omitempty"`
	RecursiveFlags  []string  `json:"recursive_flags,omitempty"`
	DenyArgs        []string  `json:"deny_args,omitempty"`
	MinArgs         int       `json:"min_args,omitempty"`
	MaxArgs         *int      `json:"max_args,omitempty"`
	ValueFlags      []string  `json:"value_flags,omitempty"`
	URLValueFlags   []string  `json:"url_value_flags,omitempty"`
	LocalURLs       bool      `json:"local_urls,omitempty"`
	PathArgs        *PathArgs `json:"path_args,omitempty"`
	Class           Class     `json:"-"`
}

// PathArgs описывает извлечение путей чтения из операндов read-правила.
type PathArgs struct {
	Pattern      bool     `json:"pattern,omitempty"`
	PatternFlags []string `json:"pattern_flags,omitempty"`
	PathFlags    []string `json:"path_flags,omitempty"`
}

// Матчер правил; неизвестная команда получает mutate.
type Engine struct {
	policy *Policy
	rules  []Rule
}

var defaultEngine = mustDefaultEngine()

func mustDefaultEngine() *Engine {
	rules, err := parseRules(defaultRulesJSON)
	if err != nil {
		panic("gate default rules: " + err.Error())
	}
	return &Engine{policy: defaultPolicy, rules: rules}
}

func parseRuleSet(data []byte) (*Engine, error) {
	rules, err := parseRules(data)
	if err != nil {
		return nil, err
	}
	return &Engine{policy: defaultPolicy, rules: rules}, nil
}

func parseRules(data []byte) ([]Rule, error) {
	dec := json.NewDecoder(bytes.NewReader(jsonc.ToJSON(data)))
	dec.DisallowUnknownFields()
	var set RuleSet
	if err := dec.Decode(&set); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing data after rule set")
		}
		return nil, err
	}
	var rules []Rule
	seen := make(map[string]bool)
	for _, group := range []struct {
		class Class
		rules []Rule
	}{
		{Forbidden, set.Forbid},
		{Read, set.Read},
		{Mutate, set.Mutate},
	} {
		for i := range group.rules {
			rule := group.rules[i]
			rule.Class = group.class
			if err := validateRule(&rule, seen); err != nil {
				return nil, err
			}
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

func validateRule(rule *Rule, seen map[string]bool) error {
	if len(rule.ArgvPrefix) == 0 {
		return fmt.Errorf("rule argv_prefix is empty")
	}
	if slices.Contains(rule.ArgvPrefix, "") {
		return fmt.Errorf("rule argv_prefix contains empty token")
	}
	if rule.Name == "" {
		rule.Name = string(rule.Class) + ":" + strings.Join(rule.ArgvPrefix, " ")
	}
	if seen[rule.Name] {
		return fmt.Errorf("rule %q is duplicated", rule.Name)
	}
	seen[rule.Name] = true
	if rule.MinArgs < 0 || (rule.MaxArgs != nil && *rule.MaxArgs < 0) {
		return fmt.Errorf("rule %q: args bounds must be non-negative", rule.Name)
	}
	if rule.MaxArgs != nil && rule.MinArgs > *rule.MaxArgs {
		return fmt.Errorf("rule %q: min_args exceeds max_args", rule.Name)
	}
	for _, group := range [][]string{
		rule.RequireFlagsAny, rule.DenyFlags, rule.RecursiveFlags, rule.DenyArgs,
		rule.ValueFlags, rule.URLValueFlags,
	} {
		if slices.Contains(group, "") {
			return fmt.Errorf("rule %q: flag or arg list contains empty token", rule.Name)
		}
	}
	if rule.PathArgs != nil {
		for _, group := range [][]string{rule.PathArgs.PatternFlags, rule.PathArgs.PathFlags} {
			if slices.Contains(group, "") {
				return fmt.Errorf("rule %q: path_args flag list contains empty token", rule.Name)
			}
		}
	}
	return nil
}

func (e *Engine) matchForbidden(args []arg) (Result, bool) {
	for _, rule := range e.rules {
		if rule.Class != Forbidden {
			continue
		}
		consumed, ok := matchPrefix(rule.ArgvPrefix, args)
		if !ok {
			continue
		}
		if !matchesConditions(rule, args[consumed:]) {
			continue
		}
		return Result{Class: Forbidden, Rule: rule.Name, Cause: causeForArgs(args)}, true
	}
	return Result{}, false
}

func (e *Engine) matchArgs(args []arg) Result {
	best := Result{Class: Mutate, Rule: "unknown-command"}
	matched := false
	for _, rule := range e.rules {
		consumed, ok := matchPrefix(rule.ArgvPrefix, args)
		if !ok {
			continue
		}
		rest := args[consumed:]
		if rule.LocalURLs {
			urls := extractURLs(rest, rule)
			if len(urls) == 0 {
				continue
			}
			local, external := e.checkURLs(urls)
			if external {
				return Result{Class: Forbidden, Rule: rule.Name}
			}
			if !local {
				continue
			}
		}
		if !matchesConditions(rule, rest) {
			continue
		}
		if !matched || rule.Class.rank() > best.Class.rank() {
			best = Result{Class: rule.Class, Rule: rule.Name}
			matched = true
		}
	}
	return best
}

func matchPrefix(prefix []string, args []arg) (int, bool) {
	if len(prefix) == 0 || len(args) == 0 {
		return 0, false
	}
	if !args[0].static || args[0].value != prefix[0] {
		return 0, false
	}
	pos := 1
	for _, want := range prefix[1:] {
		found := false
		for pos < len(args) {
			a := args[pos]
			if a.static && strings.HasPrefix(a.value, "-") && !strings.HasPrefix(want, "-") {
				pos++
				continue
			}
			if !a.static || a.value != want {
				return 0, false
			}
			pos++
			found = true
			break
		}
		if !found {
			return 0, false
		}
	}
	return pos, true
}

func matchesConditions(rule Rule, rest []arg) bool {
	flagSensitive := len(rule.RequireFlagsAny) > 0 || len(rule.DenyFlags) > 0
	if flagSensitive && hasDynamic(rest) {
		return false
	}
	if len(rule.RequireFlagsAny) > 0 && !anyFlagPresent(rest, rule.RequireFlagsAny) {
		return false
	}
	if len(rule.DenyFlags) > 0 && anyFlagPresent(rest, rule.DenyFlags) {
		return false
	}
	if len(rule.RecursiveFlags) > 0 &&
		(anyFlagPresent(rest, rule.RecursiveFlags) || anyOptionExpansion(rest) || anySubstitution(rest)) {
		return false
	}
	if len(rule.DenyFlags) > 0 && hasUnknownLongFlag(rest, rule) {
		return false
	}
	if len(rule.DenyArgs) > 0 {
		if hasDynamic(rest) {
			return false
		}
		for _, denied := range rule.DenyArgs {
			if slices.ContainsFunc(rest, func(a arg) bool {
				return a.static && deniedArgMatches(a.value, denied)
			}) {
				return false
			}
		}
	}
	if rule.MinArgs > 0 || rule.MaxArgs != nil {
		count := positionalCount(rest, rule)
		if count < rule.MinArgs {
			return false
		}
		if rule.MaxArgs != nil && count > *rule.MaxArgs {
			return false
		}
	}
	return true
}

func deniedArgMatches(value, denied string) bool {
	if value == "" {
		return false
	}
	return value == denied || strings.HasPrefix(denied, value)
}

func hasDynamic(args []arg) bool {
	return slices.ContainsFunc(args, func(a arg) bool { return !a.static })
}

func hasUnknownLongFlag(args []arg, rule Rule) bool {
	known := make([]string, 0, len(rule.DenyFlags)+len(rule.RequireFlagsAny)+len(rule.ValueFlags)+len(rule.URLValueFlags))
	known = append(known, rule.DenyFlags...)
	known = append(known, rule.RequireFlagsAny...)
	known = append(known, rule.ValueFlags...)
	known = append(known, rule.URLValueFlags...)
	for _, a := range args {
		if !a.static || a.value == "--" || !strings.HasPrefix(a.value, "--") {
			continue
		}
		if !slices.ContainsFunc(known, func(flag string) bool {
			return flagMatches(a.value, flag)
		}) {
			return true
		}
	}
	return false
}

func anyOptionExpansion(args []arg) bool {
	for _, a := range args {
		if a.optionExpansion {
			return true
		}
	}
	return false
}

func anySubstitution(args []arg) bool {
	for _, a := range args {
		if a.substitution {
			return true
		}
	}
	return false
}

func anyFlagPresent(args []arg, flags []string) bool {
	for _, a := range args {
		if !a.static {
			continue
		}
		for _, flag := range flags {
			if flagMatches(a.value, flag) {
				return true
			}
		}
	}
	return false
}

func flagMatches(token, flag string) bool {
	switch {
	case strings.HasPrefix(flag, "--"):
		return longFlagMatches(flag, token)
	case len(flag) > 2:
		return exactFlagMatches(flag, token)
	case isShortFlag(flag):
		return shortFlagPresent(flag, token)
	default:
		return token == flag
	}
}

func longFlagMatches(flag, token string) bool {
	if token == flag || strings.HasPrefix(token, flag+"=") {
		return true
	}
	if !strings.HasPrefix(token, "--") {
		return false
	}
	name, _, _ := strings.Cut(token[2:], "=")
	return name != "" && strings.HasPrefix(flag[2:], name)
}

func exactFlagMatches(flag, token string) bool {
	return token == flag || strings.HasPrefix(token, flag+"=")
}

func isShortFlag(flag string) bool {
	return len(flag) == 2 && flag[0] == '-'
}

func shortFlagPresent(flag, token string) bool {
	return !strings.HasPrefix(token, "--") &&
		strings.HasPrefix(token, "-") &&
		strings.ContainsRune(token[1:], rune(flag[1]))
}

func positionalCount(args []arg, rule Rule) int {
	count := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.static || !strings.HasPrefix(a.value, "-") || a.value == "-" {
			count++
			continue
		}
		if _, eatsNext, ok := matchValueFlag(rule.URLValueFlags, a.value); ok {
			if eatsNext && i+1 < len(args) {
				i++
			}
			continue
		}
		if _, eatsNext, ok := matchValueFlag(rule.ValueFlags, a.value); ok {
			if eatsNext && i+1 < len(args) {
				i++
			}
		}
	}
	return count
}

func extractURLs(args []arg, rule Rule) []arg {
	var urls []arg
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.static || !strings.HasPrefix(a.value, "-") || a.value == "-" {
			urls = append(urls, a)
			continue
		}
		if value, eatsNext, ok := matchValueFlag(rule.URLValueFlags, a.value); ok {
			if !eatsNext {
				urls = append(urls, arg{value: value, static: true})
				continue
			}
			if i+1 >= len(args) {
				return nil
			}
			urls = append(urls, args[i+1])
			i++
			continue
		}
		if _, eatsNext, ok := matchValueFlag(rule.ValueFlags, a.value); ok && eatsNext && i+1 < len(args) {
			i++
		}
	}
	return urls
}

func matchValueFlag(flags []string, token string) (value string, eatsNext, ok bool) {
	if !strings.HasPrefix(token, "-") || token == "-" {
		return "", false, false
	}
	for _, flag := range flags {
		if value, eatsNext, ok := matchOneValueFlag(flag, token); ok {
			return value, eatsNext, true
		}
	}
	return "", false, false
}

func matchOneValueFlag(flag, token string) (value string, eatsNext, ok bool) {
	switch {
	case strings.HasPrefix(flag, "--"):
		return matchLongValueFlag(flag, token)
	case len(flag) > 2:
		return matchExactValueFlag(flag, token)
	case isShortFlag(flag):
		return matchShortValueFlag(flag, token)
	default:
		return "", false, false
	}
}

func matchLongValueFlag(flag, token string) (string, bool, bool) {
	if !strings.HasPrefix(token, "--") {
		return "", false, false
	}
	if token == flag {
		return "", true, true
	}
	if strings.HasPrefix(token, flag+"=") {
		return token[len(flag)+1:], false, true
	}
	name, value, hasValue := strings.Cut(token[2:], "=")
	if name == "" || !strings.HasPrefix(flag[2:], name) {
		return "", false, false
	}
	return value, !hasValue, true
}

func matchExactValueFlag(flag, token string) (string, bool, bool) {
	if token == flag {
		return "", true, true
	}
	if strings.HasPrefix(token, flag+"=") {
		return token[len(flag)+1:], false, true
	}
	return "", false, false
}

func matchShortValueFlag(flag, token string) (string, bool, bool) {
	if token == flag {
		return "", true, true
	}
	if strings.HasPrefix(token, flag) {
		return token[2:], false, true
	}
	return "", false, false
}

func (e *Engine) checkURLs(urls []arg) (local, external bool) {
	local = true
	for _, u := range urls {
		if !u.static {
			return false, false
		}
		if !e.allowedScheme(u.value) {
			return false, true
		}
		host, ok := urlHost(u.value)
		if !ok {
			return false, false
		}
		if !e.isLocalHost(host) {
			return false, true
		}
	}
	return local, false
}

func (e *Engine) allowedScheme(raw string) bool {
	if !strings.Contains(raw, "://") {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return slices.Contains(e.policy.Urls.AllowedSchemes, scheme)
}

func urlHost(raw string) (string, bool) {
	target := raw
	if !strings.Contains(target, "://") {
		target = "http://" + target
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := u.Hostname()
	if host == "" {
		return "", false
	}
	return strings.ToLower(host), true
}

func (e *Engine) isLocalHost(host string) bool {
	if slices.Contains(e.policy.Urls.LocalHosts, host) {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
