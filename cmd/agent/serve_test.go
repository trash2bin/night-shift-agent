// serve_test.go: запуск serve-демона на временных каталогах и ответ status через сокет.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/trash2bin/night-shift-agent/internal/channel/cli"
)

const serveRegistryJSON = `{
  "models": {
    "deepseek-chat": {
      "id": "deepseek-chat",
      "provider": "deepseek",
      "capabilities": {"streaming": true, "tool_calling": true},
      "pricing": {"input_per_million": 1, "output_per_million": 2}
    }
  },
  "providers": {
    "deepseek": {"name": "deepseek", "retries": 1, "timeout_ms": 5000, "error_patterns": []}
  },
  "pools": {"smart": ["deepseek"]}
}`

func writeServeTestKey(t *testing.T, dir string) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "target_key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServeStartsControlSocketAndServesStatus(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(registryPath, []byte(serveRegistryJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := writeServeTestKey(t, dir)
	pythonPath := filepath.Join(dir, "python3")
	if err := os.WriteFile(pythonPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "control.sock")
	cfgPath := filepath.Join(dir, "config.json")
	cfgJSON := `{
  "model": "deepseek-chat",
  "pool": "smart",
  "model_registry": "` + registryPath + `",
  "state_dir": "` + stateDir + `",
  "journal_path": "` + filepath.Join(stateDir, "journal.jsonl") + `",
  "control_socket": "` + socketPath + `",
  "sandbox": {"python": "` + pythonPath + `", "workspace_root": "` + stateDir + `"}
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-test-key")
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.example.invalid/v1")
	t.Setenv("TARGET_SSH_HOST", "target")
	t.Setenv("TARGET_SSH_USER", "ops")
	t.Setenv("TARGET_SSH_KEY", keyPath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan error, 1)
	go func() { done <- runServe(ctx, cfgPath, logger) }()

	client := cli.New(socketPath)
	var output bytes.Buffer
	deadline := time.Now().Add(5 * time.Second)
	for {
		output.Reset()
		err := client.Run(ctx, "status", nil, &output)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not answer status: %v", err)
		}
		select {
		case serveErr := <-done:
			t.Fatalf("serve exited early: %v", serveErr)
		default:
		}
		if _, statErr := os.Stat(socketPath); statErr != nil {
			select {
			case serveErr := <-done:
				t.Fatalf("serve exited before socket appeared: %v", serveErr)
			default:
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.TrimSpace(output.String()) != "[]" {
		t.Fatalf("status = %q, want []", output.String())
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop after context cancel")
	}
	if _, err := os.Stat(socketPath); !os.IsNotExist(err) {
		t.Fatalf("control socket still exists after shutdown: %v", err)
	}
	if conn, err := net.DialTimeout("unix", socketPath, 100*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("control socket still accepts connections after shutdown")
	}
}
