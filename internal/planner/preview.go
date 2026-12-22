// preview.go: предпросмотр действий command и file_write и проверка предусловий.
package planner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Признак отсутствия файла в stderr stat; остальное — ошибка чтения (fail-closed).
const statNotFoundMessage = "No such file or directory"

func (p *Planner) previewCommand(
	ctx context.Context,
	run *planRun,
	action domain.Action,
	analysis gate.CommandAnalysis,
	known []knownPath,
	planSeq int,
) (domain.Preview, error) {
	argv := action.Command.Argv
	if err := checkCommandStdinShebang(action, analysis); err != nil {
		return domain.Preview{}, err
	}
	infos, err := run.resolveCommandSlots(ctx, analysis, known, true)
	if err != nil {
		return domain.Preview{}, err
	}
	writes, err := p.prepareCommandWrites(ctx, run, action, analysis, known, true)
	if err != nil {
		return domain.Preview{}, err
	}
	preconditions, err := run.buildPreconditions(ctx, infos, analysis.Effective, writes.writable)
	if err != nil {
		return domain.Preview{}, err
	}
	backups, err := p.prepareCommandBackups(ctx, run, action, analysis, planSeq)
	if err != nil {
		return domain.Preview{}, err
	}
	preconditions = append(preconditions, writes.writePre...)
	preconditions = append(preconditions, backups.preconditions...)
	rollback := commandRollback(argv)
	if len(backups.backups) > 0 || len(backups.newTargets) > 0 {
		rollback = commandBackupsRollback(argv, backups.backups, backups.newTargets, backups.diffUnavailable)
	}
	return domain.Preview{
		Diff:                backups.diff,
		Backups:             backups.backups,
		Rollback:            rollback,
		RiskTags:            writes.riskTags,
		Preconditions:       preconditions,
		ModelClaimsMismatch: []string{},
		ResolvedArgv:        buildResolvedArgv(argv, infos),
		WritePaths:          writes.paths,
		SensitiveReads:      append([]string(nil), analysis.SensitiveReads...),
	}, nil
}

func (p *Planner) validateCommandAction(
	ctx context.Context,
	run *planRun,
	action domain.Action,
	analysis gate.CommandAnalysis,
	known []knownPath,
) error {
	if err := checkCommandStdinShebang(action, analysis); err != nil {
		return err
	}
	if _, err := run.resolveCommandSlots(ctx, analysis, known, false); err != nil {
		return err
	}
	_, err := p.prepareCommandWrites(ctx, run, action, analysis, known, false)
	return err
}

func checkCommandStdinShebang(action domain.Action, analysis gate.CommandAnalysis) error {
	if action.Command.Stdin == "" || !hasShebangPrefix(action.Command.Stdin) {
		return nil
	}
	if !targetHasFromStdin(analysis) {
		return nil
	}
	return fmt.Errorf("script_action_required: scripts are disabled; stdin with shebang cannot be used for %s",
		target.CommandLine(action.Command.Argv))
}

func fileWriteUser(file *domain.FileAction) string {
	if file != nil && file.Sudo {
		return "root"
	}
	return ""
}

func (p *Planner) previewFileWrite(
	ctx context.Context,
	run *planRun,
	task domain.TaskID,
	planSeq int,
	action domain.Action,
) (domain.Preview, error) {
	filePath := action.File.Path
	user := fileWriteUser(action.File)
	if err := p.checkFileWriteSensitiveForbidden(filePath); err != nil {
		return domain.Preview{}, err
	}
	integrity, err := p.fileWriteIntegrity(ctx, run, filePath, user)
	if err != nil {
		return domain.Preview{}, err
	}
	sensitivePaths := p.fileWriteSensitivePaths(filePath, writePathExpected(integrity))
	sensitive := len(sensitivePaths) > 0
	oldContent, exists, err := p.inspectFile(ctx, task, filePath, sensitive, user)
	if err != nil {
		return domain.Preview{}, err
	}
	newContent := []byte(action.File.Content)
	if exists && bytes.Equal(oldContent, newContent) {
		return domain.Preview{}, fmt.Errorf("file_write %s: content is unchanged", filePath)
	}

	preconditions, err := p.fileWritePreconditions(ctx, task, filePath, oldContent, exists, user)
	if err != nil {
		return domain.Preview{}, err
	}
	preconditions = append(preconditions, integrity...)

	diff := unifiedDiff(filePath, oldContent, newContent)
	if sensitive {
		diff = redactedDiff(filePath, newContent)
	}
	preview := domain.Preview{
		Diff:                diff,
		NewFile:             !exists,
		SizeBefore:          len(oldContent),
		RiskTags:            fileWriteRiskTags(filePath, !exists, sensitive),
		Preconditions:       preconditions,
		ModelClaimsMismatch: []string{},
		WritePaths:          []string{filepath.Clean(filePath)},
		SensitiveReads:      sensitivePaths,
	}
	if exists {
		oldHash := sha256Hex(oldContent)
		preview.SHA256Before = oldHash
		backupPath := backupPath(p.backupsRoot, task, planSeq, action.Index)
		if err := p.writeBackup(task, backupPath, oldContent, oldHash); err != nil {
			return domain.Preview{}, err
		}
		preview.Backup = backupPath
		preview.Rollback = fmt.Sprintf("restore %s from backup %s", filePath, backupPath)
	} else {
		preview.Rollback = fmt.Sprintf("remove created file %s", filePath)
	}
	return preview, nil
}

// Предусловия file_write: тип и содержимое файла (уже прочитаны) плюс существование каталога.
func (p *Planner) fileWritePreconditions(
	ctx context.Context,
	task domain.TaskID,
	filePath string,
	oldContent []byte,
	exists bool,
	user string,
) ([]domain.Precondition, error) {
	var preconditions []domain.Precondition
	if exists {
		preconditions = append(preconditions, domain.Precondition{
			Kind: "content_sha256", Target: filePath, Expected: sha256Hex(oldContent), OK: true, User: user,
		})
	} else {
		preconditions = append(preconditions, domain.Precondition{
			Kind: "file", Target: filePath, Expected: target.ExpectedMissing, OK: true, User: user,
		})
	}
	dirPre := domain.Precondition{Kind: "dir", Target: filepath.Dir(filePath), Expected: target.ExpectedDirectory, User: user}
	checked, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: task}, []domain.Precondition{dirPre})
	if err != nil {
		if user != "" {
			return nil, &PreconditionError{Preconditions: []domain.Precondition{{Kind: "dir", Target: dirPre.Target, Expected: dirPre.Expected, User: user}}}
		}
		return nil, err
	}
	preconditions = append(preconditions, checked[0])
	if failed := failedPreconditions(preconditions); len(failed) > 0 {
		return nil, &PreconditionError{Preconditions: failed}
	}
	writablePre := domain.Precondition{Kind: "writable", Target: filePath, Expected: target.ExpectedWritable, User: user}
	checkedWritable, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: task}, []domain.Precondition{writablePre})
	if err != nil {
		if user != "" {
			return nil, &PreconditionError{Preconditions: []domain.Precondition{{Kind: "writable", Target: filePath, Expected: target.ExpectedWritable, User: user}}}
		}
		return nil, err
	}
	preconditions = append(preconditions, checkedWritable[0])
	if failed := failedPreconditions(preconditions); len(failed) > 0 {
		return nil, &PreconditionError{Preconditions: failed}
	}
	return preconditions, nil
}

func writePathExpected(pre []domain.Precondition) string {
	for _, item := range pre {
		if item.Kind == "write_path" {
			return item.Expected
		}
	}
	return ""
}

func (p *Planner) fileWriteSensitivePaths(raw, canonical string) []string {
	var out []string
	seenInput := map[string]bool{}
	seenCause := map[string]bool{}
	for _, candidate := range []string{raw, canonical} {
		if candidate == "" {
			continue
		}
		clean := filepath.Clean(candidate)
		if seenInput[clean] {
			continue
		}
		seenInput[clean] = true
		res := p.classifier.SensitiveReadPath(clean)
		if res.Class == gate.Read {
			continue
		}
		cause := res.Cause
		if cause == "" {
			cause = clean
		}
		if !seenCause[cause] {
			seenCause[cause] = true
			out = append(out, cause)
		}
	}
	return out
}

func privilegedReadArgv(user string, argv []string) []string {
	if user == "" {
		return argv
	}
	return append([]string{"sudo", "-n", "-u", user}, argv...)
}

func fileWritePreconditionError(filePath, user string) error {
	if user == "" {
		return nil
	}
	return &PreconditionError{Preconditions: []domain.Precondition{{
		Kind: "file", Target: filePath, Expected: target.ExpectedRegularFile, User: user,
	}}}
}

// inspectFile возвращает текущее содержимое обычного файла или признак отсутствия.
func (p *Planner) inspectFile(ctx context.Context, task domain.TaskID, filePath string, sensitive bool, user string) ([]byte, bool, error) {
	res, err := p.read(ctx, task, privilegedReadArgv(user, []string{"stat", "-c", "%F", "--", filePath}), nil)
	if err != nil {
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: stat: %w", filePath, err)
	}
	if res.TimedOut {
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: stat timed out", filePath)
	}
	if res.ExitCode != 0 {
		stderr := strings.TrimSpace(string(res.Stderr))
		if strings.Contains(stderr, statNotFoundMessage) {
			return nil, false, nil
		}
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: cannot stat path: %s", filePath, stderr)
	}
	kind := target.NormalizeStatType(string(res.Stdout))
	switch kind {
	case "directory":
		return nil, false, fmt.Errorf("file_write %s: path is a directory", filePath)
	case "regular file":
	default:
		return nil, false, fmt.Errorf("file_write %s: unsupported file type %q", filePath, kind)
	}
	catArgv := privilegedReadArgv(user, []string{"cat", "--", filePath})
	var catRes target.Result
	if sensitive {
		catRes, err = p.readRedacted(ctx, task, catArgv, nil)
	} else {
		catRes, err = p.read(ctx, task, catArgv, nil)
	}
	if err != nil {
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: read: %w", filePath, err)
	}
	if catRes.TimedOut {
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: read timed out", filePath)
	}
	if catRes.Truncated && catRes.ExitCode == 0 {
		catRes, err = p.streamRead(ctx, task, catArgv, sensitive)
		if err != nil {
			if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
				return nil, false, preErr
			}
			return nil, false, fmt.Errorf("file_write %s: read: %w", filePath, err)
		}
		if catRes.TimedOut {
			if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
				return nil, false, preErr
			}
			return nil, false, fmt.Errorf("file_write %s: read timed out", filePath)
		}
		if catRes.Truncated {
			return nil, false, fmt.Errorf("file_write %s: current content is truncated: exceeds backup limit %d bytes", filePath, p.backupMaxBytes)
		}
	}
	if catRes.ExitCode != 0 {
		if preErr := fileWritePreconditionError(filePath, user); preErr != nil {
			return nil, false, preErr
		}
		return nil, false, fmt.Errorf("file_write %s: cannot read current content (exit %d): %s",
			filePath, catRes.ExitCode, strings.TrimSpace(string(catRes.Stderr)))
	}
	// Обрезанное чтение без потокового fallback (streamer недоступен) даёт неверный бэкап.
	if catRes.Truncated {
		return nil, false, fmt.Errorf("file_write %s: current content is truncated by output cap", filePath)
	}
	return catRes.Stdout, true, nil
}

func backupPath(root string, task domain.TaskID, planSeq, actionIndex int) string {
	return filepath.Join(root, string(task), strconv.Itoa(planSeq), strconv.Itoa(actionIndex), "original")
}

func failedPreconditions(pre []domain.Precondition) []domain.Precondition {
	var failed []domain.Precondition
	for _, p := range pre {
		if !p.OK {
			failed = append(failed, p)
		}
	}
	return failed
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
