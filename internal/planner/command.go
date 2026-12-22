// command.go: разбор command-действия, резолв исполняемых слотов и конфликт с записанными путями.
package planner

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// shellInterpreter — контрактный запуск служебного shell-скрипта через POSIX sh -c.
const shellInterpreter = "sh"

// pathLookupScript ищет исполняемый файл по PATH в контрактном окружении sh -c.
//
//go:embed scripts/path_lookup.sh
var pathLookupScript string

// planRun — контекст одного вызова планировщика с ленивым чтением cwd target.
type planRun struct {
	p          *Planner
	task       domain.TaskID
	cwd        string
	cwdRead    bool
	cwdKnown   bool
	knownMeta  map[string]knownMeta
	writeCanon map[string]string
}

type knownMeta struct {
	real  string
	inode string
	ok    bool
}

func (p *Planner) newRun(task domain.TaskID) *planRun {
	return &planRun{
		p: p, task: task,
		knownMeta:  map[string]knownMeta{},
		writeCanon: map[string]string{},
	}
}

// canonicalWritePath раскрывает существующие симлинки в пути записи от эффективного
// пользователя команды; неуспех readlink -f даёт fail-closed ошибку.
func (r *planRun) canonicalWritePath(ctx context.Context, rawPath, user string) (string, error) {
	real, _, err := r.canonicalWritePathMode(ctx, rawPath, user, true)
	return real, err
}

// canonicalWritePathOptional разрешает путь, но не считает ошибку readlink -f фатальной:
// используется для спекулятивных кандидатов cp/ln/install и известных путей плана.
func (r *planRun) canonicalWritePathOptional(ctx context.Context, rawPath, user string) (string, bool, error) {
	return r.canonicalWritePathMode(ctx, rawPath, user, false)
}

func (r *planRun) canonicalWritePathMode(ctx context.Context, rawPath, user string, strict bool) (string, bool, error) {
	if rawPath == "" {
		return "", true, nil
	}
	clean := filepath.Clean(rawPath)
	key := clean + "\x00" + user
	if real, ok := r.writeCanon[key]; ok {
		return real, true, nil
	}
	pre := domain.Precondition{Kind: "write_path", Target: clean, User: user}
	res, err := r.p.read(ctx, r.task, target.PreconditionCommand(pre).Argv, nil)
	if err != nil {
		return "", false, fmt.Errorf("planner: resolve write path %s: %w", clean, err)
	}
	if res.TimedOut {
		return "", false, fmt.Errorf("planner: resolve write path %s: timed out", clean)
	}
	if res.ExitCode != 0 {
		if !strict {
			return clean, false, nil
		}
		return "", false, fmt.Errorf("planner: resolve write path %s: exit %d: %s",
			clean, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	out := strings.TrimRight(string(res.Stdout), "\r\n")
	if !filepath.IsAbs(out) {
		if !strict {
			return clean, false, nil
		}
		return "", false, fmt.Errorf("planner: resolve write path %s: invalid path %q", clean, out)
	}
	real := filepath.Clean(out)
	r.writeCanon[key] = real
	return real, true, nil
}

// expandCommandPaths добавляет к путям записи их канонические цели: запись через
// симлинк в PATH-каталог или защищённый файл не должна обходить проверки.
func (r *planRun) expandCommandPaths(ctx context.Context, items []collectedPath, user string) ([]collectedPath, error) {
	out := make([]collectedPath, 0, len(items)*2)
	for _, item := range items {
		if item.path == "" {
			continue
		}
		clean := filepath.Clean(item.path)
		out = append(out, collectedPath{path: clean, content: item.content, candidate: item.candidate})
		var real string
		resolved := true
		if item.candidate {
			var err error
			real, resolved, err = r.canonicalWritePathOptional(ctx, clean, user)
			if err != nil {
				return nil, err
			}
		} else {
			var err error
			real, err = r.canonicalWritePath(ctx, clean, user)
			if err != nil {
				return nil, err
			}
		}
		if resolved && real != "" && real != clean {
			out = append(out, collectedPath{path: real, content: item.content, candidate: item.candidate})
		}
	}
	return out, nil
}

func (r *planRun) targetCwd(ctx context.Context) (string, error) {
	if r.cwdRead {
		if !r.cwdKnown {
			return "", errors.New("planner: target cwd is unknown")
		}
		return r.cwd, nil
	}
	r.cwdRead = true
	res, err := r.p.read(ctx, r.task, []string{"pwd"}, nil)
	if err != nil {
		return "", fmt.Errorf("planner: resolve target cwd: %w", err)
	}
	if res.TimedOut {
		return "", errors.New("planner: resolve target cwd: timed out")
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("planner: resolve target cwd: exit %d: %s",
			res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	cwd := strings.TrimRight(string(res.Stdout), "\r\n")
	if cwd == "" || !strings.HasPrefix(cwd, "/") {
		return "", fmt.Errorf("planner: resolve target cwd: invalid path %q", cwd)
	}
	r.cwd = filepath.Clean(cwd)
	r.cwdKnown = true
	return r.cwd, nil
}

// Prepare static: гейт, разбор argv и проверка границ без чтения таргета, кроме cwd.
func (r *planRun) staticCommand(ctx context.Context, argv []string, stdin string) (gate.CommandAnalysis, error) {
	line := target.CommandLine(argv)
	res := r.p.classifier.Classify(line)
	if res.Class == gate.Forbidden && !scriptBoundaryRule(res.Rule) {
		return gate.CommandAnalysis{}, &RuleError{
			Rule: res.Rule, Class: res.Class, Subject: "command " + line, Cause: res.Cause,
		}
	}
	cwd := ""
	if r.cwdKnown {
		cwd = r.cwd
	}
	analysis := r.p.classifier.AnalyzeCommand(argv, stdin, cwd)
	if analysis.NeedsCwd && !r.cwdKnown {
		resolved, err := r.targetCwd(ctx)
		if err != nil {
			return gate.CommandAnalysis{}, err
		}
		analysis = r.p.classifier.AnalyzeCommand(argv, stdin, resolved)
	}
	if len(analysis.Reasons) > 0 {
		return analysis, scriptActionError(analysis.Reasons)
	}
	if err := r.p.checkCommandSensitiveReads(domain.Action{
		Command: &domain.CommandAction{Argv: argv, Stdin: stdin},
	}, analysis); err != nil {
		return analysis, err
	}
	analysis, err := r.resolveReadAliases(ctx, analysis, line)
	if err != nil {
		return analysis, err
	}
	if res.Class == gate.Forbidden {
		cause := res.Cause
		if cause == "" {
			cause = res.Rule
		}
		return analysis, fmt.Errorf("script_action_required: %s", cause)
	}
	if analysis.Lookup {
		return analysis, errors.New("script_action_required: command performs lookup only")
	}
	if len(analysis.Executables) == 0 {
		return analysis, errors.New("script_action_required: command has no executable")
	}
	return analysis, nil
}

func (r *planRun) readIdentity(ctx context.Context, path, user string) (target.WriteIdentity, error) {
	value, err := target.ReadPreconditionValue(
		ctx,
		taskReader{p: r.p, task: r.task},
		domain.Precondition{Kind: "write_identity", Target: path, User: user},
	)
	if err != nil {
		return target.WriteIdentity{}, fmt.Errorf("planner: read identity %s: %w", path, err)
	}
	identity, ok := target.ParseWriteIdentity(value)
	if !ok {
		return target.WriteIdentity{}, fmt.Errorf(
			"planner: read identity %s: unexpected value %q", path, value,
		)
	}
	return identity, nil
}

// resolveReadAliases раскрывает статические read-пути команды, чтобы симлинк-алиас
// чувствительного файла не скрывал secret_read/forbid в предпросмотре плана.
func (r *planRun) resolveReadAliases(
	ctx context.Context,
	analysis gate.CommandAnalysis,
	line string,
) (gate.CommandAnalysis, error) {
	if len(analysis.Reads) == 0 {
		return analysis, nil
	}
	sensitive := append([]string(nil), analysis.SensitiveReads...)
	for _, item := range analysis.Reads {
		if r.p.classifier.SensitiveReadPath(item.Path).Class != gate.Read {
			continue
		}
		canonical, err := r.canonicalWritePath(ctx, item.Path, item.User)
		if err != nil {
			return analysis, fmt.Errorf("planner: resolve read path %s: %w", item.Path, err)
		}
		if canonical != item.Path {
			res := r.p.classifier.SensitiveReadPath(canonical)
			switch res.Class {
			case gate.Forbidden:
				return analysis, &RuleError{
					Rule: res.Rule, Class: res.Class, Subject: "command " + line, Cause: res.Cause,
				}
			case gate.Mutate:
				if !slices.Contains(sensitive, res.Cause) {
					sensitive = append(sensitive, res.Cause)
				}
				continue
			}
		}
		identity, err := r.readIdentity(ctx, item.Path, item.User)
		if err != nil {
			return analysis, err
		}
		if identity.MultiLink() {
			return analysis, fmt.Errorf("script_action_required: read path %s has multiple links", item.Path)
		}
	}
	analysis.SensitiveReads = sensitive
	return analysis, nil
}

func scriptActionError(reasons []string) error {
	if len(reasons) == 0 {
		return errors.New("script_action_required: command is not provable")
	}
	return fmt.Errorf("script_action_required: %s", strings.Join(reasons, "; "))
}

func scriptBoundaryRule(rule string) bool {
	switch rule {
	case "unprovable-interpreter", "unprovable-loader", "unprovable-script",
		"unprovable-shell-script", "unprovable-shell-flags", "unprovable-shell-body",
		"unprovable-eval", "unprovable-source", "unprovable-trap", "unprovable-alias",
		"unprovable-enable", "unprovable-bind", "unprovable-xargs", "unprovable-parallel",
		"unprovable-find", "wrapper-sudo-shell", "wrapper-sudo-interactive",
		"wrapper-sudo-edit", "forbidden-sed-exec", "forbidden-sed-write",
		"forbidden-sed-script", "forbidden-shell-builtin":
		return true
	}
	return false
}

type binaryInfo struct {
	Ref       gate.CommandExecutable
	Approved  string // путь, который попадёт в ResolvedArgv
	Canonical string // readlink -f
	SHA256    string
	Inode     string // dev:ino
	Mode      string // octal
}

func (r *planRun) resolveCommandSlots(
	ctx context.Context,
	analysis gate.CommandAnalysis,
	known []knownPath,
	needHash bool,
) ([]binaryInfo, error) {
	// Дешёвый префильтр по известным путям до любых чтений target: literal путь или basename.
	if err := precheckKnown(analysis.Executables, known); err != nil {
		return nil, err
	}
	infos := make([]binaryInfo, 0, len(analysis.Executables))
	for _, ref := range analysis.Executables {
		info, err := r.resolveOneExecutable(ctx, ref, known, needHash)
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func precheckKnown(execs []gate.CommandExecutable, known []knownPath) error {
	for _, ref := range execs {
		raw := ref.Argv0
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "/") {
			for _, k := range known {
				if k.base != "" && k.base == raw {
					return fmt.Errorf("script_action_required: command %s matches written path %s", raw, k.path)
				}
			}
			continue
		}
		if !filepath.IsAbs(raw) {
			continue
		}
		clean := filepath.Clean(raw)
		for _, k := range known {
			if clean == k.path {
				return fmt.Errorf("script_action_required: command %s matches written path %s", raw, k.path)
			}
		}
	}
	return nil
}

func (r *planRun) resolveOneExecutable(
	ctx context.Context,
	ref gate.CommandExecutable,
	known []knownPath,
	needHash bool,
) (binaryInfo, error) {
	candidate, err := r.locateExecutable(ctx, ref)
	if err != nil {
		return binaryInfo{}, err
	}
	if err := r.rejectWrittenPath(ctx, known, candidate, "", "", ref.Argv0, false); err != nil {
		return binaryInfo{}, err
	}
	canonical, err := r.readCanonical(ctx, candidate)
	if err != nil {
		return binaryInfo{}, err
	}
	if err := r.rejectWrittenPath(ctx, known, candidate, canonical, "", ref.Argv0, true); err != nil {
		return binaryInfo{}, err
	}
	info, err := r.readBinaryInfo(ctx, candidate, canonical)
	if err != nil {
		return binaryInfo{}, err
	}
	info.Ref = ref
	if err := r.rejectWrittenPath(ctx, known, candidate, canonical, info.Inode, ref.Argv0, true); err != nil {
		return binaryInfo{}, err
	}
	if needHash {
		sum, err := r.readBinarySHA256(ctx, canonical, binaryRejectError(candidate, canonical))
		if err != nil {
			return binaryInfo{}, err
		}
		info.SHA256 = sum
	}
	return info, nil
}

func (r *planRun) rejectWrittenPath(
	ctx context.Context,
	known []knownPath,
	candidate, canonical, inode, arg0 string,
	withMeta bool,
) error {
	conflict, err := r.knownConflict(ctx, known, candidate, canonical, inode, arg0, withMeta)
	if err != nil {
		return err
	}
	if conflict == "" {
		return nil
	}
	return fmt.Errorf("script_action_required: command %s matches written path %s", arg0, conflict)
}

// readBinaryInfo читает и проверяет тип, режим, inode и ELF-заголовок бинарника.
func (r *planRun) readBinaryInfo(ctx context.Context, candidate, canonical string) (binaryInfo, error) {
	reject := binaryRejectError(candidate, canonical)
	kind, mode, inode, err := r.readBinaryStat(ctx, canonical, reject)
	if err != nil {
		return binaryInfo{}, err
	}
	if kind != target.ExpectedRegularFile || mode&0o111 == 0 {
		return binaryInfo{}, reject
	}
	if err := r.readELFMagic(ctx, canonical, reject); err != nil {
		return binaryInfo{}, err
	}
	return binaryInfo{
		Approved:  candidate,
		Canonical: canonical,
		Inode:     inode,
		Mode:      fmt.Sprintf("%o", mode),
	}, nil
}

func (r *planRun) locateExecutable(ctx context.Context, ref gate.CommandExecutable) (string, error) {
	arg0 := ref.Argv0
	ctxRef := ref.Context
	if strings.Contains(arg0, "/") {
		return r.explicitExecutablePath(ctx, arg0, ctxRef.Cwd)
	}
	if ctxRef.PathAmbiguous {
		return "", fmt.Errorf("script_action_required: PATH for %s is ambiguous", arg0)
	}
	search := ""
	if ctxRef.PathMode == "default" {
		search = strings.Join(ctxRef.DefaultPath, ":")
	}
	res, err := r.p.read(ctx, r.task, executableLookupArgv(ctxRef, arg0, search), nil)
	if err != nil {
		return "", fmt.Errorf("planner: resolve command %s: %w", arg0, err)
	}
	if res.TimedOut {
		return "", fmt.Errorf("planner: resolve command %s: timed out", arg0)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("script_action_required: command %s not found in PATH", arg0)
	}
	found := firstLine(string(res.Stdout))
	if found == "" {
		return "", fmt.Errorf("script_action_required: command %s not found in PATH", arg0)
	}
	if filepath.IsAbs(found) {
		return filepath.Clean(found), nil
	}
	return r.targetPath(ctx, ctxRef.Cwd, found)
}

func (r *planRun) explicitExecutablePath(ctx context.Context, arg0, cwd string) (string, error) {
	if filepath.IsAbs(arg0) {
		return filepath.Clean(arg0), nil
	}
	return r.targetPath(ctx, cwd, arg0)
}

// targetPath делает путь команды абсолютным относительно cwd target.
func (r *planRun) targetPath(ctx context.Context, base, raw string) (string, error) {
	if base == "" {
		var err error
		base, err = r.targetCwd(ctx)
		if err != nil {
			return "", err
		}
	}
	return filepath.Clean(filepath.Join(base, raw)), nil
}

// executableLookupArgv строит контрактный вызов sh -c с sudo-префиксом слота.
func executableLookupArgv(ctxRef gate.CommandContext, arg0, search string) []string {
	argv := []string{shellInterpreter, "-c", pathLookupScript, "_", arg0, search}
	if !ctxRef.Sudo {
		return argv
	}
	prefix := []string{"sudo", "-n"}
	if ctxRef.PreserveEnv {
		prefix = append(prefix, "-E")
	}
	if ctxRef.User != "" {
		prefix = append(prefix, "-u", ctxRef.User)
	}
	if ctxRef.Group != "" {
		prefix = append(prefix, "-g", ctxRef.Group)
	}
	return append(prefix, argv...)
}

func firstLine(out string) string {
	out = strings.TrimRight(out, "\r\n")
	if idx := strings.IndexByte(out, '\n'); idx >= 0 {
		out = out[:idx]
	}
	return strings.TrimSpace(out)
}

func (r *planRun) readCanonical(ctx context.Context, candidate string) (string, error) {
	res, err := r.p.read(ctx, r.task, []string{"readlink", "-f", "--", candidate}, nil)
	if err != nil {
		return "", fmt.Errorf("planner: resolve command path %s: %w", candidate, err)
	}
	if res.TimedOut {
		return "", fmt.Errorf("planner: resolve command path %s: timed out", candidate)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("script_action_required: scripts are disabled; cannot execute %s", candidate)
	}
	canonical := strings.TrimRight(string(res.Stdout), "\r\n")
	if canonical == "" || !filepath.IsAbs(canonical) {
		return "", fmt.Errorf("script_action_required: scripts are disabled; cannot execute %s", candidate)
	}
	return filepath.Clean(canonical), nil
}

func binaryRejectError(candidate, canonical string) error {
	if candidate == canonical {
		return fmt.Errorf("script_action_required: scripts are disabled; cannot execute %s", candidate)
	}
	return fmt.Errorf("script_action_required: scripts are disabled; cannot execute %s (resolves to %s)", candidate, canonical)
}

func (r *planRun) readBinaryStat(ctx context.Context, path string, reject error) (string, uint32, string, error) {
	res, err := r.p.read(ctx, r.task, []string{"stat", "-c", "%F %a %d %i", "--", path}, nil)
	if err != nil {
		return "", 0, "", fmt.Errorf("planner: inspect command path %s: %w", path, err)
	}
	if res.TimedOut {
		return "", 0, "", fmt.Errorf("planner: inspect command path %s: timed out", path)
	}
	if res.ExitCode != 0 {
		return "", 0, "", reject
	}
	kind, mode, inode, ok := parseBinaryStat(string(res.Stdout))
	if !ok {
		return "", 0, "", reject
	}
	return kind, mode, inode, nil
}

func parseBinaryStat(out string) (string, uint32, string, bool) {
	tokens := strings.Fields(strings.TrimSpace(out))
	if len(tokens) < 4 {
		return "", 0, "", false
	}
	inode := tokens[len(tokens)-2] + ":" + tokens[len(tokens)-1]
	mode, err := strconv.ParseUint(tokens[len(tokens)-3], 8, 32)
	if err != nil {
		return "", 0, "", false
	}
	kind := target.NormalizeStatType(strings.Join(tokens[:len(tokens)-3], " "))
	return kind, uint32(mode), inode, true
}

func (r *planRun) readELFMagic(ctx context.Context, path string, reject error) error {
	res, err := r.p.read(ctx, r.task, []string{"head", "-c", "4", "--", path}, nil)
	if err != nil {
		return fmt.Errorf("planner: inspect command path %s: %w", path, err)
	}
	if res.TimedOut {
		return fmt.Errorf("planner: inspect command path %s: timed out", path)
	}
	if res.ExitCode != 0 || !bytes.Equal(res.Stdout, []byte{0x7f, 'E', 'L', 'F'}) {
		return reject
	}
	return nil
}

func (r *planRun) readBinarySHA256(ctx context.Context, path string, reject error) (string, error) {
	res, err := r.p.read(ctx, r.task, []string{"sha256sum", "--", path}, nil)
	if err != nil {
		return "", fmt.Errorf("planner: inspect command path %s: %w", path, err)
	}
	if res.TimedOut {
		return "", fmt.Errorf("planner: inspect command path %s: timed out", path)
	}
	if res.ExitCode != 0 {
		return "", reject
	}
	fields := strings.Fields(string(res.Stdout))
	if len(fields) == 0 {
		return "", reject
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != 64 {
		return "", reject
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", reject
	}
	return sum, nil
}

type knownPath struct {
	path    string
	base    string
	content bool
}

func makeKnownPaths(paths []collectedPath) []knownPath {
	out := make([]knownPath, 0, len(paths))
	index := make(map[string]int, len(paths))
	for _, item := range paths {
		if item.path == "" {
			continue
		}
		clean := filepath.Clean(item.path)
		if pos, ok := index[clean]; ok {
			out[pos].content = out[pos].content || item.content
			continue
		}
		index[clean] = len(out)
		out = append(out, knownPath{path: clean, base: filepath.Base(clean), content: item.content})
	}
	return out
}

func (r *planRun) knownConflict(
	ctx context.Context,
	known []knownPath,
	candidate, canonical, inode, arg0 string,
	withMeta bool,
) (string, error) {
	if len(known) == 0 {
		return "", nil
	}
	if conflict := directKnownConflict(known, candidate, canonical, arg0); conflict != "" {
		return conflict, nil
	}
	if !withMeta {
		return "", nil
	}
	return r.metaKnownConflict(ctx, known, candidate, canonical, inode)
}

func directKnownConflict(known []knownPath, candidate, canonical, arg0 string) string {
	bare := ""
	if arg0 != "" && !strings.Contains(arg0, "/") {
		bare = arg0
	}
	for _, k := range known {
		if candidate == k.path || (canonical != "" && canonical == k.path) {
			return k.path
		}
		if bare != "" && bare == k.base {
			return k.path
		}
	}
	return ""
}

func (r *planRun) metaKnownConflict(
	ctx context.Context,
	known []knownPath,
	candidate, canonical, inode string,
) (string, error) {
	for _, k := range known {
		meta, err := r.resolveKnownMeta(ctx, k.path)
		if err != nil {
			return "", err
		}
		if !meta.ok {
			continue
		}
		if candidate == meta.real || (canonical != "" && canonical == meta.real) {
			return k.path, nil
		}
		if inode != "" && meta.inode == inode {
			return k.path + " (inode)", nil
		}
	}
	return "", nil
}

func (r *planRun) resolveKnownMeta(ctx context.Context, knownPath string) (knownMeta, error) {
	if meta, ok := r.knownMeta[knownPath]; ok {
		return meta, nil
	}
	meta, err := r.readKnownMeta(ctx, knownPath)
	if err != nil {
		return knownMeta{}, err
	}
	r.knownMeta[knownPath] = meta
	return meta, nil
}

func (r *planRun) readKnownMeta(ctx context.Context, knownPath string) (knownMeta, error) {
	res, err := r.p.read(ctx, r.task, []string{"readlink", "-f", "--", knownPath}, nil)
	if err != nil {
		return knownMeta{}, fmt.Errorf("planner: resolve written path %s: %w", knownPath, err)
	}
	if res.TimedOut {
		return knownMeta{}, fmt.Errorf("planner: resolve written path %s: timed out", knownPath)
	}
	if res.ExitCode != 0 {
		return knownMeta{}, nil
	}
	real := strings.TrimRight(string(res.Stdout), "\r\n")
	if real == "" {
		return knownMeta{}, nil
	}
	meta := knownMeta{real: filepath.Clean(real)}
	inode, ok, err := r.readKnownInode(ctx, knownPath, meta.real)
	if err != nil {
		return knownMeta{}, err
	}
	if ok {
		meta.inode = inode
		meta.ok = true
	}
	return meta, nil
}

func (r *planRun) readKnownInode(ctx context.Context, knownPath, real string) (string, bool, error) {
	res, err := r.p.read(ctx, r.task, []string{"stat", "-c", "%d:%i", "--", real}, nil)
	if err != nil {
		return "", false, fmt.Errorf("planner: inspect written path %s: %w", knownPath, err)
	}
	if res.TimedOut {
		return "", false, fmt.Errorf("planner: inspect written path %s: timed out", knownPath)
	}
	if res.ExitCode != 0 {
		return "", false, nil
	}
	fields := strings.Fields(string(res.Stdout))
	if len(fields) == 0 {
		return "", false, nil
	}
	return fields[0], true, nil
}

func (r *planRun) buildPreconditions(
	ctx context.Context,
	infos []binaryInfo,
	effective []string,
	writablePre []domain.Precondition,
) ([]domain.Precondition, error) {
	pre := make([]domain.Precondition, 0, len(infos)*4+2+len(writablePre))
	for _, info := range infos {
		pre = append(pre,
			domain.Precondition{Kind: "binary_path", Target: info.Approved, Expected: info.Canonical, OK: true},
			domain.Precondition{Kind: "binary_sha256", Target: info.Canonical, Expected: info.SHA256, OK: true},
			domain.Precondition{Kind: "binary_inode", Target: info.Canonical, Expected: info.Inode, OK: true},
			domain.Precondition{Kind: "binary_mode", Target: info.Canonical, Expected: info.Mode, OK: true},
		)
	}
	unitPre := inferCommandPreconditions(effective)
	if len(unitPre) > 0 {
		checked, err := target.EvaluatePreconditions(ctx, taskReader{p: r.p, task: r.task}, unitPre)
		if err != nil {
			return nil, err
		}
		if failed := failedPreconditions(checked); len(failed) > 0 {
			return nil, &PreconditionError{Preconditions: failed}
		}
		pre = append(pre, checked...)
	}
	pre = append(pre, writablePre...)
	return pre, nil
}

func buildResolvedArgv(original []string, infos []binaryInfo) []string {
	resolved := append([]string(nil), original...)
	for _, info := range infos {
		if info.Ref.ArgvIndex >= 0 && info.Ref.ArgvIndex < len(resolved) {
			resolved[info.Ref.ArgvIndex] = info.Approved
		}
	}
	return resolved
}
