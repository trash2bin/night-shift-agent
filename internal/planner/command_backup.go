// command_backup.go: бэкапы, diff и предусловия содержимого для файловых command.
package planner

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type commandBackupRecord struct {
	path      string
	op        string
	command   string
	fromStdin bool
	link      bool
	candidate bool
	primary   bool
	exists    bool
	sensitive bool
	old       []byte
}

type commandBackupResult struct {
	backups         []domain.BackupPreview
	newTargets      []string
	preconditions   []domain.Precondition
	diff            string
	diffUnavailable bool
}

func isContentBackupOp(op string) bool {
	switch op {
	case "chmod", "chown", "chgrp", "mkdir", "touch":
		return false
	}
	return isContentOp(op)
}

func isNewTargetOp(op string) bool {
	switch op {
	case "write", "install", "move", "patch", "link", "truncate":
		return true
	}
	return false
}

func commandBackupPath(root string, task domain.TaskID, planSeq, actionIndex, targetIndex int) string {
	return filepath.Join(root, string(task), strconv.Itoa(planSeq), strconv.Itoa(actionIndex),
		strconv.Itoa(targetIndex), "original")
}

func (p *Planner) commandBackupTargets(analysis gate.CommandAnalysis) []commandBackupRecord {
	records := make(map[string]commandBackupRecord)
	for _, t := range analysis.Targets {
		if !isContentBackupOp(t.Op) {
			continue
		}
		add := func(raw string, candidate bool) {
			if raw == "" {
				return
			}
			clean := filepath.Clean(raw)
			if _, seen := records[clean]; seen {
				return
			}
			records[clean] = commandBackupRecord{
				path: clean, op: t.Op, command: t.Command, fromStdin: t.FromStdin,
				link: t.LinkKind != "", candidate: candidate, primary: !candidate,
			}
		}
		add(t.Path, false)
		for _, candidate := range t.Candidates {
			add(candidate, true)
		}
	}
	paths := make([]string, 0, len(records))
	for path := range records {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := make([]commandBackupRecord, 0, len(paths))
	for _, path := range paths {
		rec := records[path]
		rec.primary = !rec.candidate
		out = append(out, rec)
	}
	return out
}

func (p *Planner) readCommandTarget(
	ctx context.Context,
	task domain.TaskID,
	argv []string,
	sensitive bool,
) (target.Result, error) {
	if sensitive {
		return p.readRedacted(ctx, task, argv, nil)
	}
	return p.read(ctx, task, argv, nil)
}

func (p *Planner) inspectCommandTarget(
	ctx context.Context,
	task domain.TaskID,
	path, user string,
	sensitive, follow bool,
) (exists bool, kind string, err error) {
	statArgv := []string{"stat", "-c", "%F", "--", path}
	if follow {
		statArgv = []string{"stat", "-L", "-c", "%F", "--", path}
	}
	argv := privilegedReadArgv(user, statArgv)
	res, err := p.readCommandTarget(ctx, task, argv, sensitive)
	if err != nil {
		return false, "", fmt.Errorf("precondition_failed: backup %s: stat: %w", path, err)
	}
	if res.TimedOut {
		return false, "", fmt.Errorf("precondition_failed: backup %s: stat timed out", path)
	}
	if res.Truncated {
		return false, "", fmt.Errorf("precondition_failed: backup %s: stat output truncated", path)
	}
	if res.ExitCode != 0 {
		stderr := strings.TrimSpace(string(res.Stderr))
		if strings.Contains(stderr, statNotFoundMessage) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("precondition_failed: backup %s: cannot stat path: %s", path, stderr)
	}
	return true, target.NormalizeStatType(string(res.Stdout)), nil
}

func (p *Planner) readCommandOriginal(
	ctx context.Context,
	task domain.TaskID,
	path, user string,
	sensitive bool,
) ([]byte, error) {
	argv := privilegedReadArgv(user, []string{"cat", "--", path})
	res, err := p.readCommandTarget(ctx, task, argv, sensitive)
	if err != nil {
		return nil, fmt.Errorf("precondition_failed: backup %s: read: %w", path, err)
	}
	if res.TimedOut {
		return nil, fmt.Errorf("precondition_failed: backup %s: read timed out", path)
	}
	if res.Truncated && res.ExitCode == 0 {
		res, err = p.streamRead(ctx, task, argv, sensitive)
		if err != nil {
			return nil, fmt.Errorf("precondition_failed: backup %s: read: %w", path, err)
		}
		if res.TimedOut {
			return nil, fmt.Errorf("precondition_failed: backup %s: read timed out", path)
		}
		if res.Truncated {
			return nil, fmt.Errorf("precondition_failed: backup %s: read truncated: exceeds backup limit %d bytes", path, p.backupMaxBytes)
		}
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("precondition_failed: backup %s: cannot read original (exit %d): %s",
			path, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return res.Stdout, nil
}

func (p *Planner) isSensitiveTarget(path string) bool {
	res := p.classifier.SensitiveReadPath(path)
	return res.Class != gate.Read
}

func isDirectoryEntryOp(rec commandBackupRecord) bool {
	if rec.link {
		return true
	}
	switch rec.op {
	case "remove", "move", "move-src", "link":
		return true
	}
	return false
}

func followsSymlinkOp(rec commandBackupRecord) bool {
	switch rec.op {
	case "write", "install", "truncate", "shred":
		return true
	}
	return false
}

func (p *Planner) prepareCommandBackups(
	ctx context.Context,
	run *planRun,
	action domain.Action,
	analysis gate.CommandAnalysis,
	planSeq int,
) (commandBackupResult, error) {
	var out commandBackupResult
	if action.Command == nil {
		return out, nil
	}
	user := effectivePreconditionUser(analysis.Context)
	records := p.commandBackupTargets(analysis)
	allRecords := make([]commandBackupRecord, 0, len(records))
	for _, rec := range records {
		sensitive := p.isSensitiveTarget(rec.path)
		exists, kind, err := p.inspectCommandTarget(ctx, run.task, rec.path, user, sensitive, false)
		if err != nil {
			return commandBackupResult{}, err
		}
		if exists && kind == "symbolic link" {
			if isDirectoryEntryOp(rec) {
				continue
			}
			if !followsSymlinkOp(rec) {
				return commandBackupResult{}, fmt.Errorf(
					"precondition_failed: backup %s: target is symbolic link (not a regular file)", rec.path)
			}
			if real, resolved, resolveErr := run.canonicalWritePathOptional(ctx, rec.path, user); resolveErr != nil {
				return commandBackupResult{}, resolveErr
			} else if resolved && p.isSensitiveTarget(real) {
				sensitive = true
			}
			exists, kind, err = p.inspectCommandTarget(ctx, run.task, rec.path, user, sensitive, true)
			if err != nil {
				return commandBackupResult{}, err
			}
			if !exists {
				return commandBackupResult{}, fmt.Errorf(
					"precondition_failed: backup %s: symlink target is missing", rec.path)
			}
		}
		rec.exists = exists
		rec.sensitive = sensitive
		if !exists {
			if rec.primary && isNewTargetOp(rec.op) {
				out.newTargets = append(out.newTargets, rec.path)
				allRecords = append(allRecords, rec)
			}
			continue
		}
		if kind == "directory" && rec.primary && hasCandidatePath(records) {
			continue
		}
		if kind != target.ExpectedRegularFile {
			return commandBackupResult{}, fmt.Errorf(
				"precondition_failed: backup %s: target is %s (not a regular file)", rec.path, kind)
		}
		oldContent, err := p.readCommandOriginal(ctx, run.task, rec.path, user, sensitive)
		if err != nil {
			return commandBackupResult{}, err
		}
		rec.old = oldContent
		sum := sha256Hex(oldContent)
		targetIndex := len(out.backups) + 1
		backupPath := commandBackupPath(p.backupsRoot, run.task, planSeq, action.Index, targetIndex)
		if err := p.writeBackup(run.task, backupPath, oldContent, sum); err != nil {
			return commandBackupResult{}, fmt.Errorf("precondition_failed: backup %s: %w", rec.path, err)
		}
		out.backups = append(out.backups, domain.BackupPreview{
			Target: rec.path, Backup: backupPath, SizeBefore: len(oldContent), SHA256Before: sum,
		})
		out.preconditions = append(out.preconditions, domain.Precondition{
			Kind: "content_sha256", Target: rec.path, Expected: sum, OK: true, User: user,
		})
		allRecords = append(allRecords, rec)
	}
	if len(out.backups) == 0 && len(out.newTargets) == 0 {
		return out, nil
	}

	diffs := make([]string, 0, len(allRecords))
	for _, rec := range allRecords {
		newContent, known := p.commandTargetNewContent(ctx, run.task, action, analysis, rec)
		if !known {
			out.diffUnavailable = true
			continue
		}
		var part string
		switch {
		case rec.exists && rec.sensitive:
			part = redactedDiff(rec.path, newContent)
		case rec.exists:
			part = unifiedDiff(rec.path, rec.old, newContent)
		case rec.sensitive:
			part = redactedDiff(rec.path, newContent)
		default:
			part = unifiedDiff(rec.path, nil, newContent)
		}
		if part != "" {
			if len(diffs) > 0 {
				diffs = append(diffs, "")
			}
			diffs = append(diffs, strings.TrimRight(part, "\n"))
		}
	}
	out.diff = strings.Join(diffs, "\n")
	if len(diffs) > 0 && !strings.HasSuffix(out.diff, "\n") {
		out.diff += "\n"
	}
	return out, nil
}

func hasCandidatePath(records []commandBackupRecord) bool {
	for _, rec := range records {
		if rec.candidate {
			return true
		}
	}
	return false
}

func (p *Planner) commandTargetNewContent(
	ctx context.Context,
	task domain.TaskID,
	action domain.Action,
	analysis gate.CommandAnalysis,
	rec commandBackupRecord,
) ([]byte, bool) {
	if action.Command == nil || rec.link {
		return nil, false
	}
	base := filepath.Base(rec.command)
	switch rec.op {
	case "remove", "move-src":
		return nil, true
	case "write":
		switch base {
		case "tee":
			newContent := []byte(action.Command.Stdin)
			if teeAppend(analysis.Effective) {
				if rec.sensitive {
					return nil, false
				}
				newContent = append(append([]byte(nil), rec.old...), newContent...)
			}
			return newContent, true
		case "cp", "install":
			source, ok := simpleCopySource(analysis.Effective)
			if !ok || !filepath.IsAbs(source) || strings.HasSuffix(source, "/") {
				return nil, false
			}
			if p.classifier.SensitiveReadPath(source).Class != gate.Read {
				return nil, false
			}
			res, err := p.readCommandTarget(ctx, task, []string{"cat", "--", source}, false)
			if err != nil || res.TimedOut || res.Truncated || res.ExitCode != 0 {
				return nil, false
			}
			return res.Stdout, true
		}
	case "install":
		source, ok := simpleCopySource(analysis.Effective)
		if !ok || !filepath.IsAbs(source) || strings.HasSuffix(source, "/") {
			return nil, false
		}
		if p.classifier.SensitiveReadPath(source).Class != gate.Read {
			return nil, false
		}
		res, err := p.readCommandTarget(ctx, task, []string{"cat", "--", source}, false)
		if err != nil || res.TimedOut || res.Truncated || res.ExitCode != 0 {
			return nil, false
		}
		return res.Stdout, true
	}
	return nil, false
}

func teeAppend(effective []string) bool {
	if len(effective) == 0 || filepath.Base(effective[0]) != "tee" {
		return false
	}
	for _, arg := range effective[1:] {
		if arg == "--" {
			break
		}
		if arg == "--append" {
			return true
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg[1:], "a") {
			return true
		}
	}
	return false
}

func simpleCopySource(effective []string) (string, bool) {
	if len(effective) < 2 {
		return "", false
	}
	base := filepath.Base(effective[0])
	if base != "cp" && base != "install" {
		return "", false
	}
	valueFlags := map[string]bool{
		"-S": true, "--suffix": true, "--no-preserve": true, "--sparse": true,
		"--backup": true, "--preserve": true, "--reflink": true, "--context": true,
		"-Z": true, "--update": true, "-m": true, "--mode": true, "-o": true,
		"--owner": true, "-g": true, "--group": true, "--strip-program": true,
		"-t": true, "--target-directory": true,
	}
	positional := make([]string, 0, len(effective))
	targetDir := false
	for i := 1; i < len(effective); i++ {
		arg := effective[i]
		if arg == "--" {
			positional = append(positional, effective[i+1:]...)
			break
		}
		if arg == "-t" || arg == "--target-directory" {
			targetDir = true
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if strings.Contains(arg, "=") {
				continue
			}
			if valueFlags[arg] && i+1 < len(effective) {
				i++
			}
			continue
		}
		positional = append(positional, arg)
	}
	if targetDir {
		if len(positional) >= 1 {
			return positional[0], true
		}
		return "", false
	}
	if len(positional) == 2 {
		return positional[0], true
	}
	return "", false
}

func commandBackupsRollback(argv []string, backups []domain.BackupPreview, newTargets []string, diffUnavailable bool) string {
	lines := []string{commandRollback(argv)}
	if diffUnavailable {
		lines = append(lines, "diff unavailable without executing the command")
	}
	for _, backup := range backups {
		lines = append(lines, fmt.Sprintf("restore %s from backup %s", backup.Target, backup.Backup))
	}
	for _, path := range newTargets {
		lines = append(lines, "remove created file "+path)
	}
	return strings.Join(dedupeStrings(lines), "\n")
}
