// unwrap.go: снятие обёрток command-argv с контекстом пользователя, cwd и PATH.
package gate

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var envAssignRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

type argvToken struct {
	value string
	index int
}

type unwrappedCommand struct {
	Effective   []string
	Context     CommandContext
	Executables []CommandExecutable
	Reasons     []string
	Lookup      bool
	NeedsCwd    bool
	SideWrites  []sideWrite
}

type sideWrite struct {
	path string
	ctx  CommandContext
}

func (u *unwrappedCommand) addReason(format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = sprintf(format, args...)
	}
	if !slices.Contains(u.Reasons, msg) {
		u.Reasons = append(u.Reasons, msg)
	}
}

func (e *Engine) unwrapCommand(argv []string, cwd string) unwrappedCommand {
	out := unwrappedCommand{Context: e.baseCommandContext()}
	cur := argvTokens(argv)
	for depth := 0; ; depth++ {
		if depth > e.policy.Wrappers.MaxDepth {
			out.addReason("wrapper-depth")
			return out
		}
		next, ok := e.stripLeadingAssignments(&out, cur)
		if !ok {
			return out
		}
		cur = next
		if len(cur) == 0 {
			out.addReason("no-command")
			return out
		}
		first := cur[0]
		base, ok := e.checkCommandName(&out, first)
		if !ok {
			return out
		}
		spec, isWrapper := e.wrapperSpec(base)
		if !isWrapper {
			out.setEffectiveCommand(cur, first)
			return out
		}
		out.addExecutable(first, ExecRoleWrapper)
		index, flags, actions, errKind := scanWrapperArgs(valuesOf(cur[1:]), spec)
		if errKind != "" {
			out.addReason("wrapper-%s-%s", base, errKind)
			return out
		}
		if !e.applyWrapperActions(&out, base, actions) {
			return out
		}
		rest, reason := e.applyWrapperContext(&out, base, flags, cur[1+index:], cwd)
		if reason != "" {
			out.addReason("%s", reason)
			return out
		}
		if !checkWrapperCommand(&out, base, rest) {
			return out
		}
		cur = rest
	}
}

func argvTokens(argv []string) []argvToken {
	tokens := make([]argvToken, len(argv))
	for i, value := range argv {
		tokens[i] = argvToken{value: value, index: i}
	}
	return tokens
}

func (u *unwrappedCommand) addExecutable(token argvToken, role string) {
	u.Executables = append(u.Executables, CommandExecutable{
		ArgvIndex: token.index,
		Argv0:     token.value,
		Role:      role,
		Context:   u.Context.clone(),
	})
}

func (u *unwrappedCommand) setEffectiveCommand(cur []argvToken, first argvToken) {
	u.Effective = valuesOf(cur)
	u.addExecutable(first, ExecRoleCommand)
}

// Снимает ведущие присваивания окружения перед командой (их обрабатывает shell транспорта).
func (e *Engine) stripLeadingAssignments(out *unwrappedCommand, cur []argvToken) ([]argvToken, bool) {
	for len(cur) > 0 && envAssignRE.MatchString(cur[0].value) {
		name, value, _ := strings.Cut(cur[0].value, "=")
		if reason := e.applyCommandAssign(&out.Context, name, value); reason != "" {
			out.addReason("%s", reason)
			return nil, false
		}
		cur = cur[1:]
	}
	return cur, true
}

// Проверяет имя команды до снятия обёрток: bare shell-name и опасные интерпретаторы.
func (e *Engine) checkCommandName(out *unwrappedCommand, first argvToken) (string, bool) {
	base := path.Base(first.value)
	bare := !strings.Contains(first.value, "/")
	if bare && shellName(&e.policy.Unprovable, base) {
		out.addReason("shell-name: %s", base)
		return "", false
	}
	if reason, bad := e.scriptInterpreterRisk(base); bad {
		out.addReason("%s", reason)
		return "", false
	}
	return base, true
}

// Применяет действия флагов обёртки; false — разбор прекращён (стоп или запрет).
func (e *Engine) applyWrapperActions(out *unwrappedCommand, base string, actions []string) bool {
	for _, action := range actions {
		if !e.applyWrapperAction(out, base, action) {
			return false
		}
	}
	return true
}

func (e *Engine) applyWrapperAction(out *unwrappedCommand, base, action string) bool {
	switch base {
	case e.policy.Wrappers.Sudo.Command:
		return applySudoAction(out, action)
	case e.policy.Wrappers.Env.Command:
		if action == "split" {
			out.addReason("wrapper-env-split")
			return false
		}
		out.addReason("wrapper-env-flag")
		return false
	case e.policy.Wrappers.Command.Command:
		if action == "lookup" {
			out.Lookup = true
			return false
		}
		out.addReason("wrapper-command-flag")
		return false
	default:
		// mutate и прочие действия обёрток одинаково запрещены.
		out.addReason("wrapper-%s-flag", base)
		return false
	}
}

func applySudoAction(out *unwrappedCommand, action string) bool {
	switch action {
	case "interactive":
		out.addReason("wrapper-sudo-interactive")
	case "edit":
		out.addReason("wrapper-sudo-edit")
	case "background":
		out.Context.Background = true
		return true
	case "lookup":
		out.Lookup = true
	default:
		out.addReason("wrapper-sudo-flag")
	}
	return false
}

// Применяет контекст конкретной обёртки и отдаёт остаток argv для следующего шага.
func (e *Engine) applyWrapperContext(out *unwrappedCommand, base string, flags []wrapperFlag, rest []argvToken, cwd string) ([]argvToken, string) {
	switch base {
	case e.policy.Wrappers.Sudo.Command:
		if reason := e.applySudoContext(out, flags, cwd); reason != "" {
			return nil, reason
		}
	case e.policy.Wrappers.Env.Command:
		if reason := e.applyEnvContext(out, flags, cwd); reason != "" {
			return nil, reason
		}
	case e.policy.Wrappers.Command.Command:
		if hasWrapperFlag(flags, "-p") {
			out.Context.PathMode = "default"
		}
	case e.policy.Wrappers.Time.Command:
		if reason := e.applyTimeContext(out, flags, cwd); reason != "" {
			return nil, reason
		}
	case e.policy.Wrappers.Timeout.Command:
		if len(rest) == 0 || !rest[0].staticDuration() {
			return nil, "wrapper-timeout-duration"
		}
		rest = rest[1:]
	case e.policy.Wrappers.Busybox.Command:
		return nil, "wrapper-busybox-unsupported"
	case e.policy.Wrappers.Builtin.Command:
		return nil, "wrapper-builtin-unsupported"
	case e.policy.Wrappers.Exec.Command:
		if hasWrapperFlag(flags, "-c") {
			out.Context.EnvCleared = true
			out.Context.PathMode = "default"
		}
	}
	return rest, ""
}

// Проверяет, что после обёртки осталась команда; иначе добавляет причину.
func checkWrapperCommand(out *unwrappedCommand, base string, rest []argvToken) bool {
	if len(rest) > 0 {
		return true
	}
	out.addReason("wrapper-%s-no-command", base)
	return false
}

func (t argvToken) staticDuration() bool {
	return t.value != "" && !strings.HasPrefix(t.value, "-")
}

func valuesOf(tokens []argvToken) []string {
	out := make([]string, len(tokens))
	for i, token := range tokens {
		out[i] = token.value
	}
	return out
}

func (e *Engine) baseCommandContext() CommandContext {
	return CommandContext{
		PathMode:    "ops",
		DefaultPath: append([]string(nil), e.policy.Resolve.DefaultPath...),
	}
}

func (e *Engine) wrapperSpec(base string) (OptionPolicy, bool) {
	w := &e.policy.Wrappers
	specs := []OptionPolicy{
		w.Sudo, w.Env, w.Nice, w.Timeout, w.Command, w.Exec, w.Builtin, w.Busybox,
		w.Nohup, w.Setsid, w.Stdbuf, w.Ionice, w.Time,
	}
	for _, spec := range specs {
		if spec.Command != "" && spec.Command == base {
			return spec, true
		}
	}
	return OptionPolicy{}, false
}

type wrapperFlag struct {
	Flag  string
	Value string
	Kind  string // value | optional | bool | action
}

func hasWrapperFlag(flags []wrapperFlag, flag string) bool {
	for _, fv := range flags {
		if fv.Flag == flag && fv.Kind != "value" {
			return true
		}
	}
	return false
}

func wrapperFlagValue(flags []wrapperFlag, names ...string) (string, bool) {
	for i := range slices.Backward(flags) {
		if slices.Contains(names, flags[i].Flag) {
			return flags[i].Value, true
		}
	}
	return "", false
}

func (spec OptionPolicy) matchLong(name string) (string, string, bool) {
	all := make([]string, 0, len(spec.ValueFlags)+len(spec.OptionalValueFlags)+len(spec.BoolFlags))
	all = append(all, spec.ValueFlags...)
	all = append(all, spec.OptionalValueFlags...)
	all = append(all, spec.BoolFlags...)
	for _, action := range spec.Actions {
		all = append(all, action.Flags...)
	}
	find := func(flag string) (string, bool) {
		if slices.Contains(spec.ValueFlags, flag) {
			return "value", true
		}
		if slices.Contains(spec.OptionalValueFlags, flag) {
			return "optional", true
		}
		if slices.Contains(spec.BoolFlags, flag) {
			return "bool", true
		}
		for _, action := range spec.Actions {
			if slices.Contains(action.Flags, flag) {
				return "action:" + action.Action, true
			}
		}
		return "", false
	}
	if kind, ok := find(name); ok {
		return name, kind, true
	}
	match := ""
	count := 0
	for _, candidate := range all {
		if strings.HasPrefix(candidate, name) && strings.HasPrefix(candidate, "--") {
			match = candidate
			count++
		}
	}
	if count == 1 {
		if kind, ok := find(match); ok {
			return match, kind, true
		}
	}
	return "", "", false
}

// разбирает опции обёртки до первого не-флага (без перестановки).
func scanWrapperArgs(args []string, spec OptionPolicy) (int, []wrapperFlag, []string, string) {
	parser := wrapperArgsParser{args: args, spec: spec}
	if errKind := parser.parse(); errKind != "" {
		return 0, nil, nil, errKind
	}
	return parser.index, parser.flags, parser.actions, ""
}

type wrapperArgsParser struct {
	args    []string
	spec    OptionPolicy
	index   int
	flags   []wrapperFlag
	actions []string
}

func (p *wrapperArgsParser) parse() string {
	for p.index < len(p.args) {
		token := p.args[p.index]
		if token == "--" {
			p.index++
			return ""
		}
		if token == "-" || !strings.HasPrefix(token, "-") {
			return ""
		}
		if p.skipLegacyAdjustment(token) {
			continue
		}
		var errKind string
		if strings.HasPrefix(token, "--") {
			errKind = p.parseLongFlag(token)
		} else {
			errKind = p.parseShortCluster(token)
		}
		if errKind != "" {
			return errKind
		}
	}
	return ""
}

// Устаревшая запись nice -N без флага -n.
func (p *wrapperArgsParser) skipLegacyAdjustment(token string) bool {
	if !p.spec.LegacyAdjustment || !isNiceAdjustment(token) {
		return false
	}
	p.index++
	return true
}

func (p *wrapperArgsParser) parseLongFlag(token string) string {
	name, value, hasValue := strings.Cut(token, "=")
	flag, kind, ok := p.spec.matchLong(name)
	if !ok {
		return "flag"
	}
	if action, isAction := strings.CutPrefix(kind, "action:"); isAction {
		return p.addLongAction(action, hasValue)
	}
	switch kind {
	case "value":
		return p.addLongValue(flag, value, hasValue)
	case "optional":
		p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: value, Kind: "optional"})
		p.index++
		return ""
	default:
		if hasValue {
			return "flag"
		}
		p.flags = append(p.flags, wrapperFlag{Flag: flag, Kind: "bool"})
		p.index++
		return ""
	}
}

func (p *wrapperArgsParser) addLongAction(action string, hasValue bool) string {
	if hasValue {
		return "flag"
	}
	p.actions = append(p.actions, action)
	p.index++
	return ""
}

func (p *wrapperArgsParser) addLongValue(flag, value string, hasValue bool) string {
	if hasValue {
		p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: value, Kind: "value"})
		p.index++
		return ""
	}
	if p.index+1 >= len(p.args) {
		return "value"
	}
	p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: p.args[p.index+1], Kind: "value"})
	p.index += 2
	return ""
}

func (p *wrapperArgsParser) parseShortCluster(token string) string {
	consumedNext, errKind := p.parseShortClusterFlags(token)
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

func (p *wrapperArgsParser) parseShortClusterFlags(token string) (bool, string) {
	cluster := token[1:]
	consumedNext := false
	for j := 0; j < len(cluster); {
		flag := "-" + string(cluster[j])
		kind, action := lookupPolicyFlag(p.spec, flag)
		if kind == "" {
			return false, "flag"
		}
		if kind == "action" {
			p.actions = append(p.actions, action)
			j++
			continue
		}
		switch kind {
		case "value":
			next, errKind := p.consumeShortValue(flag, cluster, j)
			if errKind != "" {
				return false, errKind
			}
			consumedNext = consumedNext || next
			j = len(cluster)
		case "optional":
			value, width := shortOptionalValue(cluster, j)
			p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: value, Kind: "optional"})
			j += width
		default:
			p.flags = append(p.flags, wrapperFlag{Flag: flag, Kind: "bool"})
			j++
		}
	}
	return consumedNext, ""
}

func (p *wrapperArgsParser) consumeShortValue(flag, cluster string, j int) (bool, string) {
	if j+1 < len(cluster) {
		p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: cluster[j+1:], Kind: "value"})
		return false, ""
	}
	if p.index+1 >= len(p.args) {
		return false, "value"
	}
	p.flags = append(p.flags, wrapperFlag{Flag: flag, Value: p.args[p.index+1], Kind: "value"})
	return true, ""
}

func (e *Engine) applyCommandAssign(ctx *CommandContext, name, value string) string {
	if e.isUnsafeEnvVar(name) {
		if name == "PATH" {
			ctx.PathAmbiguous = true
		}
		return "forbidden-env-assignment: " + name
	}
	_ = value
	return ""
}

func (e *Engine) applySudoContext(out *unwrappedCommand, flags []wrapperFlag, cwd string) string {
	ctx := &out.Context
	ctx.Sudo = true
	ctx.User = "root"
	preserveEnv := false
	for _, fv := range flags {
		switch fv.Flag {
		case "-E", "--preserve-env":
			if fv.Kind == "bool" || fv.Value == "" ||
				slices.Contains(strings.Split(fv.Value, ","), "PATH") {
				preserveEnv = true
			}
		case "-u", "--user":
			if fv.Value == "" || strings.HasPrefix(fv.Value, "-") {
				return "wrapper-sudo-user"
			}
			ctx.User = fv.Value
		case "-g", "--group":
			if fv.Value == "" || strings.HasPrefix(fv.Value, "-") {
				return "wrapper-sudo-group"
			}
			ctx.Group = fv.Value
		case "-D", "--chdir":
			if reason := setCommandCwd(out, fv.Value, cwd); reason != "" {
				return reason
			}
		case "-R", "--chroot":
			ctx.Chroot = fv.Value
		}
	}
	ctx.PreserveEnv = preserveEnv
	if !ctx.EnvCleared && ctx.PathMode != "default" {
		if preserveEnv {
			ctx.PathMode = "ops"
		} else {
			ctx.PathMode = "sudo"
		}
	}
	return ""
}

func (e *Engine) applyEnvContext(out *unwrappedCommand, flags []wrapperFlag, cwd string) string {
	ctx := &out.Context
	for _, fv := range flags {
		switch fv.Flag {
		case "-u", "--unset":
			if fv.Value == "PATH" {
				ctx.PathAmbiguous = true
				return "env-path-ambiguous"
			}
		case "-C", "--chdir":
			if reason := setCommandCwd(out, fv.Value, cwd); reason != "" {
				return reason
			}
		case "-i", "--ignore-environment":
			ctx.EnvCleared = true
			ctx.PathMode = "default"
		}
	}
	return ""
}

func (e *Engine) applyTimeContext(out *unwrappedCommand, flags []wrapperFlag, cwd string) string {
	value, ok := wrapperFlagValue(flags, "-o", "--output")
	if !ok {
		return ""
	}
	if value == "" {
		return "wrapper-time-output-empty"
	}
	resolved, _, needs, reason := resolveTargetPath(value, out.Context.effectiveCwd(cwd))
	if needs {
		out.NeedsCwd = true
	}
	if reason != "" {
		return reason
	}
	out.SideWrites = append(out.SideWrites, sideWrite{path: resolved, ctx: out.Context.clone()})
	return ""
}

func setCommandCwd(out *unwrappedCommand, value, targetCwd string) string {
	if value == "" {
		return "wrapper-chdir-empty"
	}
	if strings.HasPrefix(value, "/") {
		out.Context.Cwd = path.Clean(value)
		out.Context.CwdRelative = ""
		return ""
	}
	base := out.Context.Cwd
	if base == "" {
		base = targetCwd
	}
	if base == "" {
		out.NeedsCwd = true
		out.Context.CwdRelative = path.Clean(value)
		return "relative-cwd-unknown"
	}
	if !strings.HasPrefix(base, "/") {
		out.NeedsCwd = true
		out.Context.CwdRelative = path.Clean(path.Join(base, value))
		return "relative-cwd-unknown"
	}
	out.Context.Cwd = path.Clean(path.Join(base, value))
	out.Context.CwdRelative = ""
	return ""
}

func (c CommandContext) effectiveCwd(targetCwd string) string {
	if c.Cwd != "" {
		return c.Cwd
	}
	return targetCwd
}
