// launcher.go: общая сборка лончера песочницы, политики доступа и окружения скрипта.
package sandbox

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Пределы моста target_read: строка запроса, число запросов за прогон и частота (контракт).
const (
	BridgeMaxLineBytes = 64 * 1024
	BridgeMaxRequests  = 100
	BridgeRateLimit    = 20
	BridgeRateWindow   = time.Second
)

// Политика путей, rlimits и окружения песочницы; значения задаются конфигурацией.
type Policy struct {
	ReadDirs         []string `json:"read_dirs"`
	ReadFiles        []string `json:"read_files"`
	ReadWriteFiles   []string `json:"read_write_files"`
	LoaderGlobs      []string `json:"loader_globs"`
	RLimitASBytes    uint64   `json:"rlimit_as_bytes"`
	RLimitFSIZEBytes uint64   `json:"rlimit_fsize_bytes"`
	RLimitNOFILE     uint64   `json:"rlimit_nofile"`
	RLimitNPROC      uint64   `json:"rlimit_nproc"`
}

// Проверяет, что политика не пустая и все пределы положительны.
func (p Policy) Validate() error {
	for _, item := range []struct {
		name   string
		values []string
	}{
		{"read_dirs", p.ReadDirs},
		{"read_files", p.ReadFiles},
		{"read_write_files", p.ReadWriteFiles},
		{"loader_globs", p.LoaderGlobs},
	} {
		if len(item.values) == 0 {
			return fmt.Errorf("sandbox policy: %s must not be empty", item.name)
		}
		for _, value := range item.values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("sandbox policy: %s contains an empty path", item.name)
			}
		}
	}
	for _, item := range []struct {
		name  string
		value uint64
	}{
		{"rlimit_as_bytes", p.RLimitASBytes},
		{"rlimit_fsize_bytes", p.RLimitFSIZEBytes},
		{"rlimit_nofile", p.RLimitNOFILE},
		{"rlimit_nproc", p.RLimitNPROC},
	} {
		if item.value == 0 {
			return fmt.Errorf("sandbox policy: %s must be positive", item.name)
		}
	}
	return nil
}

// Параметры лончера; интерпретатор задаётся конфигом, остальное — явной политикой и окружением.
type LauncherOptions struct {
	Binary        string
	Interpreter   string
	WorkspaceRoot string
	Logger        *slog.Logger
	Policy        Policy
	Env           map[string]string
}

// Лончер запускает скрипты в отдельном дочернем процессе с Landlock.
type Launcher struct {
	binary        string
	interpreter   string
	workspaceRoot string
	logger        *slog.Logger
	policy        Policy
	env           map[string]string
}

var reservedEnvKeys = map[string]struct{}{
	"HOME": {}, "TMPDIR": {}, "TMP": {}, "TEMP": {},
}

var secretEnvSuffixes = []string{"_KEY", "_TOKEN", "_SECRET", "_PASSWORD"}

// NewLauncher проверяет политику, окружение, интерпретатор и каталог прогонов.
func NewLauncher(opts LauncherOptions) (*Launcher, error) {
	if err := opts.Policy.Validate(); err != nil {
		return nil, err
	}
	if err := validateEnv(opts.Env); err != nil {
		return nil, err
	}
	binary := opts.Binary
	if binary == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("sandbox: resolve executable: %w", err)
		}
		binary = exe
	}
	if !filepath.IsAbs(binary) {
		abs, err := filepath.Abs(binary)
		if err != nil {
			return nil, fmt.Errorf("sandbox: binary path: %w", err)
		}
		binary = abs
	}
	if strings.TrimSpace(opts.Interpreter) == "" {
		return nil, errors.New("sandbox: interpreter is required")
	}
	interpreter := opts.Interpreter
	if !filepath.IsAbs(interpreter) {
		found, err := exec.LookPath(interpreter)
		if err != nil {
			return nil, fmt.Errorf("sandbox: interpreter %q not found: %w", interpreter, err)
		}
		interpreter = found
	}
	info, err := os.Stat(interpreter)
	if err != nil {
		return nil, fmt.Errorf("sandbox: interpreter %s: %w", interpreter, err)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("sandbox: interpreter %s is not executable", interpreter)
	}
	root := opts.WorkspaceRoot
	if root == "" {
		root = os.TempDir()
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("sandbox: workspace root %s is not a directory", root)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	policy := clonePolicy(opts.Policy)
	env := make(map[string]string, len(opts.Env))
	for k, v := range opts.Env {
		env[k] = v
	}
	return &Launcher{
		binary:        binary,
		interpreter:   interpreter,
		workspaceRoot: root,
		logger:        logger,
		policy:        policy,
		env:           env,
	}, nil
}

func validateEnv(env map[string]string) error {
	for key, value := range env {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(key, 0) {
			return fmt.Errorf("sandbox env: invalid key %q", key)
		}
		if _, ok := reservedEnvKeys[strings.ToUpper(key)]; ok {
			return fmt.Errorf("sandbox env: key %q is managed by the sandbox", key)
		}
		upper := strings.ToUpper(key)
		for _, suffix := range secretEnvSuffixes {
			if strings.HasSuffix(upper, suffix) {
				return fmt.Errorf("sandbox env: secret-like key %q is forbidden", key)
			}
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("sandbox env: value for %q contains NUL", key)
		}
	}
	return nil
}

// childEnv собирает окружение скрипта: настроенные ключи плюс HOME/TMP внутри каталога прогона.
func childEnv(workspace string, configured map[string]string) []string {
	values := make(map[string]string, len(configured)+4)
	for k, v := range configured {
		values[k] = v
	}
	values["HOME"] = workspace
	values["TMPDIR"] = workspace
	values["TMP"] = workspace
	values["TEMP"] = workspace
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func clonePolicy(policy Policy) Policy {
	return Policy{
		ReadDirs:         append([]string(nil), policy.ReadDirs...),
		ReadFiles:        append([]string(nil), policy.ReadFiles...),
		ReadWriteFiles:   append([]string(nil), policy.ReadWriteFiles...),
		LoaderGlobs:      append([]string(nil), policy.LoaderGlobs...),
		RLimitASBytes:    policy.RLimitASBytes,
		RLimitFSIZEBytes: policy.RLimitFSIZEBytes,
		RLimitNOFILE:     policy.RLimitNOFILE,
		RLimitNPROC:      policy.RLimitNPROC,
	}
}
