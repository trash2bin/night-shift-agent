package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
)

type Options struct {
	Level     slog.Leveler
	AddSource bool
	BaseAttrs []slog.Attr
}

func New(w io.Writer, opts Options) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	level := opts.Level
	if level == nil {
		level = slog.LevelInfo
	}
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{
		AddSource:   opts.AddSource,
		Level:       level,
		ReplaceAttr: redact,
	})
	base := make([]any, 0, len(opts.BaseAttrs)*2)
	for _, attr := range opts.BaseAttrs {
		base = append(base, attr)
	}
	return slog.New(handler).With(base...)
}

func Default() *slog.Logger {
	return New(os.Stdout, Options{
		Level:     slog.LevelInfo,
		AddSource: true,
		BaseAttrs: []slog.Attr{slog.String("service", "agent")},
	})
}

func redact(_ []string, attr slog.Attr) slog.Attr {
	if sensitiveKey(attr.Key) {
		return slog.String(attr.Key, "[REDACTED]")
	}
	if attr.Value.Kind() == slog.KindString {
		v := attr.Value.String()
		if strings.Contains(v, "-----BEGIN") && strings.Contains(v, "PRIVATE KEY-----") {
			return slog.String(attr.Key, "[REDACTED]")
		}
		if strings.HasPrefix(v, "sk-") {
			return slog.String(attr.Key, "[REDACTED]")
		}
	}
	return attr
}

func sensitiveKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	switch k {
	case "key", "token", "authorization", "password", "passwd", "secret",
		"api_key", "apikey", "access_token", "refresh_token", "private_key", "ssh_key":
		return true
	}
	for _, part := range []string{"api_key", "secret", "password", "private_key", "ssh_key"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, logger)
}

func FromContext(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok && l != nil {
		return l
	}
	return Default()
}

type loggerKey struct{}
