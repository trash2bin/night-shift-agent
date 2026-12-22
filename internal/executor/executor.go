// executor.go: исполнение замороженного одобренного действия с проверками и эхом результата.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// Машинные префиксы отказов исполнителя.
var (
	ErrNotApproved     = errors.New("plan_not_approved")
	ErrPlanStale       = errors.New("plan_stale")
	ErrUnknownAction   = errors.New("unknown_action")
	ErrActionExhausted = errors.New("action_exhausted")
)

// Зависимости исполнителя; Executor недоступен тул-слою, только internal/executor и оркестратору.
type Options struct {
	Host           string
	Reader         target.Reader
	Executor       target.Executor
	Journal        *journal.Writer
	Outputs        *journal.Outputs
	Lock           *ChangeLock
	CommandTimeout time.Duration
	DBWriter       db.Writer
	Logger         *slog.Logger
}

// Исполнитель одобренных действий плана.
type Executor struct {
	host           string
	reader         target.Reader
	executor       target.Executor
	recorder       *Recorder
	writer         *journal.Writer
	outputs        *journal.Outputs
	lock           *ChangeLock
	commandTimeout time.Duration
	dbWriter       db.Writer
	log            *slog.Logger
}

// Создаёт исполнитель и проверяет обязательные зависимости.
func New(opts Options) (*Executor, error) {
	if opts.Host == "" {
		return nil, errors.New("executor: target host is required")
	}
	if opts.Reader == nil || opts.Executor == nil {
		return nil, errors.New("executor: target reader and executor are required")
	}
	if opts.Journal == nil || opts.Outputs == nil {
		return nil, errors.New("executor: journal writer and outputs are required")
	}
	if opts.Lock == nil {
		return nil, errors.New("executor: change lock is required")
	}
	if opts.CommandTimeout <= 0 {
		return nil, errors.New("executor: command timeout must be positive")
	}
	recorder, err := NewRecorder(opts.Journal, opts.Outputs)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Executor{
		host:           opts.Host,
		reader:         opts.Reader,
		executor:       opts.Executor,
		recorder:       recorder,
		writer:         opts.Journal,
		outputs:        opts.Outputs,
		lock:           opts.Lock,
		commandTimeout: opts.CommandTimeout,
		dbWriter:       opts.DBWriter,
		log:            logger,
	}, nil
}

// Эхо файла в результате: без содержимого.
type FileEcho struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Эхо скрипта в результате: интерпретатор, размер и sha256 содержимого.
type ScriptEcho struct {
	Interpreter string `json:"interpreter"`
	Size        int    `json:"size"`
	SHA256      string `json:"sha256"`
}

// Эхо исполненного действия для модели.
type ActionEcho struct {
	Command *domain.CommandAction `json:"command,omitempty"`
	File    *FileEcho             `json:"file,omitempty"`
	Script  *ScriptEcho           `json:"script,omitempty"`
	SQL     *domain.SQLAction     `json:"sql,omitempty"`
	Reason  string                `json:"reason,omitempty"`
	Repeat  int                   `json:"repeat"`
}

// Результат execute_plan_action по контракту.
type ExecutionResult struct {
	PlanID          string                   `json:"plan_id"`
	Index           int                      `json:"index"`
	Kind            string                   `json:"kind"`
	Action          ActionEcho               `json:"action"`
	ExitCode        int                      `json:"exit_code"`
	RowsAffected    int64                    `json:"rows_affected,omitempty"`
	SQL             *domain.ExecutionSQLFact `json:"sql,omitempty"`
	Stdout          string                   `json:"stdout"`
	Stderr          string                   `json:"stderr"`
	Truncated       bool                     `json:"truncated"`
	TimedOut        bool                     `json:"timed_out"`
	DurationMS      int                      `json:"duration_ms"`
	ExecutionsUsed  int                      `json:"executions_used"`
	ExecutionsLimit int                      `json:"executions_limit"`
	WrittenPaths    []string                 `json:"-"`
}

func locateAction(task *domain.Task, planID string, index int) (*domain.ApprovedAction, error) {
	if task == nil {
		return nil, errors.New("executor: task is required")
	}
	if task.Plan == nil || task.Plan.ID != planID {
		return nil, fmt.Errorf("%w: plan %q is not the task's current plan", ErrNotApproved, planID)
	}
	plan := task.Plan
	if task.Decision == nil || task.Decision.Decision != domain.DecisionApprove || task.Decision.PlanID != planID {
		return nil, fmt.Errorf("%w: no approve decision for plan %q", ErrNotApproved, planID)
	}
	if task.Decision.PlanHash != plan.PlanHash || domain.HashActions(plan.Actions) != plan.PlanHash {
		return nil, fmt.Errorf("%w: plan %q hash changed since approval", ErrPlanStale, planID)
	}
	for i := range task.Pool {
		entry := &task.Pool[i]
		if entry.PlanID != planID || entry.Index != index {
			continue
		}
		if entry.ExecutionsUsed >= entry.Repeat {
			return nil, fmt.Errorf("%w: action (%s, %d) executed %d of %d times",
				ErrActionExhausted, planID, index, entry.ExecutionsUsed, entry.Repeat)
		}
		return entry, nil
	}
	return nil, fmt.Errorf("%w: action (%s, %d) is not in the approved pool", ErrUnknownAction, planID, index)
}

// CheckAction проверяет одобрение, хэш, наличие действия в пуле и счётчик без побочных эффектов.
func (e *Executor) CheckAction(task *domain.Task, planID string, index int) error {
	_, err := locateAction(task, planID, index)
	return err
}

// Исполняет одно действие одобренного плана по (plan_id, index): проверяет одобрение,
// хэш, пул и счётчик, берёт замок окна изменения, проверяет предусловия и пишет журнал.
func (e *Executor) ExecuteAction(ctx context.Context, task *domain.Task, planID string, index int) (ExecutionResult, error) {
	entry, err := locateAction(task, planID, index)
	if err != nil {
		return ExecutionResult{}, err
	}
	// Замок берётся до проверки предусловий: иначе вторая задача проверила бы состояние
	// до окна изменения первой и исполнила устаревший план после освобождения замка.
	if holder, held := e.lock.Holder(e.host); held && holder != task.ID {
		e.log.Info("change lock wait", "task", task.ID, "host", e.host, "holder", holder)
	}
	if err := e.lock.Acquire(ctx, e.host, task.ID); err != nil {
		e.log.Warn("change lock acquire failed", "task", task.ID, "host", e.host, "error", err)
		return ExecutionResult{}, fmt.Errorf("executor: acquire change lock: %w", err)
	}
	e.log.Info("change lock acquired", "task", task.ID, "host", e.host)
	if len(entry.Preview.Preconditions) > 0 {
		jreader := &JournaledReader{Reader: e.reader, Recorder: e.recorder, Task: task.ID, Actor: journal.ActorOps, Preflight: true}
		checked, err := target.EvaluatePreconditions(ctx, jreader, entry.Preview.Preconditions)
		if err != nil {
			return ExecutionResult{}, fmt.Errorf("executor: check preconditions: %w", err)
		}
		for _, pre := range checked {
			if !pre.OK {
				return ExecutionResult{}, fmt.Errorf("%w: precondition %s %s is no longer ok (expected %q)",
					ErrPlanStale, pre.Kind, pre.Target, pre.Expected)
			}
		}
	}

	action := entry.Action
	start := time.Now()
	outcome, execErr := e.execute(ctx, task, entry)
	duration := time.Since(start)
	if execErr != nil {
		return ExecutionResult{}, execErr
	}

	entry.ExecutionsUsed++
	echo, err := actionEcho(action)
	if err != nil {
		return ExecutionResult{}, err
	}
	return ExecutionResult{
		PlanID:          planID,
		Index:           index,
		Kind:            action.Kind,
		Action:          echo,
		ExitCode:        outcome.exitCode,
		RowsAffected:    outcome.rowsAffected,
		SQL:             outcome.sqlFact,
		Stdout:          string(outcome.result.Stdout),
		Stderr:          string(outcome.result.Stderr),
		Truncated:       outcome.result.Truncated,
		TimedOut:        outcome.result.TimedOut,
		DurationMS:      int(duration.Milliseconds()),
		ExecutionsUsed:  entry.ExecutionsUsed,
		ExecutionsLimit: entry.Repeat,
		WrittenPaths:    outcome.writtenPaths,
	}, nil
}

// Отпускает замок окна изменения после проверки или завершения задачи.
func (e *Executor) ReleaseLock(taskID domain.TaskID) error {
	err := e.lock.Release(e.host, taskID)
	if err != nil {
		e.log.Warn("change lock release failed", "task", taskID, "host", e.host, "error", err)
		return fmt.Errorf("executor: release change lock: %w", err)
	}
	e.log.Info("change lock released", "task", taskID, "host", e.host)
	return nil
}

// LockHolder сообщает текущего владельца замка окна изменения этого сервера.
func (e *Executor) LockHolder() (domain.TaskID, bool) {
	return e.lock.Holder(e.host)
}

type execOutcome struct {
	result       target.Result
	exitCode     int
	writtenPaths []string
	rowsAffected int64
	sqlFact      *domain.ExecutionSQLFact
}

func (e *Executor) execute(
	ctx context.Context,
	task *domain.Task,
	entry *domain.ApprovedAction,
) (execOutcome, error) {
	action := entry.Action
	switch action.Kind {
	case domain.ActionKindCommand:
		res, code, paths, err := e.executeCommand(ctx, task.ID, entry)
		return execOutcome{result: res, exitCode: code, writtenPaths: paths}, err
	case domain.ActionKindFileWrite:
		res, code, paths, err := e.executeFileWrite(ctx, task.ID, action)
		return execOutcome{result: res, exitCode: code, writtenPaths: paths}, err
	case domain.ActionKindScript:
		return execOutcome{}, errors.New("script_disabled: use command, file_write or sql_exec")
	case domain.ActionKindSQLExec:
		return e.executeSQL(ctx, task, entry)
	default:
		return execOutcome{}, fmt.Errorf("executor: unknown action kind %q", action.Kind)
	}
}

func (e *Executor) executeCommand(
	ctx context.Context,
	taskID domain.TaskID,
	entry *domain.ApprovedAction,
) (target.Result, int, []string, error) {
	action := entry.Action
	if action.Command == nil {
		return target.Result{}, 0, nil, errors.New("executor: command action is missing command")
	}
	resolvedArgv := entry.Preview.ResolvedArgv
	if len(resolvedArgv) == 0 {
		return target.Result{}, 0, nil, fmt.Errorf("%w: command action has no resolved argv", ErrPlanStale)
	}
	execCtx, cancel := context.WithTimeout(ctx, e.commandTimeout)
	defer cancel()
	journaled := &JournaledExecutor{Executor: e.executor, Recorder: e.recorder, Task: taskID, Actor: journal.ActorOps}
	cmd := target.Command{Argv: append([]string(nil), resolvedArgv...), Stdin: []byte(action.Command.Stdin)}
	res, err := journaled.ExecLabeled(execCtx, cmd, target.CommandLine(action.Command.Argv))
	res = mapExecutionResult(res, err)
	if err != nil && !target.IsTimeoutError(err) && !res.TimedOut {
		return res, res.ExitCode, nil, nil
	}
	paths := append([]string(nil), entry.Preview.WritePaths...)
	return res, res.ExitCode, paths, nil
}

func mapExecutionResult(res target.Result, err error) target.Result {
	switch {
	case res.TimedOut:
		res.ExitCode = target.TimeoutExitCode
	case err != nil && target.IsTimeoutError(err):
		res.TimedOut = true
		res.ExitCode = target.TimeoutExitCode
		appendStderr(&res, err)
	case err != nil:
		res.ExitCode = target.TransportExitCode
		appendStderr(&res, err)
	}
	return res
}

func (e *Executor) executeFileWrite(
	ctx context.Context,
	taskID domain.TaskID,
	action domain.Action,
) (target.Result, int, []string, error) {
	execCtx, cancel := context.WithTimeout(ctx, e.commandTimeout)
	defer cancel()
	filePath := action.File.Path
	jreader := &JournaledReader{Reader: e.reader, Recorder: e.recorder, Task: taskID, Actor: journal.ActorOps, Preflight: true}
	resolveArgv := []string{"readlink", "-f", "--", filePath}
	if action.File.Sudo {
		resolveArgv = append([]string{"sudo", "-n", "-u", "root"}, resolveArgv...)
	}
	resolveRes, resolveErr := jreader.Read(execCtx, target.Command{Argv: resolveArgv})
	if resolveErr != nil {
		res := failureResult(resolveErr)
		if err := e.recordFileWrite(taskID, filePath, 1, res, action); err != nil {
			return target.Result{}, 0, nil, err
		}
		return res, 1, nil, nil
	}
	if resolveRes.ExitCode != 0 || len(resolveRes.Stdout) == 0 {
		res := target.Result{ExitCode: 1, TimedOut: resolveRes.TimedOut}
		res.Stderr = append(res.Stderr, resolveRes.Stderr...)
		if len(res.Stderr) == 0 {
			res.Stderr = fmt.Appendf(nil, "cannot resolve path %s", filePath)
		}
		if err := e.recordFileWrite(taskID, filePath, 1, res, action); err != nil {
			return target.Result{}, 0, nil, err
		}
		return res, 1, nil, nil
	}
	resolved := string(resolveRes.Stdout)
	if len(resolved) > 0 && resolved[len(resolved)-1] == '\n' {
		resolved = resolved[:len(resolved)-1]
	}
	if gateRes := gate.ClassifyFileWritePath(resolved); gateRes.Class != gate.Mutate {
		return target.Result{}, 0, nil, fmt.Errorf("%w: file_write path %s resolves to %s denied by rule %s",
			ErrPlanStale, filePath, resolved, gateRes.Rule)
	}

	writeArgv := []string{"/bin/bash", "-c", `cat > "$1"`, "_", resolved}
	if action.File.Sudo {
		writeArgv = append([]string{"sudo", "-n", "-u", "root"}, writeArgv...)
	}
	writeCmd := target.Command{
		Argv:  writeArgv,
		Stdin: []byte(action.File.Content),
	}
	res, err := e.executor.Exec(execCtx, writeCmd)
	if res.TimedOut {
		res.ExitCode = 1
	}
	if err != nil {
		res.ExitCode = 1
		appendStderr(&res, err)
	}
	exitCode := 0
	if res.ExitCode != 0 || res.TimedOut || err != nil {
		exitCode = 1
		res.ExitCode = 1
	}
	if recErr := e.recordFileWrite(taskID, filePath, exitCode, res, action); recErr != nil {
		return target.Result{}, 0, nil, recErr
	}
	if exitCode != 0 {
		return res, exitCode, nil, nil
	}
	return res, exitCode, []string{resolved}, nil
}

func (e *Executor) recordFileWrite(taskID domain.TaskID, filePath string, exitCode int, res target.Result, action domain.Action) error {
	diff := ""
	size := 0
	before := ""
	after := ""
	if action.File != nil {
		diff = action.Preview.Diff
		size = len(action.File.Content)
		before = action.Preview.SHA256Before
		sum := sha256.Sum256([]byte(action.File.Content))
		after = hex.EncodeToString(sum[:])
	}
	saved, err := e.outputs.SavePrivate(taskID, []byte(diff), res.Stderr)
	if err != nil {
		return err
	}
	diffSum := sha256.Sum256([]byte(diff))
	output := fmt.Sprintf("size=%d sha256_before=%s sha256_after=%s diff_sha256=%s",
		size, before, after, hex.EncodeToString(diffSum[:]))
	ev := journal.NewFileWriteEvent(taskID, filePath, exitCode, output, saved.Path)
	if err := e.writer.Append(ev); err != nil {
		return fmt.Errorf("executor: journal file_write: %w", err)
	}
	return nil
}

func failureResult(err error) target.Result {
	res := target.Result{ExitCode: 1}
	appendStderr(&res, err)
	return res
}

func appendStderr(res *target.Result, err error) {
	if err == nil {
		return
	}
	if len(res.Stderr) > 0 && res.Stderr[len(res.Stderr)-1] != '\n' {
		res.Stderr = append(res.Stderr, '\n')
	}
	res.Stderr = append(res.Stderr, err.Error()...)
}

func actionEcho(action domain.Action) (ActionEcho, error) {
	echo := ActionEcho{Reason: action.Reason, Repeat: action.Repeat}
	switch action.Kind {
	case domain.ActionKindCommand:
		if action.Command == nil {
			return ActionEcho{}, errors.New("executor: command action is missing command")
		}
		echo.Command = &domain.CommandAction{
			Argv:  append([]string(nil), action.Command.Argv...),
			Stdin: action.Command.Stdin,
		}
	case domain.ActionKindFileWrite:
		if action.File == nil {
			return ActionEcho{}, errors.New("executor: file_write action is missing file")
		}
		sum := sha256.Sum256([]byte(action.File.Content))
		echo.File = &FileEcho{
			Path:   action.File.Path,
			Size:   len(action.File.Content),
			SHA256: hex.EncodeToString(sum[:]),
		}
	case domain.ActionKindScript:
		if action.Script == nil {
			return ActionEcho{}, errors.New("executor: script action is missing script")
		}
		sum := sha256.Sum256([]byte(action.Script.Content))
		echo.Script = &ScriptEcho{
			Interpreter: action.Script.Interpreter,
			Size:        len(action.Script.Content),
			SHA256:      hex.EncodeToString(sum[:]),
		}
	case domain.ActionKindSQLExec:
		if action.SQL == nil {
			return ActionEcho{}, errors.New("executor: sql_exec action is missing sql")
		}
		copySQL := *action.SQL
		echo.SQL = &copySQL
	default:
		return ActionEcho{}, fmt.Errorf("executor: unknown action kind %q", action.Kind)
	}
	return echo, nil
}
