// ssh.go: SSH-адаптер target: один сеанс на вызов, TOFU-пиннинг ключа хоста, лимиты вывода.
package target

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

const (
	connectTimeout = 10 * time.Second
	defaultSSHPort = "22"
)

// Параметры SSH-адаптера. Addr необязателен (по умолчанию Host:22).
type SSHOptions struct {
	Host      string
	Addr      string
	User      string
	KeyPath   string
	OutputCap int
	Pinner    HostKeyPinner
	Logger    *slog.Logger
}

// SSH-адаптер target-сервера; один вызов — один SSH-сеанс, ретраев нет.
type SSH struct {
	opts   SSHOptions
	signer ssh.Signer
	log    *slog.Logger
}

var (
	_ Reader   = (*SSH)(nil)
	_ Executor = (*SSH)(nil)
	_ Streamer = (*SSH)(nil)
)

// Создаёт SSH-адаптер: читает приватный ключ и проверяет обязательные параметры.
func NewSSH(opts SSHOptions) (*SSH, error) {
	if strings.TrimSpace(opts.Host) == "" {
		return nil, errors.New("target ssh: host is required")
	}
	if strings.TrimSpace(opts.User) == "" {
		return nil, errors.New("target ssh: user is required")
	}
	if strings.TrimSpace(opts.KeyPath) == "" {
		return nil, errors.New("target ssh: key path is required")
	}
	if opts.OutputCap <= 0 {
		return nil, fmt.Errorf("target ssh: output cap %d: must be positive", opts.OutputCap)
	}
	if opts.Pinner == nil {
		return nil, errors.New("target ssh: host key pinner is required")
	}
	keyData, err := os.ReadFile(opts.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("target ssh: read key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return nil, fmt.Errorf("target ssh: parse key %s: %w", opts.KeyPath, err)
	}
	if opts.Addr == "" {
		opts.Addr = net.JoinHostPort(opts.Host, defaultSSHPort)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &SSH{opts: opts, signer: signer, log: logger}, nil
}

// Создаёт SSH-адаптер из окружения TARGET_SSH_*.
func NewSSHFromEnv(env config.Env, outputCap int, pinner HostKeyPinner, logger *slog.Logger) (*SSH, error) {
	return NewSSH(SSHOptions{
		Host:      env.TargetSSHHost,
		User:      env.TargetSSHUser,
		KeyPath:   env.TargetSSHKey,
		OutputCap: outputCap,
		Pinner:    pinner,
		Logger:    logger,
	})
}

// Исполняет читающую команду на сервере.
func (s *SSH) Read(ctx context.Context, cmd Command) (Result, error) {
	return s.run(ctx, cmd)
}

// Исполняет мутирующую команду на сервере; вызывается только internal/executor.
func (s *SSH) Exec(ctx context.Context, cmd Command) (Result, error) {
	return s.run(ctx, cmd)
}

func (s *SSH) run(ctx context.Context, cmd Command) (Result, error) {
	if len(cmd.Argv) == 0 {
		return Result{}, errors.New("target ssh: empty command")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("target ssh: %w", err)
	}
	start := time.Now()

	client, err := s.connect(ctx)
	if err != nil {
		return Result{Duration: time.Since(start)}, err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: new session: %w", err)
	}
	defer session.Close()

	stdout := &cappedBuffer{limit: s.opts.OutputCap}
	stderr := &cappedBuffer{limit: s.opts.OutputCap}
	session.Stdout = stdout
	session.Stderr = stderr
	if len(cmd.Stdin) > 0 {
		session.Stdin = bytes.NewReader(cmd.Stdin)
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			session.Close()
		case <-done:
		}
	}()

	// sshd разбирает строку login shell пользователя: CommandLine квотирует argv как данные,
	// а планировщик/исполнитель передают сюда абсолютный ResolvedArgv проверенного ELF.
	runErr := session.Run(CommandLine(cmd.Argv))
	result := Result{
		Stdout:    stdout.bytes(),
		Stderr:    stderr.bytes(),
		Duration:  time.Since(start),
		Truncated: stdout.truncated || stderr.truncated,
	}
	if ctx.Err() != nil || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		result.ExitCode = TimeoutExitCode
		result.TimedOut = true
		return result, nil
	}
	if runErr == nil {
		return result, nil
	}
	if exitErr, ok := errors.AsType[*ssh.ExitError](runErr); ok {
		result.ExitCode = exitErr.ExitStatus()
		return result, nil
	}
	return result, fmt.Errorf("target ssh: run %s: %w", CommandLine(cmd.Argv), runErr)
}

func (s *SSH) connect(ctx context.Context) (*ssh.Client, error) {
	rawConn, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(connectTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := rawConn.SetDeadline(deadline); err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("target ssh: set handshake deadline: %w", err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(rawConn, s.opts.Addr, s.clientConfig())
	if err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("target ssh: handshake %s: %w", s.opts.Addr, err)
	}
	if err := rawConn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, fmt.Errorf("target ssh: clear handshake deadline: %w", err)
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

// Stream исполняет команду в одном SSH-сеансе, передавая stdin/stdout/stderr потоком.
// Контекст закрывает сеанс; результат несёт код возврата/таймаут, потоки читает вызывающий.
func (s *SSH) Stream(ctx context.Context, cmd Command, stdin io.Reader, stdout, stderr io.Writer) (Result, error) {
	if len(cmd.Argv) == 0 {
		return Result{}, errors.New("target ssh: empty command")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("target ssh: %w", err)
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	start := time.Now()
	client, err := s.connect(ctx)
	if err != nil {
		return Result{Duration: time.Since(start)}, err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: new session: %w", err)
	}
	defer session.Close()
	inPipe, err := session.StdinPipe()
	if err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: stdin pipe: %w", err)
	}
	outPipe, err := session.StdoutPipe()
	if err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: stdout pipe: %w", err)
	}
	errPipe, err := session.StderrPipe()
	if err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: stderr pipe: %w", err)
	}
	if err := session.Start(CommandLine(cmd.Argv)); err != nil {
		return Result{Duration: time.Since(start)}, fmt.Errorf("target ssh: start %s: %w", CommandLine(cmd.Argv), err)
	}
	go func() {
		_, _ = io.Copy(inPipe, stdin)
		_ = inPipe.Close()
	}()
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(stdout, outPipe)
		close(outDone)
	}()
	go func() {
		_, _ = io.Copy(stderr, errPipe)
		close(errDone)
	}()
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = session.Close()
		case <-done:
		}
	}()
	runErr := session.Wait()
	close(done)
	// Дожидаемся копировщиков потоков: Wait может вернуться раньше, чем
	// stdin/stdout/stderr полностью прочитаны, и буферы вызывающего ещё пишутся.
	<-outDone
	<-errDone
	result := Result{Duration: time.Since(start)}
	if ctx.Err() != nil || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		result.ExitCode = TimeoutExitCode
		result.TimedOut = true
		return result, nil
	}
	if runErr == nil {
		return result, nil
	}
	if exitErr, ok := errors.AsType[*ssh.ExitError](runErr); ok {
		result.ExitCode = exitErr.ExitStatus()
		return result, nil
	}
	return result, fmt.Errorf("target ssh: stream %s: %w", CommandLine(cmd.Argv), runErr)
}

func (s *SSH) dial(ctx context.Context) (net.Conn, error) {
	dialer := net.Dialer{Timeout: connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.opts.Addr)
	if err != nil {
		return nil, fmt.Errorf("target ssh: dial %s: %w", s.opts.Addr, err)
	}
	return conn, nil
}

func (s *SSH) clientConfig() *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User:            s.opts.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(s.signer)},
		HostKeyCallback: s.verifyHostKey,
		Timeout:         connectTimeout,
	}
}

// TOFU: незнакомый отпечаток пиннится в память и slog, известный сверяется; расхождение фатально.
func (s *SSH) verifyHostKey(_ string, _ net.Addr, key ssh.PublicKey) error {
	fingerprint := ssh.FingerprintSHA256(key)
	pinned, ok, err := s.opts.Pinner.HostKey(s.opts.Host)
	if err != nil {
		return fmt.Errorf("target ssh: host key lookup %s: %w", s.opts.Host, err)
	}
	if ok {
		if pinned != fingerprint {
			return fmt.Errorf("%w: host %s presented %s, pinned %s", ErrHostKeyMismatch, s.opts.Host, fingerprint, pinned)
		}
		return nil
	}
	if err := s.pinHostKey(key, fingerprint); err != nil {
		if current, exists, lookupErr := s.opts.Pinner.HostKey(s.opts.Host); lookupErr == nil && exists && current != fingerprint {
			return fmt.Errorf("%w: host %s presented %s, pinned %s", ErrHostKeyMismatch, s.opts.Host, fingerprint, current)
		}
		return fmt.Errorf("target ssh: pin host key %s: %w", s.opts.Host, err)
	}
	s.log.Info("target host key pinned",
		"host", s.opts.Host, "fingerprint", fingerprint, "key_type", key.Type())
	return nil
}

func (s *SSH) pinHostKey(key ssh.PublicKey, fingerprint string) error {
	if typed, ok := s.opts.Pinner.(HostKeyTypedPinner); ok {
		return typed.PinHostKeyWithType(s.opts.Host, fingerprint, key.Type())
	}
	return s.opts.Pinner.PinHostKey(s.opts.Host, fingerprint)
}

// Буфер с пределом в байтах; лишние байты отбрасываются и помечают обрезку.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining >= len(p) {
		b.buf.Write(p)
		return len(p), nil
	}
	if remaining > 0 {
		b.buf.Write(p[:remaining])
	}
	b.truncated = true
	return len(p), nil
}

func (b *cappedBuffer) bytes() []byte {
	return append([]byte(nil), b.buf.Bytes()...)
}
