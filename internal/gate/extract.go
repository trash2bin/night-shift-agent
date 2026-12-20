// extract.go: извлечение целей записи и исполняемых параметров из эффективного argv.
package gate

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

func sprintf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

func (e *Engine) extractCommandTargets(res *CommandAnalysis, ctx CommandContext, cwd string, stdinFed bool) {
	base := path.Base(res.Effective[0])
	args := res.Effective[1:]
	if reason, bad := e.opaqueWriter(base, args); bad {
		res.addReason("%s", reason)
		return
	}
	writes := &e.policy.Writes
	switch {
	case base == writes.RMCommand:
		e.extractRm(res, ctx, cwd, base, args)
	case base == writes.TeeCommand:
		e.extractTee(res, ctx, cwd, base, args)
	case writes.DDCommand != "" && base == writes.DDCommand:
		e.extractDD(res, ctx, cwd, base, args)
	case base == writes.Sed.Command:
		e.extractSed(res, ctx, cwd, base, args)
	case slices.Contains(writes.Permissions.Commands, base):
		e.extractPermissions(res, ctx, cwd, base, args)
	default:
		matched := false
		for _, spec := range writes.CopyLike {
			if base == spec.Command {
				e.extractCopyLike(res, ctx, cwd, spec, base, args)
				matched = true
				break
			}
		}
		if matched {
			return
		}
		for _, spec := range writes.SimpleWriters {
			if base == spec.Command {
				e.extractSimpleWriter(res, ctx, cwd, spec, base, args)
				matched = true
				break
			}
		}
		if matched {
			return
		}
		for _, spec := range writes.OutputWriters {
			if base == spec.Command {
				e.extractOutputWriter(res, ctx, cwd, spec, base, args, stdinFed)
				return
			}
		}
	}
}

// resolveTargetPath приводит путь операнда к абсолютному cleaned пути; относительный путь
// требует известного cwd, а `..`, glob и NUL дают fail-closed причину.
func resolveTargetPath(raw, cwd string) (abs string, relative, needsCwd bool, reason string) {
	if raw == "" {
		return "", false, false, "empty-write-path"
	}
	if strings.ContainsRune(raw, 0) {
		return "", false, false, "invalid-write-path"
	}
	if hasDotDot(raw) {
		return "", false, false, "write-path-dotdot"
	}
	if hasGlobMeta(raw) {
		return "", false, false, "write-path-glob"
	}
	clean := path.Clean(raw)
	if strings.HasPrefix(clean, "/") {
		return clean, false, false, ""
	}
	if cwd == "" {
		return "", true, true, "relative-path-unknown-cwd"
	}
	return path.Join(cwd, clean), true, false, ""
}

func (e *Engine) addWriteTarget(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd, base, raw, op string,
	fromStdin, executable bool,
) *WriteTarget {
	clean := path.Clean(raw)
	if raw == "" {
		res.addReason("%s: empty-write-path", base)
		return nil
	}
	if e.stdinSource(clean) || e.policy.Paths.isStream(clean) {
		return nil
	}
	abs, relative, needs, reason := resolveTargetPath(raw, ctx.effectiveCwd(cwd))
	if needs {
		res.NeedsCwd = true
	}
	if reason != "" {
		res.addReason("%s: %s", base, reason)
		return nil
	}
	target := WriteTarget{
		Command:    base,
		Raw:        raw,
		Path:       abs,
		Op:         op,
		FromStdin:  fromStdin,
		Executable: executable,
		Remove:     op == "remove" || op == "unlink",
		Relative:   relative,
		Device:     e.policy.Paths.isBlockDevice(abs) || e.policy.Paths.isNetworkDevice(abs),
	}
	res.Targets = append(res.Targets, target)
	return &res.Targets[len(res.Targets)-1]
}

func (e *Engine) addCandidate(res *CommandAnalysis, ctx CommandContext, cwd string, t *WriteTarget, raw string) {
	if t == nil || raw == "" {
		return
	}
	abs, _, needs, reason := resolveTargetPath(raw, ctx.effectiveCwd(cwd))
	if needs {
		res.NeedsCwd = true
	}
	if reason != "" {
		res.addReason("%s: %s", t.Command, reason)
		return
	}
	if abs != t.Path {
		t.Candidates = append(t.Candidates, abs)
	}
}

func (e *Engine) extractTee(res *CommandAnalysis, ctx CommandContext, cwd, base string, args []string) {
	flags := e.policy.Writes.TeeFlags
	parsed, errKind := parseCommandArgs(args, flags, false)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	for _, op := range parsed.Pos {
		if op == "-" {
			continue
		}
		e.addWriteTarget(res, ctx, cwd, base, op, "write", true, false)
	}
}

func (e *Engine) extractCopyLike(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd string,
	spec CopyLikePolicy,
	base string,
	args []string,
) {
	flags := FlagSet{
		ValueFlags:         append(append([]string(nil), spec.ValueFlags...), spec.TargetDirFlags...),
		OptionalValueFlags: spec.OptionalValueFlags,
		BoolFlags:          append(append([]string(nil), spec.BoolFlags...), spec.DirectoryFlags...),
	}
	modeOperand := false
	parsed, errKind := parseCommandArgs(args, flags, modeOperand)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	executable := false
	if base == "install" {
		executable = true
		if mode, ok := parsed.lastValue("-m", "--mode"); ok {
			executable = modeEnablesExec(mode)
		}
	}
	linkKind := ""
	if len(spec.SymlinkFlags) > 0 && parsed.hasBool(spec.SymlinkFlags...) {
		linkKind = "symlink"
	} else if len(spec.HardlinkFlags) > 0 && parsed.hasBool(spec.HardlinkFlags...) {
		linkKind = "hardlink"
	}
	if base == "ln" && linkKind == "" {
		linkKind = "hardlink"
	}
	op := copyOp(base, executable)
	targetDir, hasTargetDir := parsed.lastValue(spec.TargetDirFlags...)
	noTargetDir := parsed.hasBool("-T", "--no-target-directory")
	parents := parsed.hasBool("--parents")
	dirOnly := len(spec.DirectoryFlags) > 0 && parsed.hasBool(spec.DirectoryFlags...)
	fromStdin := func(src string) bool {
		return e.stdinSource(path.Clean(src))
	}
	if dirOnly {
		if len(parsed.Pos) == 0 {
			res.addReason("%s -d: no directory operand", base)
			return
		}
		for _, op := range parsed.Pos {
			e.addWriteTarget(res, ctx, cwd, base, op, "mkdir", false, false)
		}
		return
	}
	if base == "ln" {
		e.extractLinks(res, ctx, cwd, base, parsed, targetDir, hasTargetDir, noTargetDir, linkKind)
		return
	}
	if hasTargetDir {
		if targetDir == "" {
			res.addReason("%s: empty target directory", base)
			return
		}
		if len(parsed.Pos) == 0 {
			res.addReason("%s -t: no source operand", base)
			return
		}
		for _, src := range parsed.Pos {
			name, ok := linkName(src)
			if !ok {
				res.addReason("%s -t: source %q has dynamic basename", base, src)
				return
			}
			if parents {
				rel, relOK := parentsRelative(src)
				if !relOK {
					res.addReason("%s --parents: source %q escapes destination", base, src)
					return
				}
				name = rel
			}
			dest := path.Join(targetDir, name)
			t := e.addWriteTarget(res, ctx, cwd, base, dest, op, fromStdin(src), executable)
			if linkKind != "" {
				e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
			}
			if base == "mv" {
				e.addWriteTarget(res, ctx, cwd, base, src, "move-src", false, false)
			}
		}
		return
	}
	if len(parsed.Pos) < 2 {
		res.addReason("%s: missing destination operand", base)
		return
	}
	if len(parsed.Pos) == 2 {
		src, dest := parsed.Pos[0], parsed.Pos[1]
		if parents {
			rel, ok := parentsRelative(src)
			if !ok {
				res.addReason("%s --parents: source %q escapes destination", base, src)
				return
			}
			t := e.addWriteTarget(res, ctx, cwd, base, path.Join(dest, rel), op, fromStdin(src), executable)
			if linkKind != "" {
				e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
			}
			if base == "mv" {
				e.addWriteTarget(res, ctx, cwd, base, src, "move-src", false, false)
			}
			return
		}
		var candidate string
		if !noTargetDir {
			name, ok := linkName(src)
			if !ok {
				res.addReason("%s: source %q copies directory contents; target names are dynamic", base, src)
				return
			}
			candidate = path.Join(dest, name)
		}
		t := e.addWriteTarget(res, ctx, cwd, base, dest, op, fromStdin(src), executable)
		if linkKind != "" {
			e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
		}
		if candidate != "" {
			e.addCandidate(res, ctx, cwd, t, candidate)
		}
		if base == "mv" {
			e.addWriteTarget(res, ctx, cwd, base, src, "move-src", false, false)
		}
		return
	}
	if noTargetDir {
		res.addReason("%s: multiple sources with -T", base)
		return
	}
	destDir := parsed.Pos[len(parsed.Pos)-1]
	for _, src := range parsed.Pos[:len(parsed.Pos)-1] {
		name, ok := linkName(src)
		if !ok || parents {
			res.addReason("%s: source %q has dynamic basename", base, src)
			return
		}
		t := e.addWriteTarget(res, ctx, cwd, base, path.Join(destDir, name), op, fromStdin(src), executable)
		if linkKind != "" {
			e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
		}
		if base == "mv" {
			e.addWriteTarget(res, ctx, cwd, base, src, "move-src", false, false)
		}
	}
}

func (e *Engine) extractLinks(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd, base string,
	parsed parsedArgs,
	targetDir string,
	hasTargetDir, noTargetDir bool,
	linkKind string,
) {
	op := "link"
	if hasTargetDir {
		if targetDir == "" || len(parsed.Pos) == 0 {
			res.addReason("ln -t: empty target directory or no target operand")
			return
		}
		for _, src := range parsed.Pos {
			name, ok := linkName(src)
			if !ok {
				res.addReason("ln -t: target %q has dynamic basename", src)
				return
			}
			t := e.addWriteTarget(res, ctx, cwd, base, path.Join(targetDir, name), op, false, false)
			e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
		}
		return
	}
	switch len(parsed.Pos) {
	case 0:
		res.addReason("ln: missing target operand")
	case 1:
		if noTargetDir {
			res.addReason("ln -T: link name is required")
			return
		}
		name, ok := linkName(parsed.Pos[0])
		if !ok {
			res.addReason("ln: target %q has dynamic basename", parsed.Pos[0])
			return
		}
		t := e.addWriteTarget(res, ctx, cwd, base, name, op, false, false)
		e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{parsed.Pos[0]})
	case 2:
		src, dest := parsed.Pos[0], parsed.Pos[1]
		var candidate string
		if !noTargetDir {
			name, ok := linkName(src)
			if !ok {
				res.addReason("ln: target %q has dynamic basename", src)
				return
			}
			candidate = path.Join(dest, name)
		}
		t := e.addWriteTarget(res, ctx, cwd, base, dest, op, false, false)
		e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
		if candidate != "" {
			e.addCandidate(res, ctx, cwd, t, candidate)
		}
	default:
		if noTargetDir {
			res.addReason("ln -T: multiple operands")
			return
		}
		destDir := parsed.Pos[len(parsed.Pos)-1]
		for _, src := range parsed.Pos[:len(parsed.Pos)-1] {
			name, ok := linkName(src)
			if !ok {
				res.addReason("ln: target %q has dynamic basename", src)
				return
			}
			t := e.addWriteTarget(res, ctx, cwd, base, path.Join(destDir, name), op, false, false)
			e.setLinkTarget(res, ctx, cwd, base, t, linkKind, []string{src})
		}
	}
}

// setLinkTarget заполняет вид ссылки и абсолютные источники цели ссылки.
func (e *Engine) setLinkTarget(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd, base string,
	t *WriteTarget,
	linkKind string,
	sources []string,
) {
	if t == nil || linkKind == "" {
		return
	}
	t.LinkKind = linkKind
	for _, raw := range sources {
		abs, _, needs, reason := resolveTargetPath(raw, ctx.effectiveCwd(cwd))
		if needs {
			res.NeedsCwd = true
		}
		if reason != "" {
			res.addReason("%s: %s", base, reason)
			continue
		}
		if abs != "" {
			t.Sources = append(t.Sources, abs)
		}
	}
}

func linkName(src string) (string, bool) {
	clean := path.Clean(src)
	base := path.Base(clean)
	if base == "." || base == ".." || base == "/" || base == "" {
		return "", false
	}
	return base, true
}

func parentsRelative(src string) (string, bool) {
	rel := strings.TrimPrefix(path.Clean(src), "/")
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || rel == "" {
		return "", false
	}
	return rel, true
}

func copyOp(base string, executable bool) string {
	switch base {
	case "mv":
		return "move"
	case "install":
		if executable {
			return "install"
		}
		return "install"
	default:
		return "write"
	}
}

func (e *Engine) extractRm(res *CommandAnalysis, ctx CommandContext, cwd, base string, args []string) {
	parsed, errKind := parseCommandArgs(args, e.policy.Writes.RMFlags, false)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	recursive := parsed.hasBool("-r", "-R", "--recursive")
	for _, op := range parsed.Pos {
		t := e.addWriteTarget(res, ctx, cwd, base, op, "remove", false, false)
		if t != nil {
			t.Recursive = recursive
			t.Remove = true
		}
	}
}

func (e *Engine) extractSimpleWriter(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd string,
	spec SimpleWriterPolicy,
	base string,
	args []string,
) {
	valueFlags := append(append([]string(nil), spec.ValueFlags...), spec.OutputFlags...)
	valueFlags = append(valueFlags, spec.InputFlags...)
	valueFlags = append(valueFlags, spec.ChdirFlags...)
	valueFlags = append(valueFlags, spec.RejectFlags...)
	flags := FlagSet{
		ValueFlags:         valueFlags,
		OptionalValueFlags: spec.OptionalValueFlags,
		BoolFlags:          spec.BoolFlags,
	}
	parsed, errKind := parseCommandArgs(args, flags, false)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	if spec.RequireOutput {
		e.extractPatchLike(res, ctx, cwd, spec, base, parsed)
		return
	}
	if spec.SingleOperand && len(parsed.Pos) != 1 {
		res.addReason("%s: expects exactly one operand, got %d", base, len(parsed.Pos))
		return
	}
	op := simpleOp(base)
	for _, operand := range parsed.Pos {
		remove := op == "remove"
		if base == "shred" && parsed.hasBool("-u", "--remove") {
			remove = true
		}
		t := e.addWriteTarget(res, ctx, cwd, base, operand, op, false, false)
		if t != nil {
			t.Remove = t.Remove || remove
		}
	}
}

func simpleOp(base string) string {
	switch base {
	case "truncate":
		return "truncate"
	case "shred":
		return "shred"
	case "touch":
		return "touch"
	case "mkdir":
		return "mkdir"
	case "unlink":
		return "remove"
	default:
		return "write"
	}
}

func (e *Engine) extractPatchLike(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd string,
	spec SimpleWriterPolicy,
	base string,
	parsed parsedArgs,
) {
	if parsed.hasBool("--dry-run") {
		return
	}
	targetCwd := cwd
	if chdir, ok := parsed.lastValue(spec.ChdirFlags...); ok {
		if chdir == "" {
			res.addReason("%s -d: empty directory", base)
			return
		}
		if strings.HasPrefix(chdir, "/") {
			targetCwd = path.Clean(chdir)
		} else if cwd == "" {
			res.NeedsCwd = true
			res.addReason("%s: relative-path-unknown-cwd", base)
			return
		} else {
			targetCwd = path.Join(cwd, chdir)
		}
	}
	output, hasOutput := parsed.lastValue(spec.OutputFlags...)
	if !hasOutput {
		res.addReason("%s: without -o output paths depend on patch content; fail-closed", base)
		return
	}
	if output == "" {
		res.addReason("%s: empty-write-path", base)
		return
	}
	input, hasInput := parsed.lastValue(spec.InputFlags...)
	fromStdin := !hasInput
	if hasInput && e.stdinSource(path.Clean(input)) {
		fromStdin = true
	}
	e.addWriteTarget(res, ctx, targetCwd, base, output, "patch", fromStdin, false)
	if reject, ok := parsed.lastValue(spec.RejectFlags...); ok {
		if reject == "" {
			res.addReason("%s -r: empty reject path", base)
			return
		}
		e.addWriteTarget(res, ctx, targetCwd, base, reject, "patch", false, false)
	}
	if len(parsed.Pos) > 2 {
		res.addReason("%s: too many operands", base)
	}
}

func (e *Engine) extractSed(res *CommandAnalysis, ctx CommandContext, cwd, base string, args []string) {
	spec := e.policy.Writes.Sed
	flags := FlagSet{
		ValueFlags:         spec.ValueFlags,
		OptionalValueFlags: append(append([]string(nil), spec.OptionalValueFlags...), spec.InPlaceFlags...),
		BoolFlags:          spec.BoolFlags,
	}
	parsed, errKind := parseCommandArgs(args, flags, false)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	inPlace := parsed.hasFlag(spec.InPlaceFlags...)
	exprs := parsed.allValues("-e", "--expression")
	scriptFiles := parsed.allValues("-f", "--file")
	hasScriptFlag := len(exprs) > 0 || len(scriptFiles) > 0
	scriptPos := ""
	fileOperands := parsed.Pos
	if !hasScriptFlag {
		if len(parsed.Pos) == 0 {
			res.addReason("sed: missing script")
			return
		}
		scriptPos = parsed.Pos[0]
		fileOperands = parsed.Pos[1:]
	}
	scripts := append([]string(nil), exprs...)
	if scriptPos != "" {
		scripts = append(scripts, scriptPos)
	}
	for _, script := range scripts {
		info := scanSedScript(script)
		if info.Unknown != "" {
			res.addReason("sed: cannot prove script is write-free: %s", info.Unknown)
			return
		}
		if info.Exec {
			res.addReason("sed: script executes shell commands (e/s///e)")
		}
		for _, wpath := range info.Writes {
			if wpath == "" {
				res.addReason("sed w: empty filename")
				continue
			}
			if e.addWriteTarget(res, ctx, cwd, base, wpath, "write", false, false) != nil {
				res.addReason("sed: w/W script writes %s; fail-closed", wpath)
			}
		}
	}
	if len(scriptFiles) > 0 {
		res.addReason("sed -f: script file content is not in argv; fail-closed")
	}
	if inPlace {
		for _, op := range fileOperands {
			if op == "-" || e.stdinSource(path.Clean(op)) {
				continue
			}
			e.addWriteTarget(res, ctx, cwd, base, op, "modify", false, false)
		}
	}
}

func (e *Engine) extractDD(res *CommandAnalysis, ctx CommandContext, cwd, base string, args []string) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "--version") {
		return
	}
	keywords := e.policy.Writes.DDKeywords
	var of, ifPath string
	ofCount := 0
	for _, arg := range args {
		name, value, ok := strings.Cut(arg, "=")
		if !ok || !slices.Contains(keywords, name) {
			res.addReason("%s: unknown operand %q (fail-closed)", base, arg)
			return
		}
		switch name {
		case "of":
			ofCount++
			if ofCount > 1 || value == "" {
				res.addReason("%s: multiple or empty of= operands", base)
				return
			}
			of = value
		case "if":
			ifPath = value
		}
	}
	if of == "" {
		return
	}
	fromStdin := ifPath == "" || e.stdinSource(path.Clean(ifPath))
	e.addWriteTarget(res, ctx, cwd, base, of, "write", fromStdin, false)
}

func (e *Engine) extractOutputWriter(
	res *CommandAnalysis,
	ctx CommandContext,
	cwd string,
	spec OutputWriterPolicy,
	base string,
	args []string,
	stdinFed bool,
) {
	flags := FlagSet{
		ValueFlags:         append(append([]string(nil), spec.ValueFlags...), spec.OutputFlags...),
		OptionalValueFlags: spec.OptionalValueFlags,
		BoolFlags:          spec.BoolFlags,
	}
	parsed, errKind := parseCommandArgs(args, flags, false)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	output, hasOutput := parsed.lastValue(spec.OutputFlags...)
	if !hasOutput {
		return
	}
	if output == "" {
		res.addReason("%s: empty-write-path", base)
		return
	}
	fromStdin := len(parsed.Pos) == 0 && stdinFed
	for _, op := range parsed.Pos {
		if op == "-" || e.stdinSource(path.Clean(op)) {
			fromStdin = true
		}
	}
	e.addWriteTarget(res, ctx, cwd, base, output, "write", fromStdin, false)
}

func (e *Engine) extractPermissions(res *CommandAnalysis, ctx CommandContext, cwd, base string, args []string) {
	spec := e.policy.Writes.Permissions
	boolFlags := append(append([]string(nil), spec.BoolFlags...), spec.RecursiveFlags...)
	flags := FlagSet{
		ValueFlags:         spec.ValueFlags,
		OptionalValueFlags: spec.OptionalValueFlags,
		BoolFlags:          boolFlags,
	}
	modeOperand := slices.Contains(spec.ModeOperandCommands, base)
	parsed, errKind := parseCommandArgs(args, flags, modeOperand)
	if errKind != "" {
		res.addReason("%s: %s", base, errKind)
		return
	}
	reference, hasReference := parsed.lastValue("--reference")
	targets := parsed.Pos
	mode := ""
	if hasReference {
		if reference == "" {
			res.addReason("%s --reference: empty reference file", base)
			return
		}
	} else {
		if len(parsed.Pos) < 2 {
			res.addReason("%s: missing mode/owner or target operand", base)
			return
		}
		mode = parsed.Pos[0]
		targets = parsed.Pos[1:]
	}
	recursive := parsed.hasBool(spec.RecursiveFlags...)
	execBit := base == "chmod" && modeEnablesExec(mode)
	for _, operand := range targets {
		t := e.addWriteTarget(res, ctx, cwd, base, operand, base, false, execBit)
		if t != nil {
			t.Recursive = recursive
			t.Executable = t.Executable || execBit
		}
	}
}

// Определяет, выставляет ли chmod/install исполняемый бит: от этого зависят
// риск-тег executable_write и проверка chmod +x по известному пути.
func modeEnablesExec(mode string) bool {
	if mode == "" {
		return false
	}
	if strings.ContainsAny(mode, "xX") {
		return symbolicAddsExec(mode)
	}
	return octalAddsExec(mode)
}

// Символическая запись: исполнение даёт любой клауз с x/X, кроме снимающего '-'.
func symbolicAddsExec(mode string) bool {
	for clause := range strings.SplitSeq(mode, ",") {
		clause = strings.TrimSpace(clause)
		if clause == "" || strings.HasPrefix(clause, "-") || !strings.ContainsAny(clause, "xX") {
			continue
		}
		return true
	}
	return false
}

// Восьмеричная запись короче трёх цифр не задаёт полный набор прав.
func octalAddsExec(mode string) bool {
	if len(mode) < 3 || !isOctalDigits(mode) {
		return false
	}
	perm := 0
	for _, r := range mode[len(mode)-3:] {
		perm = perm*8 + int(r-'0')
	}
	return perm&0o111 != 0
}

func isOctalDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '7' {
			return false
		}
	}
	return true
}
