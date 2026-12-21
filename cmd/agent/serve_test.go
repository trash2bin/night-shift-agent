// serve_test.go: запуск serve-демона на временных каталогах и ответ status через сокет.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net"
	"net/http"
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
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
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

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	webAddr := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan error, 1)
	go func() { done <- runServeOn(ctx, cfgPath, logger, webAddr) }()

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
	if info, err := os.Stat(stateDir); err != nil {
		t.Fatalf("stat state dir: %v", err)
	} else if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("state dir mode = %o, want 700", perm)
	}
	httpClient := &http.Client{Timeout: time.Second}
	var webBody []byte
	deadline = time.Now().Add(5 * time.Second)
	for {
		resp, getErr := httpClient.Get("http://" + webAddr + "/")
		if getErr == nil {
			webBody, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(webBody), "<title>Tasks</title>") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("web interface did not answer: err=%v body=%s", getErr, webBody)
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := httpClient.Get("http://" + webAddr + "/tasks")
	if err != nil {
		t.Fatal(err)
	}
	webBody, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(webBody)) != "[]" {
		t.Fatalf("tcp api status = %d body=%q", resp.StatusCode, webBody)
	}
	resp, err = httpClient.Get("http://" + webAddr + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	webBody, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(webBody), `id="admin-app"`) {
		t.Fatalf("admin page = %d body=%s", resp.StatusCode, webBody)
	}
	resp, err = httpClient.Get("http://" + webAddr + "/api/admin/state")
	if err != nil {
		t.Fatal(err)
	}
	var adminState struct {
		TargetHost string                 `json:"target_host"`
		Watcher    struct{ Enabled bool } `json:"watcher"`
		Config     map[string]any         `json:"config"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&adminState); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || adminState.TargetHost != "target" ||
		adminState.Watcher.Enabled || adminState.Config["model"] != "deepseek-chat" {
		t.Fatalf("admin state status=%d state=%+v", resp.StatusCode, adminState)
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
	if resp, err := httpClient.Get("http://" + webAddr + "/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("web listener still accepts connections after shutdown")
	}
}

func TestServeRejectsLooseStateDirWithoutChmod(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.Mkdir(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(registryPath, []byte(serveRegistryJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := writeServeTestKey(t, dir)
	cfgPath := filepath.Join(dir, "config.json")
	cfgJSON := `{
  "model": "deepseek-chat",
  "pool": "smart",
  "model_registry": "` + registryPath + `",
  "state_dir": "` + stateDir + `",
  "journal_path": "` + filepath.Join(stateDir, "journal.jsonl") + `",
  "control_socket": "` + filepath.Join(dir, "control.sock") + `"
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-test-key")
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.example.invalid/v1")
	t.Setenv("TARGET_SSH_HOST", "target")
	t.Setenv("TARGET_SSH_USER", "ops")
	t.Setenv("TARGET_SSH_KEY", keyPath)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runServeOn(context.Background(), cfgPath, logger, "127.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("runServeOn error = %v, want state dir permission error", err)
	}
	info, statErr := os.Stat(stateDir)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Fatalf("state dir mode = %o, want unchanged 755", perm)
	}
}

func TestServeRejectsUnknownModelPoolOnStart(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(registryPath, []byte(serveRegistryJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := writeServeTestKey(t, dir)
	cfgPath := filepath.Join(dir, "config.json")
	cfgJSON := `{
  "model": "deepseek-chat",
  "pool": "missing",
  "model_registry": "` + registryPath + `",
  "state_dir": "` + stateDir + `",
  "journal_path": "` + filepath.Join(stateDir, "journal.jsonl") + `",
  "control_socket": "` + filepath.Join(dir, "control.sock") + `"
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-test-key")
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.example.invalid/v1")
	t.Setenv("TARGET_SSH_HOST", "target")
	t.Setenv("TARGET_SSH_USER", "ops")
	t.Setenv("TARGET_SSH_KEY", keyPath)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runServeOn(context.Background(), cfgPath, logger, "127.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), `"pool"`) {
		t.Fatalf("runServeOn error = %v, want unknown pool error naming config key", err)
	}
}

func TestServeStartsWithEnabledPausedWatcherAndIntervalOverride(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	registryPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(registryPath, []byte(serveRegistryJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := writeServeTestKey(t, dir)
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
  "watcher_enabled": true,
  "watcher_interval": "15m"
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	adminPath := filepath.Join(stateDir, "admin.json")
	if err := os.WriteFile(adminPath, []byte(`{"version":1,"settings":{"watcher_paused":true,"watcher_interval":"45s"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-test-key")
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.example.invalid/v1")
	t.Setenv("TARGET_SSH_HOST", "target")
	t.Setenv("TARGET_SSH_USER", "ops")
	t.Setenv("TARGET_SSH_KEY", keyPath)

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	webAddr := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan error, 1)
	go func() { done <- runServeOn(ctx, cfgPath, logger, webAddr) }()

	httpClient := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	var watcherState struct {
		Enabled          bool   `json:"enabled"`
		Paused           bool   `json:"paused"`
		Interval         string `json:"interval"`
		DefaultInterval  string `json:"default_interval"`
		IntervalOverride string `json:"interval_override"`
		Stats            struct {
			Ticks int `json:"ticks"`
		} `json:"stats"`
	}
	for {
		resp, getErr := httpClient.Get("http://" + webAddr + "/api/admin/state")
		if getErr == nil {
			var payload struct {
				Watcher struct {
					Enabled          bool   `json:"enabled"`
					Paused           bool   `json:"paused"`
					Interval         string `json:"interval"`
					DefaultInterval  string `json:"default_interval"`
					IntervalOverride string `json:"interval_override"`
					Stats            struct {
						Ticks int `json:"ticks"`
					} `json:"stats"`
				} `json:"watcher"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			if decodeErr == nil && resp.StatusCode == http.StatusOK {
				watcherState.Enabled = payload.Watcher.Enabled
				watcherState.Paused = payload.Watcher.Paused
				watcherState.Interval = payload.Watcher.Interval
				watcherState.DefaultInterval = payload.Watcher.DefaultInterval
				watcherState.IntervalOverride = payload.Watcher.IntervalOverride
				watcherState.Stats.Ticks = payload.Watcher.Stats.Ticks
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not answer admin state: %v", getErr)
		}
		select {
		case serveErr := <-done:
			t.Fatalf("serve exited early: %v", serveErr)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !watcherState.Enabled || !watcherState.Paused || watcherState.Interval != "45s" ||
		watcherState.DefaultInterval != "15m0s" || watcherState.IntervalOverride != "45s" ||
		watcherState.Stats.Ticks != 0 {
		t.Fatalf("watcher state = %+v", watcherState)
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
}
