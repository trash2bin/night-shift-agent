// sandbox.go: связывает настройки песочницы из конфига с лончером internal/sandbox.
package orchestrator

import (
	"log/slog"

	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
)

// SandboxLauncherOptions переносит секцию sandbox конфига в параметры лончера.
func SandboxLauncherOptions(cfg config.Config, logger *slog.Logger) sandbox.LauncherOptions {
	s := cfg.Sandbox
	env := make(map[string]string, len(s.Env))
	for key, value := range s.Env {
		env[key] = value
	}
	return sandbox.LauncherOptions{
		Interpreter:   s.Python,
		WorkspaceRoot: s.WorkspaceRoot,
		Logger:        logger,
		Policy: sandbox.Policy{
			ReadDirs:         append([]string(nil), s.ReadDirs...),
			ReadFiles:        append([]string(nil), s.ReadFiles...),
			ReadWriteFiles:   append([]string(nil), s.ReadWriteFiles...),
			LoaderGlobs:      append([]string(nil), s.LoaderGlobs...),
			RLimitASBytes:    s.RLimitASBytes,
			RLimitFSIZEBytes: s.RLimitFSIZEBytes,
			RLimitNOFILE:     s.RLimitNOFILE,
			RLimitNPROC:      s.RLimitNPROC,
		},
		Env: env,
	}
}

// NewSandboxLauncher собирает лончер песочницы по конфигу сервиса.
func NewSandboxLauncher(cfg config.Config, logger *slog.Logger) (*sandbox.Launcher, error) {
	return sandbox.NewLauncher(SandboxLauncherOptions(cfg, logger))
}
