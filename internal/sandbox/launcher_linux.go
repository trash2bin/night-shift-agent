// launcher_linux.go: запуск python3 через --sandbox-child с Landlock, лимитами и мостом fd 3.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

// LandlockABI возвращает версию ABI Landlock, доступную ядру.
func LandlockABI() (int, error) {
	return llsyscall.LandlockGetABIVersion()
}

// Run создаёт временный каталог, поднимает дочерний лончер и собирает ограниченный вывод.
func (l *Launcher) Run(ctx context.Context, req Request) (Result, error) {
	if req.Timeout <= 0 {
		return Result{}, errors.New("sandbox: timeout must be positive")
	}
	if req.OutputCap <= 0 {
		return Result{}, errors.New("sandbox: output cap must be positive")
	}
	if err := l.policy.Validate(); err != nil {
		return Result{}, err
	}
	if err := l.checkLandlock(); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	workspace, err := os.MkdirTemp(l.workspaceRoot, "agent-script-")
	if err != nil {
		return Result{}, fmt.Errorf("sandbox: create workspace: %w", err)
	}
	defer func() { _ = os.RemoveAll(workspace) }()
	if err := os.Chmod(workspace, 0o700); err != nil {
		return Result{}, fmt.Errorf("sandbox: chmod workspace: %w", err)
	}
	scriptPath := filepath.Join(workspace, "script.py")
	if err := os.WriteFile(scriptPath, []byte(req.Script), 0o600); err != nil {
		return Result{}, fmt.Errorf("sandbox: write script: %w", err)
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return Result{}, fmt.Errorf("sandbox: bridge socket: %w", err)
	}
	parentConn := os.NewFile(uintptr(fds[0]), "sandbox-bridge-parent")
	childConn := os.NewFile(uintptr(fds[1]), "sandbox-bridge-child")
	defer func() { _ = parentConn.Close() }()
	defer func() { _ = childConn.Close() }()
	outR, outW, err := os.Pipe()
	if err != nil {
		return Result{}, fmt.Errorf("sandbox: stdout pipe: %w", err)
	}
	defer func() { _ = outR.Close() }()
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outW.Close()
		return Result{}, fmt.Errorf("sandbox: stderr pipe: %w", err)
	}
	defer func() { _ = errR.Close() }()
	cpuSeconds := uint64(math.Ceil(req.Timeout.Seconds()))
	if cpuSeconds == 0 {
		cpuSeconds = 1
	}
	policyJSON, err := json.Marshal(l.policy)
	if err != nil {
		return Result{}, fmt.Errorf("sandbox: marshal policy: %w", err)
	}
	cmd := exec.Command(
		l.binary,
		"--sandbox-child",
		workspace,
		l.interpreter,
		scriptPath,
		strconv.FormatUint(cpuSeconds, 10),
		string(policyJSON),
	)
	cmd.Dir = workspace
	cmd.Env = childEnv(workspace, l.env)
	cmd.Stdin = bytes.NewReader(req.Stdin)
	cmd.Stdout = outW
	cmd.Stderr = errW
	cmd.ExtraFiles = []*os.File{childConn}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = outW.Close()
		_ = errW.Close()
		return Result{}, fmt.Errorf("sandbox: start child: %w", err)
	}
	pid := cmd.Process.Pid
	_ = outW.Close()
	_ = errW.Close()
	_ = childConn.Close()

	bridgeDone := make(chan struct{})
	go func() {
		defer close(bridgeDone)
		serveBridge(ctx, parentConn, req.TargetRead)
	}()

	var timedOut, canceled atomic.Bool
	var killOnce sync.Once
	killGroup := func() {
		killOnce.Do(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	}
	done := make(chan struct{})
	timer := time.NewTimer(req.Timeout)
	defer timer.Stop()
	go func() {
		select {
		case <-timer.C:
			if timedOut.CompareAndSwap(false, true) {
				killGroup()
			}
		case <-ctx.Done():
			if canceled.CompareAndSwap(false, true) {
				killGroup()
			}
		case <-done:
		}
	}()
	stdout := &cappedBuffer{limit: req.OutputCap, overflow: killGroup}
	stderr := &cappedBuffer{limit: req.OutputCap, overflow: killGroup}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); readCapped(outR, stdout) }()
	go func() { defer readers.Done(); readCapped(errR, stderr) }()

	waitErr := cmd.Wait()
	close(done)
	killGroup()
	readers.Wait()
	_ = outR.Close()
	_ = errR.Close()
	_ = parentConn.Close()
	<-bridgeDone

	if canceled.Load() {
		return Result{}, ctx.Err()
	}
	result := Result{
		Stdout:    stdout.bytes(),
		Stderr:    stderr.bytes(),
		Truncated: stdout.truncated.Load() || stderr.truncated.Load(),
		TimedOut:  timedOut.Load(),
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			return Result{}, fmt.Errorf("sandbox: wait child: %w", waitErr)
		}
		code := exitErr.ExitCode()
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			code = 128 + int(status.Signal())
		}
		result.ExitCode = code
	}
	if result.ExitCode == childExitCode {
		msg := strings.TrimSpace(string(result.Stderr))
		if strings.HasPrefix(msg, "sandbox: ") {
			return Result{}, fmt.Errorf("sandbox launcher: %s", msg)
		}
	}
	return result, nil
}

func (l *Launcher) checkLandlock() error {
	abi, err := llsyscall.LandlockGetABIVersion()
	if err != nil {
		l.logger.Error("script sandbox: landlock ABI unavailable", "error", err)
		return fmt.Errorf("sandbox: landlock unavailable: %w", err)
	}
	if abi < 4 {
		l.logger.Error("script sandbox: landlock ABI below 4", "abi", abi)
		return fmt.Errorf("sandbox: landlock ABI %d is below required 4", abi)
	}
	l.logger.Info("script sandbox: landlock policy", "abi", abi)
	if abi < 10 {
		l.logger.Warn("script sandbox: landlock ABI below 10, UDP is not restricted", "abi", abi)
	}
	return nil
}

type cappedBuffer struct {
	limit     int
	buf       bytes.Buffer
	truncated atomic.Bool
	overflow  func()
}

func (b *cappedBuffer) write(chunk []byte) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		take := len(chunk)
		if take > remaining {
			take = remaining
		}
		_, _ = b.buf.Write(chunk[:take])
	}
	if len(chunk) > remaining && b.truncated.CompareAndSwap(false, true) && b.overflow != nil {
		b.overflow()
	}
}

func (b *cappedBuffer) bytes() []byte {
	return append([]byte(nil), b.buf.Bytes()...)
}

func readCapped(reader io.Reader, buf *cappedBuffer) {
	buffer := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			buf.write(buffer[:n])
			if buf.truncated.Load() {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
