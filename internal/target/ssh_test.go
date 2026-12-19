// ssh_test.go: тесты SSH-адаптера на подставном SSH-сервере: коды, потоки, лимиты, таймаут, TOFU.
package target

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const breakCommand = "__break__"

type sshHarness struct {
	host     string
	addr     string
	user     string
	keyPath  string
	hostKey  ssh.Signer
	logBuf   *bytes.Buffer
	logger   *slog.Logger
	server   *fakeSSHServer
	hostPins *fakePinner
}

func newSSHHarness(t *testing.T) *sshHarness {
	t.Helper()
	clientPub, clientKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := ssh.NewPublicKey(clientPub)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := writeTestKey(t, clientKey)
	server := startFakeSSHServer(t, hostSigner, authorized)
	var logBuf bytes.Buffer
	hostPins := newFakePinner()
	return &sshHarness{
		host:     "target",
		addr:     server.addr(),
		user:     "ops",
		keyPath:  keyPath,
		hostKey:  hostSigner,
		logBuf:   &logBuf,
		logger:   slog.New(slog.NewJSONHandler(&logBuf, nil)),
		server:   server,
		hostPins: hostPins,
	}
}

func (h *sshHarness) opts(outputCap int) SSHOptions {
	return SSHOptions{
		Host:      h.host,
		Addr:      h.addr,
		User:      h.user,
		KeyPath:   h.keyPath,
		OutputCap: outputCap,
		Pinner:    h.hostPins,
		Logger:    h.logger,
	}
}

func writeTestKey(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "client_key")
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSSHReadCommandExitAndStreams(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}

	res, err := client.Read(context.Background(), Command{
		Argv: []string{"sh", "-c", "printf out; printf err >&2; exit 3"},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", res.ExitCode)
	}
	if string(res.Stdout) != "out" || string(res.Stderr) != "err" {
		t.Fatalf("streams = %q / %q", res.Stdout, res.Stderr)
	}
	if res.Truncated || res.TimedOut {
		t.Fatalf("unexpected flags: %+v", res)
	}

	res, err = client.Read(context.Background(), Command{Argv: []string{"cat"}, Stdin: []byte("hello\n")})
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if res.ExitCode != 0 || string(res.Stdout) != "hello\n" {
		t.Fatalf("stdin result = %+v", res)
	}

	res, err = client.Exec(context.Background(), Command{Argv: []string{"true"}})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exec exit = %d", res.ExitCode)
	}
}

func TestSSHTruncatesOutput(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(5))
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Read(context.Background(), Command{
		Argv: []string{"sh", "-c", "printf 1234567890; printf abcdef >&2"},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(res.Stdout) != "12345" || string(res.Stderr) != "abcde" {
		t.Fatalf("streams = %q / %q", res.Stdout, res.Stderr)
	}
	if !res.Truncated {
		t.Fatal("expected truncated flag")
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
}

func TestSSHTimeoutReturnsPartialOutput(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := client.Read(ctx, Command{Argv: []string{"sh", "-c", "printf before; sleep 30"}})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("timeout must return result, got error: %v", err)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("timeout result = %+v", res)
	}
	if string(res.Stdout) != "before" {
		t.Fatalf("partial stdout = %q", res.Stdout)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("call hung for %s", elapsed)
	}
}

func TestSSHHostKeyTOFUAndPersistence(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(context.Background(), Command{Argv: []string{"true"}}); err != nil {
		t.Fatalf("first connect: %v", err)
	}
	wantFP := ssh.FingerprintSHA256(h.hostKey.PublicKey())
	pinned, ok, _ := h.hostPins.HostKey(h.host)
	if !ok || pinned != wantFP {
		t.Fatalf("pinned = %q (%v), want %q", pinned, ok, wantFP)
	}
	if keyType := h.hostPins.keyType(h.host); keyType != "ssh-ed25519" {
		t.Fatalf("pinned key type = %q", keyType)
	}
	logs := h.logBuf.String()
	if !strings.Contains(logs, "target host key pinned") || !strings.Contains(logs, wantFP) {
		t.Fatalf("slog missing pinned fingerprint: %s", logs)
	}

	// Повтор после «рестарта»: новый адаптер и восстановленный пиннер, повторного пинания нет.
	restored := newFakePinner()
	restored.put(h.host, pinned, "ssh-ed25519")
	restarted, err := NewSSH(SSHOptions{
		Host: h.host, Addr: h.addr, User: h.user, KeyPath: h.keyPath,
		OutputCap: 1024, Pinner: restored, Logger: h.logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Read(context.Background(), Command{Argv: []string{"true"}}); err != nil {
		t.Fatalf("connect after restart: %v", err)
	}
	if restored.pinCount(h.host) != 0 {
		t.Fatalf("host key was pinned again after restart")
	}
}

func TestSSHHostKeyMismatchIsFatal(t *testing.T) {
	h := newSSHHarness(t)
	h.hostPins.put(h.host, "SHA256:different-fingerprint", "ssh-ed25519")

	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Read(context.Background(), Command{Argv: []string{"true"}})
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("err = %v, want ErrHostKeyMismatch", err)
	}
	if h.server.connCount() != 1 || h.server.sessionCount() != 0 {
		t.Fatalf("conns=%d sessions=%d, want 1/0 (no retry, no session)",
			h.server.connCount(), h.server.sessionCount())
	}
}

func TestSSHTransportErrorNoRetryAndOneSessionPerCall(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Read(context.Background(), Command{Argv: []string{breakCommand}})
	if err == nil {
		t.Fatal("expected transport error")
	}
	if h.server.connCount() != 1 || h.server.sessionCount() != 1 {
		t.Fatalf("conns=%d sessions=%d, want 1/1", h.server.connCount(), h.server.sessionCount())
	}

	for range 2 {
		if _, err := client.Read(context.Background(), Command{Argv: []string{"true"}}); err != nil {
			t.Fatalf("read: %v", err)
		}
	}
	if h.server.connCount() != 3 || h.server.sessionCount() != 3 {
		t.Fatalf("conns=%d sessions=%d, want 3/3 (one session per call)",
			h.server.connCount(), h.server.sessionCount())
	}
}

func TestSSHValidation(t *testing.T) {
	h := newSSHHarness(t)
	o := h.opts(1024)
	o.Host = ""
	if _, err := NewSSH(o); err == nil {
		t.Fatal("expected error for empty host")
	}
	o = h.opts(1024)
	o.Pinner = nil
	if _, err := NewSSH(o); err == nil {
		t.Fatal("expected error for nil pinner")
	}
	o = h.opts(1024)
	o.KeyPath = filepath.Join(t.TempDir(), "missing")
	if _, err := NewSSH(o); err == nil {
		t.Fatal("expected error for unreadable key")
	}
	o = h.opts(0)
	if _, err := NewSSH(o); err == nil {
		t.Fatal("expected error for non-positive output cap")
	}
}

// fakePinner хранит отпечатки в памяти и умеет работать как memory.Store-подобный пиннер.
type fakePinner struct {
	mu      sync.Mutex
	keys    map[string]string
	types   map[string]string
	pins    map[string]int
	lookups int
}

func newFakePinner() *fakePinner {
	return &fakePinner{
		keys:  make(map[string]string),
		types: make(map[string]string),
		pins:  make(map[string]int),
	}
}

func (p *fakePinner) put(host, fp, keyType string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys[host] = fp
	p.types[host] = keyType
}

func (p *fakePinner) HostKey(host string) (string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lookups++
	fp, ok := p.keys[host]
	return fp, ok, nil
}

func (p *fakePinner) PinHostKey(host, fingerprint string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if existing, ok := p.keys[host]; ok && existing != fingerprint {
		return errors.New("fingerprint mismatch")
	}
	p.keys[host] = fingerprint
	p.pins[host]++
	return nil
}

func (p *fakePinner) PinHostKeyWithType(host, fingerprint, keyType string) error {
	if err := p.PinHostKey(host, fingerprint); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.types[host] = keyType
	return nil
}

func (p *fakePinner) keyType(host string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.types[host]
}

func (p *fakePinner) pinCount(host string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pins[host]
}

// Подставной SSH-сервер: исполняет команды локальным sh и считает соединения/сеансы.
type fakeSSHServer struct {
	t      *testing.T
	ln     net.Listener
	cfg    *ssh.ServerConfig
	mu     sync.Mutex
	conns  int
	sess   int
	closed bool
}

func startFakeSSHServer(t *testing.T, hostKey ssh.Signer, authorized ssh.PublicKey) *fakeSSHServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), authorized.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	cfg.AddHostKey(hostKey)
	s := &fakeSSHServer{t: t, ln: ln, cfg: cfg}
	go s.serve()
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		ln.Close()
	})
	return s
}

func (s *fakeSSHServer) addr() string {
	return s.ln.Addr().String()
}

func (s *fakeSSHServer) connCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

func (s *fakeSSHServer) sessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sess
}

func (s *fakeSSHServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns++
		s.mu.Unlock()
		go s.handleConn(conn)
	}
}

func (s *fakeSSHServer) handleConn(raw net.Conn) {
	defer raw.Close()
	sshConn, chans, reqs, err := ssh.NewServerConn(raw, s.cfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		ch, chReqs, err := newChan.Accept()
		if err != nil {
			continue
		}
		s.mu.Lock()
		s.sess++
		s.mu.Unlock()
		go s.handleSession(sshConn, ch, chReqs)
	}
}

func (s *fakeSSHServer) handleSession(sshConn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for req := range reqs {
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
			req.Reply(false, nil)
			continue
		}
		req.Reply(true, nil)
		if payload.Command == breakCommand {
			sshConn.Close()
			return
		}
		wg.Add(1)
		go func(command string) {
			defer wg.Done()
			runSessionCommand(ctx, ch, command)
		}(payload.Command)
	}
	cancel()
	wg.Wait()
	ch.Close()
}

func runSessionCommand(ctx context.Context, ch ssh.Channel, command string) {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Stdin = ch
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	err := cmd.Run()
	status := 0
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			status = exitErr.ExitCode()
		} else {
			status = 1
		}
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
	ch.CloseWrite()
	ch.Close()
}
