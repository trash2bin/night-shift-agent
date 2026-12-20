// preview.go: предпросмотр действий command, file_write и script и проверка предусловий.
package planner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	return domain.Preview{
		Rollback:            commandRollback(argv),
		RiskTags:            writes.riskTags,
		Preconditions:       preconditions,
		ModelClaimsMismatch: []string{},
		ResolvedArgv:        buildResolvedArgv(argv, infos),
		WritePaths:          writes.paths,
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
	return fmt.Errorf("script_action_required: use a script action for stdin content of %s",
		target.CommandLine(action.Command.Argv))
}

const scriptRollback = "no automatic rollback: script actions are not reversed; propose a new plan"

func (p *Planner) previewScript(ctx context.Context, task domain.TaskID, action domain.Action) (domain.Preview, error) {
	if action.Script == nil {
		return domain.Preview{}, errors.New("script action is missing script field")
	}
	preconditions := []domain.Precondition{{
		Kind:     "executable",
		Target:   action.Script.Interpreter,
		Expected: target.ExpectedExists,
	}}
	evaluated, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: task}, preconditions)
	if err != nil {
		return domain.Preview{}, err
	}
	if failed := failedPreconditions(evaluated); len(failed) > 0 {
		return domain.Preview{}, &PreconditionError{Preconditions: failed}
	}
	return domain.Preview{
		Rollback:            scriptRollback,
		RiskTags:            []string{"target_script"},
		Preconditions:       evaluated,
		ModelClaimsMismatch: []string{},
	}, nil
}

func (p *Planner) previewFileWrite(
	ctx context.Context,
	task domain.TaskID,
	planSeq int,
	action domain.Action,
) (domain.Preview, error) {
	filePath := action.File.Path
	oldContent, exists, err := p.inspectFile(ctx, task, filePath)
	if err != nil {
		return domain.Preview{}, err
	}
	newContent := []byte(action.File.Content)
	if exists && bytes.Equal(oldContent, newContent) {
		return domain.Preview{}, fmt.Errorf("file_write %s: content is unchanged", filePath)
	}

	preconditions, err := p.fileWritePreconditions(ctx, task, filePath, oldContent, exists)
	if err != nil {
		return domain.Preview{}, err
	}

	preview := domain.Preview{
		Diff:                unifiedDiff(filePath, oldContent, newContent),
		NewFile:             !exists,
		SizeBefore:          len(oldContent),
		RiskTags:            fileWriteRiskTags(filePath, !exists),
		Preconditions:       preconditions,
		ModelClaimsMismatch: []string{},
		WritePaths:          []string{filepath.Clean(filePath)},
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
) ([]domain.Precondition, error) {
	var preconditions []domain.Precondition
	if exists {
		preconditions = append(preconditions, domain.Precondition{
			Kind: "content_sha256", Target: filePath, Expected: sha256Hex(oldContent), OK: true,
		})
	} else {
		preconditions = append(preconditions, domain.Precondition{
			Kind: "file", Target: filePath, Expected: target.ExpectedMissing, OK: true,
		})
	}
	dirPre := domain.Precondition{Kind: "dir", Target: filepath.Dir(filePath), Expected: target.ExpectedDirectory}
	checked, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: task}, []domain.Precondition{dirPre})
	if err != nil {
		return nil, err
	}
	preconditions = append(preconditions, checked[0])
	if failed := failedPreconditions(preconditions); len(failed) > 0 {
		return nil, &PreconditionError{Preconditions: failed}
	}
	writablePre := domain.Precondition{Kind: "writable", Target: filePath, Expected: target.ExpectedWritable}
	checkedWritable, err := target.EvaluatePreconditions(ctx, taskReader{p: p, task: task}, []domain.Precondition{writablePre})
	if err != nil {
		return nil, err
	}
	preconditions = append(preconditions, checkedWritable[0])
	if failed := failedPreconditions(preconditions); len(failed) > 0 {
		return nil, &PreconditionError{Preconditions: failed}
	}
	return preconditions, nil
}

// inspectFile возвращает текущее содержимое обычного файла или признак отсутствия.
func (p *Planner) inspectFile(ctx context.Context, task domain.TaskID, filePath string) ([]byte, bool, error) {
	res, err := p.read(ctx, task, []string{"stat", "-c", "%F", "--", filePath}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("file_write %s: stat: %w", filePath, err)
	}
	if res.TimedOut {
		return nil, false, fmt.Errorf("file_write %s: stat timed out", filePath)
	}
	if res.ExitCode != 0 {
		stderr := strings.TrimSpace(string(res.Stderr))
		if strings.Contains(stderr, statNotFoundMessage) {
			return nil, false, nil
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
	catRes, err := p.read(ctx, task, []string{"cat", "--", filePath}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("file_write %s: read: %w", filePath, err)
	}
	if catRes.TimedOut {
		return nil, false, fmt.Errorf("file_write %s: read timed out", filePath)
	}
	if catRes.ExitCode != 0 {
		return nil, false, fmt.Errorf("file_write %s: cannot read current content (exit %d): %s",
			filePath, catRes.ExitCode, strings.TrimSpace(string(catRes.Stderr)))
	}
	// Обрезанное чтение даёт неверные diff, sha256_before и бэкап: такой план не строим.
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
