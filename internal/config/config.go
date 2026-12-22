package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

const DefaultConfigPath = "/etc/agent/config.json"

type Duration time.Duration

func (d Duration) Duration() time.Duration {
	return time.Duration(d)
}

func (d Duration) String() string {
	return time.Duration(d).String()
}

func (d *Duration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.New("must be a Go duration string")
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid Go duration %q", raw)
	}
	if parsed <= 0 {
		return fmt.Errorf("duration %q must be positive", raw)
	}
	*d = Duration(parsed)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// Настройки песочницы run_script: интерпретатор, allowlist путей, окружение и rlimits.
type SandboxConfig struct {
	Python           string            `json:"python"`
	WorkspaceRoot    string            `json:"workspace_root"`
	ReadDirs         []string          `json:"read_dirs"`
	ReadFiles        []string          `json:"read_files"`
	ReadWriteFiles   []string          `json:"read_write_files"`
	LoaderGlobs      []string          `json:"loader_globs"`
	Env              map[string]string `json:"env"`
	RLimitASBytes    uint64            `json:"rlimit_as_bytes"`
	RLimitFSIZEBytes uint64            `json:"rlimit_fsize_bytes"`
	RLimitNOFILE     uint64            `json:"rlimit_nofile"`
	RLimitNPROC      uint64            `json:"rlimit_nproc"`
}

type Config struct {
	Model                     string        `json:"model"`
	Pool                      string        `json:"pool"`
	Language                  string        `json:"language"`
	ModelRegistry             string        `json:"model_registry"`
	StateDir                  string        `json:"state_dir"`
	JournalPath               string        `json:"journal_path"`
	ControlSocket             string        `json:"control_socket"`
	GateRules                 string        `json:"gate_rules"`
	GatePolicy                string        `json:"gate_policy"`
	PlansPerTask              int           `json:"plans_per_task"`
	VerifyRounds              int           `json:"verify_rounds"`
	PlanMaxActions            int           `json:"plan_max_actions"`
	PlanAddBatchMax           int           `json:"plan_add_batch_max"`
	PlanAddCallsMax           int           `json:"plan_add_calls_max"`
	PlanActionRepeatMax       int           `json:"plan_action_repeat_max"`
	PlanPoolResetOnNewPlan    bool          `json:"plan_pool_reset_on_new_plan"`
	DisableAskUser            bool          `json:"disable_ask_user"`
	ScriptMaxLines            int           `json:"script_max_lines"`
	Replies                   int           `json:"replies"`
	TaskTimeout               Duration      `json:"task_timeout"`
	ScriptOutputCap           int           `json:"script_output_cap"`
	ReadOutputCap             int           `json:"read_output_cap"`
	FileBackupMaxBytes        int           `json:"file_backup_max_bytes"`
	CommandTimeout            Duration      `json:"command_timeout"`
	CommandTimeoutMax         Duration      `json:"command_timeout_max"`
	MemoryNotes               int           `json:"memory_notes"`
	MemoryNoteMaxBytes        int           `json:"memory_note_max_bytes"`
	SessionMaxTurns           int           `json:"session_max_turns"`
	SessionMaxToolCalls       int           `json:"session_max_tool_calls"`
	SessionMaxDuration        Duration      `json:"session_max_duration"`
	SessionMaxCostUSD         float64       `json:"session_max_cost_usd"`
	ParkingTTL                Duration      `json:"parking_ttl"`
	ToolParallelism           int           `json:"tool_parallelism"`
	ToolRatePerSecond         int           `json:"tool_rate_per_second"`
	ToolRateBurst             int           `json:"tool_rate_burst"`
	ExtraTurns                int           `json:"extra_turns"`
	WatcherEnabled            bool          `json:"watcher_enabled"`
	WatcherInterval           Duration      `json:"watcher_interval"`
	WatcherCooldown           Duration      `json:"watcher_cooldown"`
	WatcherKeepConversation   bool          `json:"watcher_keep_conversation"`
	WatcherContextMaxMessages int           `json:"watcher_context_max_messages"`
	WatcherMaxTurns           int           `json:"watcher_max_turns"`
	WatcherMaxToolCalls       int           `json:"watcher_max_tool_calls"`
	WatcherMaxDuration        Duration      `json:"watcher_max_duration"`
	WatcherRunsMax            int           `json:"watcher_runs_max"`
	MetricsHTTPSPort          int           `json:"metrics_https_port"`
	MetricsBackupDirs         []string      `json:"metrics_backup_dirs"`
	DBDefaultHost             string        `json:"db_default_host"`
	DBDefaultPort             int           `json:"db_default_port"`
	DBDefaultDatabase         string        `json:"db_default_database"`
	DBSuperuser               string        `json:"db_superuser"`
	DBAllowedHosts            []string      `json:"db_allowed_hosts"`
	DBQueryMaxRows            int           `json:"db_query_max_rows"`
	DBPreviewExamplesMax      int           `json:"db_preview_examples_max"`
	DBMaxRowsPerAction        int           `json:"db_max_rows_per_action"`
	DBSnapshotMaxRows         int           `json:"db_snapshot_max_rows"`
	DBStatementTimeout        Duration      `json:"db_statement_timeout"`
	DBLockTimeout             Duration      `json:"db_lock_timeout"`
	DBIdleInTxTimeout         Duration      `json:"db_idle_in_transaction_timeout"`
	DBQueryTimeout            Duration      `json:"db_query_timeout"`
	DBExecTimeout             Duration      `json:"db_exec_timeout"`
	DBDumpTimeout             Duration      `json:"db_dump_timeout"`
	DBRestoreTimeout          Duration      `json:"db_restore_timeout"`
	DBDumpLockTimeout         Duration      `json:"db_dump_lock_timeout"`
	Sandbox                   SandboxConfig `json:"sandbox"`
}

func DefaultConfig() Config {
	return Config{
		Language:                  "ru",
		ModelRegistry:             "/etc/agent/models.json",
		StateDir:                  "/var/lib/agent",
		JournalPath:               "/var/log/agent/journal.jsonl",
		ControlSocket:             "/var/lib/agent/control.sock",
		PlansPerTask:              10,
		VerifyRounds:              3,
		PlanMaxActions:            20,
		PlanAddBatchMax:           20,
		PlanAddCallsMax:           10,
		PlanActionRepeatMax:       5,
		ScriptMaxLines:            120,
		Replies:                   20,
		TaskTimeout:               Duration(30 * time.Minute),
		ScriptOutputCap:           262144,
		ReadOutputCap:             262144,
		FileBackupMaxBytes:        16 * 1024 * 1024,
		CommandTimeout:            Duration(30 * time.Second),
		CommandTimeoutMax:         Duration(300 * time.Second),
		MemoryNotes:               40,
		MemoryNoteMaxBytes:        4096,
		SessionMaxTurns:           60,
		SessionMaxToolCalls:       300,
		SessionMaxDuration:        Duration(30 * time.Minute),
		SessionMaxCostUSD:         -1,
		ParkingTTL:                Duration(876000 * time.Hour),
		ToolParallelism:           6,
		ToolRatePerSecond:         50,
		ToolRateBurst:             10,
		ExtraTurns:                2,
		WatcherInterval:           Duration(15 * time.Minute),
		WatcherCooldown:           Duration(15 * time.Minute),
		WatcherContextMaxMessages: 40,
		WatcherMaxTurns:           8,
		WatcherMaxToolCalls:       20,
		WatcherMaxDuration:        Duration(2 * time.Minute),
		WatcherRunsMax:            100,
		MetricsHTTPSPort:          443,
		MetricsBackupDirs:         []string{"/var/backups"},
		DBDefaultDatabase:         "postgres",
		DBSuperuser:               "postgres",
		DBAllowedHosts:            []string{"localhost", "127.0.0.1", "::1"},
		DBQueryMaxRows:            500,
		DBPreviewExamplesMax:      5,
		DBMaxRowsPerAction:        1000,
		DBSnapshotMaxRows:         1000,
		DBStatementTimeout:        Duration(10 * time.Second),
		DBLockTimeout:             Duration(2 * time.Second),
		DBIdleInTxTimeout:         Duration(15 * time.Second),
		DBQueryTimeout:            Duration(15 * time.Second),
		DBExecTimeout:             Duration(60 * time.Second),
		DBDumpTimeout:             Duration(600 * time.Second),
		DBRestoreTimeout:          Duration(600 * time.Second),
		DBDumpLockTimeout:         Duration(30 * time.Second),
		Sandbox: SandboxConfig{
			Python:         "python3",
			ReadDirs:       []string{"/usr/lib", "/usr/local/lib", "/lib", "/lib64", "/usr/lib64"},
			ReadFiles:      []string{"/dev/urandom", "/dev/zero"},
			ReadWriteFiles: []string{"/dev/null"},
			LoaderGlobs:    []string{"/lib*/ld-*.so*", "/usr/lib*/ld-*.so*", "/lib/*-linux-gnu/ld-*.so*", "/usr/lib/*-linux-gnu/ld-*.so*"},
			Env: map[string]string{
				"PATH":                    "/usr/local/bin:/usr/bin:/bin",
				"LANG":                    "C.UTF-8",
				"LC_ALL":                  "C.UTF-8",
				"PYTHONDONTWRITEBYTECODE": "1",
			},
			RLimitASBytes:    512 * 1024 * 1024,
			RLimitFSIZEBytes: 16 * 1024 * 1024,
			RLimitNOFILE:     64,
			RLimitNPROC:      64,
		},
	}
}

func (c Config) GateRulesPath() string {
	if c.GateRules != "" {
		return c.GateRules
	}
	return filepath.Join(c.StateDir, "gate-rules.jsonc")
}

func (c Config) GatePolicyPath() string {
	if c.GatePolicy != "" {
		return c.GatePolicy
	}
	return filepath.Join(c.StateDir, "gate-policy.jsonc")
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	cfg := DefaultConfig()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		if field, ferr := fieldError(data); field != "" {
			return nil, fmt.Errorf("config %s: field %q: %w", path, field, ferr)
		}
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("config %s: unexpected trailing data", path)
	}

	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) == nil {
		if _, ok := raw["control_socket"]; !ok {
			cfg.ControlSocket = filepath.Join(cfg.StateDir, "control.sock")
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *Config) Validate() error {
	for _, f := range []struct {
		name  string
		value string
	}{
		{"model", c.Model},
		{"pool", c.Pool},
		{"language", c.Language},
		{"model_registry", c.ModelRegistry},
		{"state_dir", c.StateDir},
		{"journal_path", c.JournalPath},
		{"control_socket", c.ControlSocket},
	} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("field %q: must not be empty", f.name)
		}
	}
	if err := ValidateStateDirPath(c.StateDir); err != nil {
		return fmt.Errorf("field %q: %w", "state_dir", err)
	}

	for _, f := range []struct {
		name  string
		value int
	}{
		{"plans_per_task", c.PlansPerTask},
		{"verify_rounds", c.VerifyRounds},
		{"plan_max_actions", c.PlanMaxActions},
		{"plan_add_batch_max", c.PlanAddBatchMax},
		{"plan_add_calls_max", c.PlanAddCallsMax},
		{"plan_action_repeat_max", c.PlanActionRepeatMax},
		{"script_max_lines", c.ScriptMaxLines},
		{"replies", c.Replies},
		{"session_max_turns", c.SessionMaxTurns},
		{"session_max_tool_calls", c.SessionMaxToolCalls},
		{"watcher_max_turns", c.WatcherMaxTurns},
		{"watcher_max_tool_calls", c.WatcherMaxToolCalls},
	} {
		if f.value == 0 || f.value < -1 {
			return fmt.Errorf("field %q: must be -1 or positive", f.name)
		}
	}

	for _, f := range []struct {
		name  string
		value int
	}{
		{"script_output_cap", c.ScriptOutputCap},
		{"read_output_cap", c.ReadOutputCap},
		{"file_backup_max_bytes", c.FileBackupMaxBytes},
		{"memory_notes", c.MemoryNotes},
		{"memory_note_max_bytes", c.MemoryNoteMaxBytes},
		{"watcher_context_max_messages", c.WatcherContextMaxMessages},
		{"watcher_runs_max", c.WatcherRunsMax},
		{"tool_parallelism", c.ToolParallelism},
		{"tool_rate_per_second", c.ToolRatePerSecond},
		{"tool_rate_burst", c.ToolRateBurst},
	} {
		if f.value <= 0 {
			return fmt.Errorf("field %q: must be positive", f.name)
		}
	}
	if c.ExtraTurns < 0 {
		return errors.New(`field "extra_turns": must not be negative`)
	}
	if err := c.validateWatcher(); err != nil {
		return err
	}
	if err := c.validateDB(); err != nil {
		return err
	}
	if err := c.Sandbox.Validate(); err != nil {
		return err
	}

	if c.WatcherInterval.Duration() < time.Second || c.WatcherInterval.Duration() > 24*time.Hour {
		return errors.New(`field "watcher_interval": must be between 1s and 24h`)
	}
	if c.WatcherMaxDuration.Duration() < time.Millisecond {
		return errors.New(`field "watcher_max_duration": must be at least 1ms`)
	}
	for _, f := range []struct {
		name  string
		value Duration
	}{
		{"task_timeout", c.TaskTimeout},
		{"command_timeout", c.CommandTimeout},
		{"command_timeout_max", c.CommandTimeoutMax},
		{"session_max_duration", c.SessionMaxDuration},
		{"parking_ttl", c.ParkingTTL},
		{"watcher_interval", c.WatcherInterval},
		{"watcher_cooldown", c.WatcherCooldown},
		{"watcher_max_duration", c.WatcherMaxDuration},
	} {
		if f.value.Duration() <= 0 {
			return fmt.Errorf("field %q: must be a positive Go duration", f.name)
		}
	}
	return nil
}

var (
	dbNameRE      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
	dbSuperuserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,62}$`)
	dbHostRE      = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)
)

func (c *Config) validateWatcher() error {
	if c.MetricsHTTPSPort < 1 || c.MetricsHTTPSPort > 65535 {
		return errors.New(`field "metrics_https_port": must be between 1 and 65535`)
	}
	for _, dir := range c.MetricsBackupDirs {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsAny(dir, "\x00\r\n") {
			return fmt.Errorf(`field "metrics_backup_dirs": %q must be a clean absolute path`, dir)
		}
	}
	return nil
}

func (c *Config) validateDB() error {
	if !validDBName(c.DBDefaultDatabase) {
		return fmt.Errorf(`field "db_default_database": must be a simple database name`)
	}
	if !dbSuperuserRE.MatchString(c.DBSuperuser) {
		return fmt.Errorf(`field "db_superuser": must be a simple PostgreSQL role name`)
	}
	if c.DBDefaultPort < 0 || c.DBDefaultPort > 65535 {
		return fmt.Errorf(`field "db_default_port": must be between 0 and 65535`)
	}
	if strings.ContainsAny(c.DBDefaultHost, " \t\r\n\x00") || (c.DBDefaultHost != "" && !dbHostRE.MatchString(c.DBDefaultHost)) {
		return fmt.Errorf(`field "db_default_host": invalid host`)
	}
	if len(c.DBAllowedHosts) == 0 {
		return fmt.Errorf(`field "db_allowed_hosts": must not be empty`)
	}
	seen := map[string]bool{}
	allowed := false
	for _, host := range c.DBAllowedHosts {
		if strings.TrimSpace(host) == "" || host != strings.TrimSpace(host) ||
			strings.ContainsAny(host, " \t\r\n\x00") || !dbHostRE.MatchString(host) {
			return fmt.Errorf(`field "db_allowed_hosts": invalid host %q`, host)
		}
		if seen[host] {
			return fmt.Errorf(`field "db_allowed_hosts": duplicate host %q`, host)
		}
		seen[host] = true
		if host == c.DBDefaultHost {
			allowed = true
		}
	}
	if c.DBDefaultHost != "" && !allowed {
		return fmt.Errorf(`field "db_default_host": must be listed in "db_allowed_hosts"`)
	}
	for _, f := range []struct {
		name  string
		value int
	}{
		{"db_query_max_rows", c.DBQueryMaxRows},
		{"db_preview_examples_max", c.DBPreviewExamplesMax},
		{"db_max_rows_per_action", c.DBMaxRowsPerAction},
		{"db_snapshot_max_rows", c.DBSnapshotMaxRows},
	} {
		if f.value <= 0 {
			return fmt.Errorf(`field %q: must be positive`, f.name)
		}
	}
	for _, f := range []struct {
		name  string
		value Duration
	}{
		{"db_statement_timeout", c.DBStatementTimeout},
		{"db_lock_timeout", c.DBLockTimeout},
		{"db_idle_in_transaction_timeout", c.DBIdleInTxTimeout},
		{"db_query_timeout", c.DBQueryTimeout},
		{"db_exec_timeout", c.DBExecTimeout},
		{"db_dump_timeout", c.DBDumpTimeout},
		{"db_restore_timeout", c.DBRestoreTimeout},
		{"db_dump_lock_timeout", c.DBDumpLockTimeout},
	} {
		if f.value.Duration() <= 0 {
			return fmt.Errorf(`field %q: must be a positive Go duration`, f.name)
		}
	}
	return nil
}

func validDBName(name string) bool {
	if !dbNameRE.MatchString(name) {
		return false
	}
	return !strings.Contains(name, "..")
}

func (s SandboxConfig) Validate() error {
	if strings.TrimSpace(s.Python) == "" {
		return errors.New(`field "sandbox.python": must not be empty`)
	}
	if strings.ContainsRune(s.WorkspaceRoot, 0) {
		return errors.New(`field "sandbox.workspace_root": must not contain NUL`)
	}
	for _, item := range []struct {
		name   string
		values []string
	}{
		{"read_dirs", s.ReadDirs},
		{"read_files", s.ReadFiles},
		{"read_write_files", s.ReadWriteFiles},
		{"loader_globs", s.LoaderGlobs},
	} {
		if len(item.values) == 0 {
			return fmt.Errorf(`field "sandbox.%s": must not be empty`, item.name)
		}
		for _, value := range item.values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf(`field "sandbox.%s": contains an empty entry`, item.name)
			}
		}
	}
	for _, item := range []struct {
		name  string
		value uint64
	}{
		{"rlimit_as_bytes", s.RLimitASBytes},
		{"rlimit_fsize_bytes", s.RLimitFSIZEBytes},
		{"rlimit_nofile", s.RLimitNOFILE},
		{"rlimit_nproc", s.RLimitNPROC},
	} {
		if item.value == 0 {
			return fmt.Errorf(`field "sandbox.%s": must be positive`, item.name)
		}
	}
	for key, value := range s.Env {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "=\x00") {
			return fmt.Errorf(`field "sandbox.env": invalid key %q`, key)
		}
		upper := strings.ToUpper(key)
		switch upper {
		case "HOME", "TMPDIR", "TMP", "TEMP":
			return fmt.Errorf(`field "sandbox.env": key %q is managed by the sandbox`, key)
		}
		for _, suffix := range []string{"_KEY", "_TOKEN", "_SECRET", "_PASSWORD"} {
			if strings.HasSuffix(upper, suffix) {
				return fmt.Errorf(`field "sandbox.env": secret-like key %q is forbidden`, key)
			}
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf(`field "sandbox.env": value for %q contains NUL`, key)
		}
	}
	return nil
}

func fieldError(data []byte) (string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return "", err
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cfg := DefaultConfig()
		if err := applyField(reflect.ValueOf(&cfg).Elem(), k, raw[k]); err != nil {
			return k, err
		}
	}
	return "", nil
}

func applyField(v reflect.Value, key string, raw json.RawMessage) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if tag != key {
			continue
		}
		f := v.Field(i)
		tmp := reflect.New(f.Type()).Elem()
		tmp.Set(f)
		if err := json.Unmarshal(raw, tmp.Addr().Interface()); err != nil {
			return err
		}
		f.Set(tmp)
		return nil
	}
	return nil
}

func LoadEnv(lookup func(string) (string, bool)) (Env, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	env := Env{}
	required := []struct {
		name string
		dst  *string
	}{
		{"DEEPSEEK_API_KEY", &env.DeepSeekAPIKey},
		{"TARGET_SSH_HOST", &env.TargetSSHHost},
		{"TARGET_SSH_USER", &env.TargetSSHUser},
		{"TARGET_SSH_KEY", &env.TargetSSHKey},
	}
	for _, r := range required {
		val, ok := lookup(r.name)
		if !ok || strings.TrimSpace(val) == "" {
			return Env{}, fmt.Errorf("environment %s: must be set", r.name)
		}
		*r.dst = val
	}
	env.DeepSeekBaseURL, _ = lookup("DEEPSEEK_BASE_URL")
	if model, ok := lookup("DEEPSEEK_MODEL"); ok {
		env.DeepSeekModel = strings.TrimSpace(model)
	}
	env.ConfigPath = ResolveConfigPath("", lookup)
	if _, err := os.Stat(env.TargetSSHKey); err != nil {
		return Env{}, fmt.Errorf("environment TARGET_SSH_KEY: path %q: %w", env.TargetSSHKey, err)
	}
	return env, nil
}

type Env struct {
	DeepSeekAPIKey  string
	DeepSeekBaseURL string
	DeepSeekModel   string
	TargetSSHHost   string
	TargetSSHUser   string
	TargetSSHKey    string
	ConfigPath      string
}

func ResolveConfigPath(flagPath string, lookup func(string) (string, bool)) string {
	if strings.TrimSpace(flagPath) != "" {
		return flagPath
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if p, ok := lookup("AGENT_CONFIG"); ok && strings.TrimSpace(p) != "" {
		return p
	}
	return DefaultConfigPath
}

type Invocation struct {
	ConfigPath string
	Mode       string
	Args       []string
}

func ParseArgs(args []string) (Invocation, error) {
	var inv Invocation
	i := 0
	for i < len(args) {
		arg := args[i]
		if arg == "--config" {
			if i+1 >= len(args) || args[i+1] == "" {
				return Invocation{}, errors.New("flag --config requires a path")
			}
			inv.ConfigPath = args[i+1]
			i += 2
			continue
		}
		if path, ok := strings.CutPrefix(arg, "--config="); ok {
			if path == "" {
				return Invocation{}, errors.New("flag --config requires a path")
			}
			inv.ConfigPath = path
			i++
			continue
		}
		if arg == "--sandbox-child" {
			inv.Mode = "sandbox-child"
			inv.Args = append([]string{}, args[i+1:]...)
			return inv, nil
		}
		if arg == "--help" || arg == "-h" {
			inv.Mode = "help"
			return inv, nil
		}
		if strings.HasPrefix(arg, "-") {
			return Invocation{}, fmt.Errorf("unknown flag %q before mode", arg)
		}
		inv.Mode = arg
		inv.Args = append([]string{}, args[i+1:]...)
		if !knownMode(inv.Mode) {
			return Invocation{}, fmt.Errorf("unknown mode %q", inv.Mode)
		}
		return inv, nil
	}
	return Invocation{}, errors.New("mode is required (serve, ask, status, approve, reject, reply, watch)")
}

func knownMode(mode string) bool {
	switch mode {
	case "serve", "ask", "status", "approve", "reject", "reply", "watch":
		return true
	default:
		return false
	}
}
