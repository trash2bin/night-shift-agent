// executor_test.go: тесты пула, исполнения действий, отказов, замка окна изменения и file_write.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type execHarness struct {
	exec        *Executor
	stub        *target.Scripted
	lock        *ChangeLock
	journalPath string
	outputsDir  string
}

func newExecHarness(t *testing.T, entries []target.ScriptedEntry) *execHarness {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputsDir := filepath.Join(dir, "outputs")
	outputs, err := journal.NewOutputs(outputsDir)
	if err != nil {
		t.Fatal(err)
	}
	lock := NewChangeLock()
	stub := target.NewScripted(entries)
	exec, err := New(Options{
		Host:           "target",
		Reader:         stub,
		Executor:       stub,
		Journal:        writer,
		Outputs:        outputs,
		Lock:           lock,
		CommandTimeout: 2 * time.Second,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &execHarness{exec: exec, stub: stub, lock: lock, journalPath: journalPath, outputsDir: outputsDir}
}

func commandAction(index int, argv []string, reason string, repeat int, pre ...domain.Precondition) domain.Action {
	return domain.Action{
		Index:   index,
		Kind:    domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: argv},
		Reason:  reason,
		Repeat:  repeat,
		Preview: domain.Preview{Preconditions: pre, RiskTags: []string{}, ResolvedArgv: append([]string(nil), argv...)},
	}
}

func fileAction(index int, path, content string, pre ...domain.Precondition) domain.Action {
	return domain.Action{
		Index:   index,
		Kind:    domain.ActionKindFileWrite,
		File:    &domain.FileAction{Path: path, Content: content},
		Repeat:  1,
		Preview: domain.Preview{Preconditions: pre, RiskTags: []string{"new_file"}},
	}
}

func newApprovedTask(t *testing.T, id domain.TaskID, actions []domain.Action) domain.Task {
	t.Helper()
	plan := domain.Plan{
		ID:       domain.PlanID(id, 1),
		Task:     id,
		Risk:     domain.RiskLow,
		Actions:  actions,
		PlanHash: domain.HashActions(actions),
	}
	task := domain.Task{
		ID:         id,
		Text:       "task",
		State:      domain.StateExecuting,
		Plan:       &plan,
		PlansCount: 1,
		Decision: &domain.Decision{
			PlanID:   plan.ID,
			PlanHash: plan.PlanHash,
			Decision: domain.DecisionApprove,
		},
	}
	if err := ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestApprovePoolResetModesAndVerifyReset(t *testing.T) {
	first := []domain.Action{
		commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "a", 3),
		commandAction(2, []string{"apt-get", "remove", "-y", "nginx"}, "b", 1),
	}
	task := newApprovedTask(t, "7", first)
	if len(task.Pool) != 2 || task.Pool[0].ExecutionsUsed != 0 || task.Pool[0].Repeat != 3 || task.Pool[1].PlanID != "7-1" {
		t.Fatalf("pool after approve = %+v", task.Pool)
	}
	task.Pool[0].ExecutionsUsed = 2

	plan2 := domain.Plan{
		ID:       "7-2",
		Task:     "7",
		Risk:     domain.RiskLow,
		Actions:  []domain.Action{commandAction(1, []string{"apt-get", "install", "-y", "curl"}, "c", 2)},
		PlanHash: "",
	}
	plan2.PlanHash = domain.HashActions(plan2.Actions)
	task.Plan = &plan2
	if err := ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	if len(task.Pool) != 3 {
		t.Fatalf("pool len = %d, want 3", len(task.Pool))
	}
	if task.Pool[0].PlanID != "7-1" || task.Pool[0].ExecutionsUsed != 2 {
		t.Fatalf("old pool entry not preserved: %+v", task.Pool[0])
	}
	if task.Pool[2].PlanID != "7-2" || task.Pool[2].ExecutionsUsed != 0 || task.Pool[2].Repeat != 2 {
		t.Fatalf("new pool entry = %+v", task.Pool[2])
	}

	if err := ApprovePlan(&task, true); err != nil {
		t.Fatal(err)
	}
	if len(task.Pool) != 1 || task.Pool[0].PlanID != "7-2" || task.Pool[0].ExecutionsUsed != 0 {
		t.Fatalf("pool after reset = %+v", task.Pool)
	}

	task.Draft = &domain.Draft{Title: "d"}
	ResetApproved(&task)
	if task.Plan != nil || task.Pool != nil || task.Decision != nil || task.Draft != nil {
		t.Fatalf("task after reset = %+v", task)
	}
}

func TestExecuteCommandSuccessEchoRepeatAndJournal(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 0}},
		{Argv: []string{"systemctl", "restart", "nginx"}, Result: target.Result{
			ExitCode: 0, Stdout: []byte("restarted\n"), Stderr: []byte("warn\n"),
		}},
	})
	pre := domain.Precondition{Kind: "unit", Target: "nginx", Expected: "exists", OK: true}
	action := commandAction(1, []string{"systemctl", "restart", "nginx"}, "restart", 2, pre)
	task := newApprovedTask(t, "7", []domain.Action{action})

	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.PlanID != "7-1" || res.Index != 1 || res.Kind != domain.ActionKindCommand {
		t.Fatalf("result header = %+v", res)
	}
	if res.Action.Command == nil || strings.Join(res.Action.Command.Argv, " ") != "systemctl restart nginx" ||
		res.Action.Reason != "restart" || res.Action.Repeat != 2 {
		t.Fatalf("echo = %+v", res.Action)
	}
	if res.ExitCode != 0 || res.Stdout != "restarted\n" || res.Stderr != "warn\n" || res.Truncated || res.TimedOut {
		t.Fatalf("result = %+v", res)
	}
	if res.ExecutionsUsed != 1 || res.ExecutionsLimit != 2 || res.DurationMS < 0 {
		t.Fatalf("counters = %+v", res)
	}
	if task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("pool counter = %d", task.Pool[0].ExecutionsUsed)
	}
	if holder, ok := h.lock.Holder("target"); !ok || holder != "7" {
		t.Fatalf("holder = %q %v", holder, ok)
	}

	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Content != "systemctl cat nginx" || events[0].Actor != journal.ActorOps || *events[0].ExitCode != 0 {
		t.Fatalf("precondition read event = %+v", events[0])
	}
	if events[1].Content != "systemctl restart nginx" || events[1].Actor != journal.ActorOps ||
		*events[1].ExitCode != 0 || events[1].OutputFile == "" {
		t.Fatalf("command event = %+v", events[1])
	}

	res, err = h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil || res.ExecutionsUsed != 2 {
		t.Fatalf("second execute res=%+v err=%v", res, err)
	}
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1); !errors.Is(err, ErrActionExhausted) {
		t.Fatalf("third execute err = %v, want ErrActionExhausted", err)
	}
	if err := h.exec.ReleaseLock("7"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.lock.Holder("target"); ok {
		t.Fatal("lock still held after release")
	}
}

func TestExecuteCommandErrorAndTransportBreak(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Result: target.Result{
			ExitCode: 7, Stdout: []byte("part"), Stderr: []byte("boom"),
		}},
		{Argv: []string{"apt-get", "remove", "-y", "nginx"}, Err: errors.New("ssh down")},
	})
	task := newApprovedTask(t, "7", []domain.Action{
		commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 1),
		commandAction(2, []string{"apt-get", "remove", "-y", "nginx"}, "", 1),
	})

	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 || res.Stdout != "part" || res.Stderr != "boom" || res.ExecutionsUsed != 1 {
		t.Fatalf("error action result = %+v", res)
	}

	res, err = h.exec.ExecuteAction(context.Background(), &task, "7-1", 2)
	if err != nil {
		t.Fatalf("transport break must be result, got error: %v", err)
	}
	if res.ExitCode != 255 || !strings.Contains(res.Stderr, "ssh down") || res.ExecutionsUsed != 1 {
		t.Fatalf("transport break result = %+v", res)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if *events[0].ExitCode != 7 || *events[1].ExitCode != 255 {
		t.Fatalf("journal exit codes = %v %v", *events[0].ExitCode, *events[1].ExitCode)
	}
	if events[1].OutputFile == "" {
		t.Fatal("transport break must have output artifact")
	}
}

func TestExecuteRefusalsNotApprovedStaleUnknownExhausted(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Result: target.Result{ExitCode: 0}},
	})
	action := commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 1)

	// Нет плана.
	task := newApprovedTask(t, "7", []domain.Action{action})
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-9", 1); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("wrong plan err = %v", err)
	}
	// Нет approve.
	rejected := task
	rejected.Decision = &domain.Decision{PlanID: "7-1", PlanHash: task.Plan.PlanHash, Decision: domain.DecisionReject}
	if _, err := h.exec.ExecuteAction(context.Background(), &rejected, "7-1", 1); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("rejected err = %v", err)
	}
	// Хэш разошёлся с одобренным.
	stale := newApprovedTask(t, "7", []domain.Action{action})
	stale.Decision.PlanHash = "deadbeef"
	if _, err := h.exec.ExecuteAction(context.Background(), &stale, "7-1", 1); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("hash mismatch err = %v", err)
	}
	// План изменён после одобрения.
	tampered := newApprovedTask(t, "7", []domain.Action{action})
	tampered.Plan.Actions[0].Reason = "changed"
	if _, err := h.exec.ExecuteAction(context.Background(), &tampered, "7-1", 1); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("tampered plan err = %v", err)
	}
	// Действия нет в пуле.
	unknown := newApprovedTask(t, "7", []domain.Action{action})
	if _, err := h.exec.ExecuteAction(context.Background(), &unknown, "7-1", 2); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("unknown action err = %v", err)
	}

	// Отказы не исполняли команду и не двигали счётчики.
	if len(h.stub.Calls()) != 0 {
		t.Fatalf("refusals called target: %+v", h.stub.Calls())
	}
	if stale.Pool[0].ExecutionsUsed != 0 || tampered.Pool[0].ExecutionsUsed != 0 || unknown.Pool[0].ExecutionsUsed != 0 {
		t.Fatal("refusal changed pool counters")
	}
}

func TestExecutePreconditionChanged(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 1, Stderr: []byte("no unit\n")}},
	})
	pre := domain.Precondition{Kind: "unit", Target: "nginx", Expected: "exists", OK: true}
	action := commandAction(1, []string{"systemctl", "restart", "nginx"}, "", 1, pre)
	task := newApprovedTask(t, "7", []domain.Action{action})

	_, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if !errors.Is(err, ErrPlanStale) || !strings.Contains(err.Error(), "precondition unit nginx") {
		t.Fatalf("err = %v, want plan_stale precondition", err)
	}
	if task.Pool[0].ExecutionsUsed != 0 {
		t.Fatal("precondition failure moved counter")
	}
	if len(h.stub.Calls()) != 1 {
		t.Fatalf("calls = %+v", h.stub.Calls())
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Content != "systemctl cat nginx" || *events[0].ExitCode != 1 {
		t.Fatalf("events = %+v", events)
	}
}

func TestExecuteFileWriteEchoJournalAndResolvedPath(t *testing.T) {
	filePath := "/opt/app/conf"
	content := "x=1\n"
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", "/opt/app"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
		{
			Argv: []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{
				ExitCode: 1,
				Stderr:   []byte("stat: cannot stat 'x': No such file or directory\n"),
			},
		},
		{Argv: []string{"readlink", "-f", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte(filePath + "\n")}},
		{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", filePath}, Result: target.Result{ExitCode: 0}},
	})
	pre := []domain.Precondition{
		{Kind: "file", Target: filePath, Expected: target.ExpectedMissing, OK: true},
		{Kind: "dir", Target: "/opt/app", Expected: target.ExpectedDirectory, OK: true},
	}
	action := fileAction(1, filePath, content, pre...)
	task := newApprovedTask(t, "7", []domain.Action{action})

	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	sum := sha256.Sum256([]byte(content))
	if res.Kind != domain.ActionKindFileWrite || res.ExitCode != 0 || res.ExecutionsUsed != 1 {
		t.Fatalf("result = %+v", res)
	}
	if res.Action.File == nil || res.Action.Command != nil ||
		res.Action.File.Path != filePath || res.Action.File.Size != len(content) ||
		res.Action.File.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("echo = %+v", res.Action)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("events = %+v", events)
	}
	for _, ev := range events[:3] {
		if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps || !ev.Preflight {
			t.Fatalf("read event = %+v", ev)
		}
	}
	fw := events[3]
	if fw.Content != "file_write "+filePath || fw.Actor != journal.ActorOps ||
		fw.ExitCode == nil || *fw.ExitCode != 0 || fw.OutputFile == "" ||
		!strings.Contains(fw.Output, "size=") || !strings.Contains(fw.Output, "sha256_after=") ||
		!strings.Contains(fw.Output, "diff_sha256=") || !strings.Contains(fw.Output, "sha256_before=") {
		t.Fatalf("file_write event = %+v", fw)
	}
	info, err := os.Stat(fw.OutputFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("output artifact = %v err=%v", info, err)
	}
}

func TestExecuteFileWriteForbiddenResolvedPathIsStale(t *testing.T) {
	filePath := "/tmp/link"
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("/etc/sudoers\n")}},
	})
	action := fileAction(1, filePath, "x")
	task := newApprovedTask(t, "7", []domain.Action{action})

	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("err = %v, want ErrPlanStale", err)
	}
	if task.Pool[0].ExecutionsUsed != 0 {
		t.Fatal("forbidden path moved counter")
	}
	if len(h.stub.Calls()) != 1 {
		t.Fatalf("calls = %+v", h.stub.Calls())
	}
}

func TestChangeLockAcquireWaitRelease(t *testing.T) {
	lock := NewChangeLock()
	ctx := context.Background()
	if err := lock.Acquire(ctx, "target", "7"); err != nil {
		t.Fatal(err)
	}
	if err := lock.Acquire(ctx, "target", "7"); err != nil {
		t.Fatalf("reentrant acquire: %v", err)
	}
	if holder, ok := lock.Holder("target"); !ok || holder != "7" {
		t.Fatalf("holder = %q %v", holder, ok)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := lock.Acquire(waitCtx, "target", "8"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting acquire err = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("wait did not respect context")
	}
	if err := lock.Release("target", "8"); err == nil {
		t.Fatal("expected release by non-owner error")
	}
	if err := lock.Release("target", "7"); err != nil {
		t.Fatal(err)
	}
	if _, ok := lock.Holder("target"); ok {
		t.Fatal("lock still held")
	}
	if err := lock.Acquire(ctx, "target", "8"); err != nil {
		t.Fatal(err)
	}
	if holder, _ := lock.Holder("target"); holder != "8" {
		t.Fatalf("holder = %q", holder)
	}
}

func TestExecutorChangeLockWaitReadsNotBlockedAndHeldBetweenTurns(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Result: target.Result{ExitCode: 0}},
		{Argv: []string{"cat", "/etc/hosts"}, Result: target.Result{ExitCode: 0, Stdout: []byte("host\n")}},
	})
	actionA := commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 2)
	taskA := newApprovedTask(t, "7", []domain.Action{actionA})
	taskB := newApprovedTask(t, "8", []domain.Action{actionA})

	if _, err := h.exec.ExecuteAction(context.Background(), &taskA, "7-1", 1); err != nil {
		t.Fatalf("task A action: %v", err)
	}
	if holder, _ := h.lock.Holder("target"); holder != "7" {
		t.Fatalf("holder = %q, want 7", holder)
	}

	// Чтения другой задачи идут параллельно, замок им не мешает.
	readDone := make(chan error, 1)
	go func() {
		_, err := h.stub.Read(context.Background(), target.Command{Argv: []string{"cat", "/etc/hosts"}})
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("parallel read: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("read blocked by change lock")
	}

	// Замок держится между турнами модели: второе действие той же задачи проходит,
	// а вторая задача ждёт и не исполняется.
	if _, err := h.exec.ExecuteAction(context.Background(), &taskA, "7-1", 1); err != nil {
		t.Fatalf("task A second action: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := h.exec.ExecuteAction(waitCtx, &taskB, "8-1", 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("task B wait err = %v, want deadline exceeded", err)
	}
	if taskB.Pool[0].ExecutionsUsed != 0 {
		t.Fatal("waiting task B executed action")
	}

	if err := h.exec.ReleaseLock("7"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.exec.ExecuteAction(context.Background(), &taskB, "8-1", 1); err != nil {
		t.Fatalf("task B after release: %v", err)
	}
	if holder, _ := h.lock.Holder("target"); holder != "8" {
		t.Fatalf("holder after B = %q", holder)
	}
}

func TestRollbackPlanNeedsNewApproval(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Result: target.Result{ExitCode: 0}},
	})
	task := newApprovedTask(t, "7", []domain.Action{commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 1)})
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1); err != nil {
		t.Fatal(err)
	}
	if err := h.exec.ReleaseLock("7"); err != nil {
		t.Fatal(err)
	}

	rollbackAction := commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "rollback", 1)
	plan2 := domain.Plan{
		ID:       "7-2",
		Task:     "7",
		Risk:     domain.RiskMedium,
		Actions:  []domain.Action{rollbackAction},
		PlanHash: domain.HashActions([]domain.Action{rollbackAction}),
	}
	task.Plan = &plan2
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-2", 1); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("rollback without approval err = %v, want ErrNotApproved", err)
	}
	task.Decision = &domain.Decision{PlanID: plan2.ID, PlanHash: plan2.PlanHash, Decision: domain.DecisionApprove}
	if err := ApprovePlan(&task, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-2", 1); err != nil {
		t.Fatalf("approved rollback plan: %v", err)
	}
}

func TestExecutePreconditionsAfterChangeLock(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Result: target.Result{ExitCode: 0}},
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 0}},
		{Argv: []string{"systemctl", "restart", "nginx"}, Result: target.Result{ExitCode: 0}},
	})
	taskA := newApprovedTask(t, "7", []domain.Action{
		commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 1),
	})
	if _, err := h.exec.ExecuteAction(context.Background(), &taskA, "7-1", 1); err != nil {
		t.Fatalf("task A action: %v", err)
	}

	pre := domain.Precondition{Kind: "unit", Target: "nginx", Expected: "exists", OK: true}
	taskB := newApprovedTask(t, "8", []domain.Action{
		commandAction(1, []string{"systemctl", "restart", "nginx"}, "", 1, pre),
	})

	waitCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := h.exec.ExecuteAction(waitCtx, &taskB, "8-1", 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting task err = %v, want deadline exceeded", err)
	}
	// Пока замок занят, вторая задача не должна читать предусловия у target:
	// иначе она проверит их до окна изменения первой задачи и исполнит устаревший план.
	if got := len(h.stub.Calls()); got != 1 {
		t.Fatalf("calls while waiting = %d, want 1 (only task A)", got)
	}
	if err := h.exec.ReleaseLock("7"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.exec.ExecuteAction(context.Background(), &taskB, "8-1", 1); err != nil {
		t.Fatalf("task B after release: %v", err)
	}
	calls := h.stub.Calls()
	if len(calls) != 3 || calls[1].Argv[0] != "systemctl" || calls[2].Argv[1] != "restart" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestExecuteFileWriteResolveTransportErrorJournalsFileWrite(t *testing.T) {
	filePath := "/opt/app/conf"
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", filePath}, Err: errors.New("ssh down")},
	})
	task := newApprovedTask(t, "7", []domain.Action{fileAction(1, filePath, "x=1\n")})

	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("transport break must be a result, got error: %v", err)
	}
	if res.ExitCode != 1 || !strings.Contains(res.Stderr, "ssh down") || task.Pool[0].ExecutionsUsed != 1 {
		t.Fatalf("result = %+v counter = %d", res, task.Pool[0].ExecutionsUsed)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Content != "readlink -f -- "+filePath || *events[0].ExitCode != 255 {
		t.Fatalf("readlink event = %+v", events[0])
	}
	fw := events[1]
	if fw.Content != "file_write "+filePath || *fw.ExitCode != 1 || fw.OutputFile == "" {
		t.Fatalf("file_write event = %+v", fw)
	}
}

func TestChangeLockAcquireRefusesCancelledContext(t *testing.T) {
	lock := NewChangeLock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lock.Acquire(ctx, "target", "7"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, ok := lock.Holder("target"); ok {
		t.Fatal("cancelled context must not acquire the lock")
	}
	if err := lock.Acquire(context.Background(), "target", "7"); err != nil {
		t.Fatal(err)
	}
	if err := lock.Acquire(ctx, "target", "7"); err != nil {
		t.Fatalf("reentrant acquire with cancelled context: %v", err)
	}
}

func TestExecuteTimeoutErrorMapsTo124(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"apt-get", "install", "-y", "nginx"}, Err: context.DeadlineExceeded},
	})
	action := commandAction(1, []string{"apt-get", "install", "-y", "nginx"}, "", 1)
	task := newApprovedTask(t, "7", []domain.Action{action})

	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatalf("timeout must be result, got error: %v", err)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("timeout result = %+v", res)
	}
	events, err := journal.Read(h.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ExitCode == nil || *events[0].ExitCode != 124 {
		t.Fatalf("timeout journal = %+v", events)
	}
}

func TestExecuteScriptDisabledDoesNotExecute(t *testing.T) {
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"bash", "-s"}, Result: target.Result{ExitCode: 0, Stdout: []byte("must-not-run\n")}},
		{Argv: []string{"python3", "-"}, Result: target.Result{ExitCode: 0, Stdout: []byte("must-not-run\n")}},
	})
	task := newApprovedTask(t, "7", []domain.Action{
		{Index: 1, Kind: domain.ActionKindScript, Script: &domain.ScriptAction{Interpreter: "bash", Content: "echo x\n"}, Reason: "legacy", Repeat: 1},
		{Index: 2, Kind: domain.ActionKindScript, Script: &domain.ScriptAction{Interpreter: "python3", Content: "print(1)\n"}, Reason: "legacy", Repeat: 1},
	})
	for _, index := range []int{1, 2} {
		if _, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", index); err == nil ||
			!strings.Contains(err.Error(), "script_disabled:") {
			t.Fatalf("script action %d err = %v, want script_disabled", index, err)
		}
	}
	if calls := h.stub.Calls(); len(calls) != 0 {
		t.Fatalf("disabled scripts reached target: %+v", calls)
	}
	if task.Pool[0].ExecutionsUsed != 0 || task.Pool[1].ExecutionsUsed != 0 {
		t.Fatalf("disabled scripts moved counters: %+v", task.Pool)
	}
	if events, err := journal.Read(h.journalPath); err != nil || len(events) != 0 {
		t.Fatalf("disabled scripts wrote journal events: %+v err=%v", events, err)
	}
}

func TestActionEchoLegacyScriptCarriesHashWithoutContent(t *testing.T) {
	const code = "echo secret-marker\n"
	echo, err := actionEcho(domain.Action{Kind: domain.ActionKindScript, Script: &domain.ScriptAction{Interpreter: "bash", Content: code}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(echo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-marker") || strings.Contains(string(raw), "content") {
		t.Fatalf("script echo leaked content: %s", raw)
	}
	sum := sha256.Sum256([]byte(code))
	want := `"script":{"interpreter":"bash","size":` + strconv.Itoa(len(code)) +
		`,"sha256":"` + hex.EncodeToString(sum[:]) + `"}`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("echo = %s, want %s", raw, want)
	}
	if _, err := actionEcho(domain.Action{Kind: domain.ActionKindScript}); err == nil {
		t.Fatal("actionEcho must reject script action without script field")
	}
}

func TestExecuteFileWriteReturnsWrittenPath(t *testing.T) {
	const requested = "/opt/app/link"
	const resolved = "/opt/app/real.conf"
	h := newExecHarness(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", requested}, Result: target.Result{ExitCode: 0, Stdout: []byte(resolved + "\n")}},
		{Argv: []string{"/bin/bash", "-c", `cat > "$1"`, "_", resolved}, Result: target.Result{ExitCode: 0}},
	})
	task := newApprovedTask(t, "7", []domain.Action{fileAction(1, requested, "x=1\n")})
	res, err := h.exec.ExecuteAction(context.Background(), &task, "7-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.WrittenPaths) != 1 || res.WrittenPaths[0] != resolved {
		t.Fatalf("written paths = %v, want [%q]", res.WrittenPaths, resolved)
	}
}
