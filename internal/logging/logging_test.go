package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestJSONFieldsAndRedaction(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, Options{
		Level:     slog.LevelDebug,
		AddSource: true,
		BaseAttrs: []slog.Attr{slog.String("service", "agent")},
	})
	logger.Info("started",
		slog.String("component", "orchestrator"),
		slog.String("api_key", "sk-supersecret"),
		slog.String("ssh_key", "/secrets/id_ed25519"),
		slog.String("token", "tok-123"),
		slog.String("note", "ok"),
	)
	out := buf.String()
	for _, secret := range []string{"sk-supersecret", "/secrets/id_ed25519", "tok-123"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked: %s", secret, out)
		}
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rec); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	for _, field := range []string{"time", "level", "msg", "source", "service", "component", "api_key", "note"} {
		if _, ok := rec[field]; !ok {
			t.Fatalf("missing field %q in %s", field, out)
		}
	}
	if rec["msg"] != "started" || rec["service"] != "agent" || rec["component"] != "orchestrator" {
		t.Fatalf("unexpected record = %#v", rec)
	}
	if rec["api_key"] != "[REDACTED]" || rec["ssh_key"] != "[REDACTED]" {
		t.Fatalf("redaction failed: %#v", rec)
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, Options{Level: slog.LevelInfo})
	logger.Debug("hidden")
	if buf.Len() != 0 {
		t.Fatalf("debug record must be dropped: %s", buf.String())
	}
	logger.Warn("visible")
	if !strings.Contains(buf.String(), `"msg":"visible"`) {
		t.Fatalf("warn record missing: %s", buf.String())
	}
}

func TestContextLogger(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, Options{Level: slog.LevelInfo})
	ctx := WithLogger(t.Context(), logger)
	if FromContext(ctx) != logger {
		t.Fatal("logger from context mismatch")
	}
	if FromContext(t.Context()) == nil {
		t.Fatal("default logger must not be nil")
	}
}
