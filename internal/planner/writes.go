// writes.go: проверки путей записи command, writable-предусловия и теги риска.
package planner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type commandWrites struct {
	paths    []string
	writable []domain.Precondition
	writePre []domain.Precondition
	riskTags []string
}

// путь, известный плану; content отмечает запись содержимого/удаление,
// а не только смену прав (chmod/chown/chgrp), candidate — спекулятивный путь
// dest/basename(src), который существует не всегда.
type collectedPath struct {
	path      string
	content   bool
	candidate bool
}

func isContentOp(op string) bool {
	switch op {
	case "chmod", "chown", "chgrp":
		return false
	}
	return true
}

func analysisCollectedPaths(analysis gate.CommandAnalysis) []collectedPath {
	var out []collectedPath
	for _, t := range analysis.Targets {
		content := isContentOp(t.Op)
		if t.Path != "" {
			out = append(out, collectedPath{path: t.Path, content: content})
		}
		for _, c := range t.Candidates {
			if c != "" {
				out = append(out, collectedPath{path: c, content: content, candidate: true})
			}
		}
	}
	return out
}

func sortedUniquePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		if raw == "" {
			continue
		}
		clean := filepath.Clean(raw)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

func pathWithinDir(clean, root string) bool {
	root = filepath.Clean(root)
	clean = filepath.Clean(clean)
	if root == "/" {
		return clean == "/"
	}
	return clean == root || strings.HasPrefix(clean, root+"/")
}

func targetHasFromStdin(analysis gate.CommandAnalysis) bool {
	for _, t := range analysis.Targets {
		if t.FromStdin {
			return true
		}
	}
	return false
}

func skipWritable(t gate.WriteTarget) bool {
	switch t.Op {
	case "chmod", "chown", "chgrp":
		return true
	}
	return false
}

func effectivePreconditionUser(ctx gate.CommandContext) string {
	if !ctx.Sudo {
		return ""
	}
	return ctx.User
}

func (p *Planner) prepareCommandWrites(
	ctx context.Context,
	run *planRun,
	action domain.Action,
	analysis gate.CommandAnalysis,
	known []knownPath,
	full bool,
) (commandWrites, error) {
	var out commandWrites
	if action.Repeat > 1 && len(analysis.Targets) > 0 {
		return out, errors.New("script_action_required: repeat > 1 is not allowed for a write action")
	}
	if err := p.checkCommandSensitiveReads(action, analysis); err != nil {
		return out, err
	}
	allPaths, canon, err := collectCommandWritePaths(ctx, run, analysis)
	if err != nil {
		return out, err
	}
	if err := p.classifyWritePaths(allPaths, target.CommandLine(action.Command.Argv)); err != nil {
		return out, err
	}
	if err := p.checkLinkSources(ctx, run, analysis, known); err != nil {
		return out, err
	}
	if err := checkChmodExecutableWrites(analysis, known, canon); err != nil {
		return out, err
	}
	writable, err := p.commandWritablePreconditions(ctx, run, analysis)
	if err != nil {
		return out, err
	}
	out.writable = writable
	if err := p.checkExecDirWrites(allPaths); err != nil {
		return out, err
	}
	writePre, err := p.commandWriteIntegrity(ctx, run, analysis)
	if err != nil {
		return out, err
	}
	out.writePre = writePre
	if !full {
		return out, nil
	}
	exists, err := p.writePathsExist(ctx, run, allPaths)
	if err != nil {
		return out, err
	}
	out.riskTags = commandWriteRiskTags(analysis, canon, exists)
	if len(analysis.SensitiveReads) > 0 {
		out.riskTags = dedupeStrings(append(out.riskTags, "secret_read"))
	}
	out.paths = allPaths
	return out, nil
}

func collectCommandWritePaths(
	ctx context.Context,
	run *planRun,
	analysis gate.CommandAnalysis,
) ([]string, map[string]string, error) {
	user := effectivePreconditionUser(analysis.Context)
	strict := make(map[string]bool)
	var paths []string
	for _, item := range analysisCollectedPaths(analysis) {
		if item.path == "" {
			continue
		}
		clean := filepath.Clean(item.path)
		if _, seen := strict[clean]; !seen {
			paths = append(paths, clean)
			strict[clean] = !item.candidate
		} else if !item.candidate {
			strict[clean] = true
		}
	}
	paths = sortedUniquePaths(paths)
	canon := make(map[string]string, len(paths))
	allPaths := append([]string(nil), paths...)
	for _, path := range paths {
		var real string
		var err error
		if strict[path] {
			real, err = run.canonicalWritePath(ctx, path, user)
		} else {
			real, _, err = run.canonicalWritePathOptional(ctx, path, user)
		}
		if err != nil {
			return nil, nil, err
		}
		canon[path] = real
		if real != "" && real != path {
			allPaths = append(allPaths, real)
		}
	}
	return sortedUniquePaths(allPaths), canon, nil
}

// checkCommandSensitiveReads отклоняет чтение чувствительного пути с режимом forbid.
func (p *Planner) checkCommandSensitiveReads(action domain.Action, analysis gate.CommandAnalysis) error {
	if len(analysis.SensitiveReads) == 0 {
		return nil
	}
	subject := "command"
	if action.Command != nil {
		subject = "command " + target.CommandLine(action.Command.Argv)
	}
	for _, path := range analysis.SensitiveReads {
		res := p.classifier.SensitiveReadPath(path)
		if res.Class == gate.Forbidden {
			return &RuleError{Rule: res.Rule, Class: res.Class, Subject: subject, Cause: res.Cause}
		}
	}
	return nil
}

func (p *Planner) classifyWritePaths(allPaths []string, line string) error {
	for _, path := range allPaths {
		res := p.classifier.ClassifyFileWritePath(path)
		if res.Class != gate.Mutate {
			return &RuleError{
				Rule: res.Rule, Class: res.Class, Subject: "command " + line, Cause: res.Cause,
			}
		}
	}
	return nil
}

func checkChmodExecutableWrites(analysis gate.CommandAnalysis, known []knownPath, canon map[string]string) error {
	for _, t := range analysis.Targets {
		if t.Op != "chmod" || !t.Executable {
			continue
		}
		clean := filepath.Clean(t.Path)
		if knownContentContains(known, clean) || (canon[clean] != "" && knownContentContains(known, canon[clean])) {
			return fmt.Errorf("script_action_required: chmod adds execute bit to written path %s", t.Path)
		}
	}
	return nil
}

func (p *Planner) commandWritablePreconditions(
	ctx context.Context,
	run *planRun,
	analysis gate.CommandAnalysis,
) ([]domain.Precondition, error) {
	user := effectivePreconditionUser(analysis.Context)
	var writable []domain.Precondition
	seenWritable := map[string]bool{}
	for _, t := range analysis.Targets {
		if skipWritable(t) || t.Path == "" {
			continue
		}
		key := t.Path + "\x00" + user
		if seenWritable[key] {
			continue
		}
		seenWritable[key] = true
		writable = append(writable, domain.Precondition{
			Kind: "writable", Target: t.Path, Expected: target.ExpectedWritable, User: user,
		})
	}
	if len(writable) == 0 {
		return nil, nil
	}
	checked, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: run.task}, writable)
	if err != nil {
		return nil, err
	}
	if failed := failedPreconditions(checked); len(failed) > 0 {
		return nil, &PreconditionError{Preconditions: failed}
	}
	return checked, nil
}

func (p *Planner) checkExecDirWrites(allPaths []string) error {
	execDirs := p.classifier.ExecDirs()
	for _, path := range allPaths {
		for _, dir := range execDirs {
			if pathWithinDir(path, dir) {
				return fmt.Errorf("script_action_required: command writes into PATH directory: %s", path)
			}
		}
	}
	return nil
}

func (p *Planner) writePathsExist(ctx context.Context, run *planRun, allPaths []string) (map[string]bool, error) {
	exists := make(map[string]bool, len(allPaths))
	for _, path := range allPaths {
		ok, err := p.pathExists(ctx, run.task, path)
		if err != nil {
			return nil, err
		}
		exists[path] = ok
	}
	return exists, nil
}

// commandRiskFlags собирает признаки риска записи при обходе целей command.
type commandRiskFlags struct {
	newFile     bool
	overwrite   bool
	configWrite bool
	executable  bool
}

func (f *commandRiskFlags) checkPath(raw string, canon map[string]string, exists map[string]bool) {
	if raw == "" {
		return
	}
	clean := filepath.Clean(raw)
	for _, path := range []string{clean, canon[clean]} {
		if path == "" {
			continue
		}
		if exists[path] {
			f.overwrite = true
		} else {
			f.newFile = true
		}
		if isConfigWritePath(path) {
			f.configWrite = true
		}
	}
}

func commandWriteRiskTags(
	analysis gate.CommandAnalysis,
	canon map[string]string,
	exists map[string]bool,
) []string {
	tags := append([]string(nil), commandRiskTags(analysis.Effective)...)
	var flags commandRiskFlags
	for _, t := range analysis.Targets {
		if !skipWritable(t) {
			flags.checkPath(t.Path, canon, exists)
			for _, candidate := range t.Candidates {
				flags.checkPath(candidate, canon, exists)
			}
		} else if t.Path != "" {
			clean := filepath.Clean(t.Path)
			if isConfigWritePath(clean) || (canon[clean] != "" && isConfigWritePath(canon[clean])) {
				flags.configWrite = true
			}
		}
		if t.Executable {
			flags.executable = true
		}
	}
	if flags.newFile {
		tags = append(tags, "new_file")
	}
	if flags.overwrite {
		tags = append(tags, "file_overwrite")
	}
	if flags.configWrite {
		tags = append(tags, "config_write")
	}
	if flags.executable {
		tags = append(tags, "executable_write")
	}
	return dedupeStrings(tags)
}

func (p *Planner) pathExists(ctx context.Context, task domain.TaskID, path string) (bool, error) {
	res, err := p.read(ctx, task, []string{"stat", "-c", "%F", "--", path}, nil)
	if err != nil {
		return false, fmt.Errorf("planner: inspect write path %s: %w", path, err)
	}
	if res.TimedOut {
		return false, fmt.Errorf("planner: inspect write path %s: timed out", path)
	}
	return res.ExitCode == 0, nil
}

func isConfigWritePath(path string) bool {
	clean := filepath.Clean(path)
	for _, root := range configWriteRoots {
		if clean == root || strings.HasPrefix(clean, root+"/") {
			return true
		}
	}
	return false
}

func knownContentContains(known []knownPath, path string) bool {
	clean := filepath.Clean(path)
	for _, k := range known {
		if k.content && k.path == clean {
			return true
		}
	}
	return false
}

func dedupeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// checkFileWriteWritable проверяет право записи file_write от текущего или явно заданного пользователя.
func (p *Planner) checkFileWriteWritable(ctx context.Context, run *planRun, filePath, user string) error {
	pre := []domain.Precondition{{
		Kind: "writable", Target: filePath, Expected: target.ExpectedWritable, User: user,
	}}
	checked, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: run.task}, pre)
	if err != nil {
		if user != "" {
			return &PreconditionError{Preconditions: []domain.Precondition{{Kind: "writable", Target: filePath, Expected: target.ExpectedWritable, User: user}}}
		}
		return err
	}
	if failed := failedPreconditions(checked); len(failed) > 0 {
		return &PreconditionError{Preconditions: failed}
	}
	return nil
}
