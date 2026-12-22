package config

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ModelRegistry != "/etc/agent/models.json" {
		t.Fatalf("model_registry = %q", cfg.ModelRegistry)
	}
	if cfg.StateDir != "/var/lib/agent" || cfg.JournalPath != "/var/log/agent/journal.jsonl" {
		t.Fatalf("paths = %q %q", cfg.StateDir, cfg.JournalPath)
	}
	if cfg.ControlSocket != "/var/lib/agent/control.sock" {
		t.Fatalf("control_socket = %q", cfg.ControlSocket)
	}
	if cfg.Language != "ru" {
		t.Fatalf("language default = %q", cfg.Language)
	}
	if cfg.PlansPerTask != 10 || cfg.VerifyRounds != 3 || cfg.PlanMaxActions != 20 ||
		cfg.PlanAddBatchMax != 20 || cfg.PlanAddCallsMax != 10 || cfg.PlanActionRepeatMax != 5 ||
		cfg.ScriptMaxLines != 120 || cfg.Replies != 20 || cfg.FileBackupMaxBytes != 16*1024*1024 {
		t.Fatalf("limit defaults = %+v", cfg)
	}
	if cfg.TaskTimeout.Duration() != 30*time.Minute ||
		cfg.CommandTimeout.Duration() != 30*time.Second ||
		cfg.CommandTimeoutMax.Duration() != 300*time.Second ||
		cfg.SessionMaxDuration.Duration() != 30*time.Minute ||
		cfg.ParkingTTL.Duration() != 876000*time.Hour {
		t.Fatalf("duration defaults = %+v", cfg)
	}
	if cfg.ToolParallelism != 6 || cfg.ToolRatePerSecond != 50 || cfg.ToolRateBurst != 10 || cfg.ExtraTurns != 2 {
		t.Fatalf("loop defaults = %+v", cfg)
	}
	if cfg.SessionMaxTurns != 60 || cfg.SessionMaxToolCalls != 300 || cfg.SessionMaxCostUSD != -1 {
		t.Fatalf("session defaults = %+v", cfg)
	}
	if cfg.PlanPoolResetOnNewPlan || cfg.DisableAskUser || cfg.WatcherEnabled {
		t.Fatalf("bool defaults = %+v", cfg)
	}
	if cfg.WatcherInterval.Duration() != 15*time.Minute || cfg.WatcherCooldown.Duration() != 15*time.Minute ||
		cfg.WatcherRunsMax != 100 || cfg.MetricsHTTPSPort != 443 ||
		len(cfg.MetricsBackupDirs) != 1 || cfg.MetricsBackupDirs[0] != "/var/backups" {
		t.Fatalf("watcher defaults = %+v", cfg)
	}
	if cfg.WatcherKeepConversation || cfg.WatcherContextMaxMessages != 40 ||
		cfg.WatcherMaxTurns != 8 || cfg.WatcherMaxToolCalls != 20 ||
		cfg.WatcherMaxDuration.Duration() != 2*time.Minute {
		t.Fatalf("watcher check defaults = %+v", cfg)
	}
	if cfg.Sandbox.Python != "python3" || len(cfg.Sandbox.ReadDirs) == 0 ||
		len(cfg.Sandbox.ReadFiles) == 0 || len(cfg.Sandbox.ReadWriteFiles) == 0 ||
		len(cfg.Sandbox.LoaderGlobs) == 0 || len(cfg.Sandbox.Env) == 0 ||
		cfg.Sandbox.RLimitASBytes == 0 || cfg.Sandbox.RLimitFSIZEBytes == 0 ||
		cfg.Sandbox.RLimitNOFILE == 0 || cfg.Sandbox.RLimitNPROC == 0 {
		t.Fatalf("sandbox defaults = %+v", cfg.Sandbox)
	}
}

func TestLoadMinimalAppliesDefaults(t *testing.T) {
	path := writeConfig(t, `{"model":"deepseek-chat","pool":"smart"}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "deepseek-chat" || cfg.Pool != "smart" {
		t.Fatalf("model/pool = %q/%q", cfg.Model, cfg.Pool)
	}
	if cfg.PlansPerTask != 10 || cfg.ParkingTTL.Duration() != 876000*time.Hour {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
}

func TestLoadUnlimitedAndDerivedPaths(t *testing.T) {
	path := writeConfig(t, `{
		"model":"m","pool":"p","state_dir":"/tmp/state",
		"plans_per_task":-1,"verify_rounds":-1,"plan_max_actions":-1,
		"plan_add_batch_max":-1,"plan_add_calls_max":-1,"plan_action_repeat_max":-1,
		"script_max_lines":-1,"replies":-1,"session_max_turns":-1,"session_max_tool_calls":-1,
		"watcher_max_turns":-1,"watcher_max_tool_calls":-1,"gate_rules":""
	}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PlansPerTask != -1 || cfg.VerifyRounds != -1 || cfg.Replies != -1 ||
		cfg.SessionMaxTurns != -1 || cfg.WatcherMaxTurns != -1 || cfg.WatcherMaxToolCalls != -1 {
		t.Fatalf("unlimited values lost: %+v", cfg)
	}
	if cfg.ControlSocket != "/tmp/state/control.sock" {
		t.Fatalf("derived control_socket = %q", cfg.ControlSocket)
	}
	if cfg.GateRulesPath() != "/tmp/state/gate-rules.jsonc" {
		t.Fatalf("gate rules path = %q", cfg.GateRulesPath())
	}
	if cfg.GatePolicyPath() != "/tmp/state/gate-policy.jsonc" {
		t.Fatalf("gate policy path = %q", cfg.GatePolicyPath())
	}
}

func TestLoadExplicitControlSocketAndGateRules(t *testing.T) {
	path := writeConfig(t, `{"model":"m","pool":"p","state_dir":"/tmp/state","control_socket":"/run/a.sock","gate_rules":"/etc/rules.json","gate_policy":"/etc/policy.json"}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ControlSocket != "/run/a.sock" || cfg.GateRulesPath() != "/etc/rules.json" || cfg.GatePolicyPath() != "/etc/policy.json" {
		t.Fatalf("explicit paths = %q %q %q", cfg.ControlSocket, cfg.GateRulesPath(), cfg.GatePolicyPath())
	}
}

func TestLoadSandboxPartialOverrideKeepsDefaults(t *testing.T) {
	path := writeConfig(t, `{"model":"m","pool":"p","sandbox":{"rlimit_nofile":16,"read_dirs":["/usr/lib"]}}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sandbox.Python != "python3" || cfg.Sandbox.RLimitNOFILE != 16 ||
		len(cfg.Sandbox.ReadDirs) != 1 || cfg.Sandbox.ReadDirs[0] != "/usr/lib" ||
		len(cfg.Sandbox.ReadFiles) == 0 || cfg.Sandbox.Env["LANG"] == "" {
		t.Fatalf("sandbox partial config = %+v", cfg.Sandbox)
	}
}

func TestLoadRejectsInvalidSandbox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"empty read dirs", `{"model":"m","pool":"p","sandbox":{"read_dirs":[]}}`, "sandbox.read_dirs"},
		{"zero rlimit", `{"model":"m","pool":"p","sandbox":{"rlimit_nofile":0}}`, "sandbox.rlimit_nofile"},
		{"secret env", `{"model":"m","pool":"p","sandbox":{"env":{"TARGET_SSH_KEY":"/x"}}}`, "sandbox.env"},
		{"managed env", `{"model":"m","pool":"p","sandbox":{"env":{"HOME":"/x"}}}`, "sandbox.env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, tc.body)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("Load error = %v, want field %q", err, tc.field)
			}
		})
	}
}

func TestLoadUnknownField(t *testing.T) {
	path := writeConfig(t, `{"model":"m","pool":"p","unknown_key":1}`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "unknown_key") {
		t.Fatalf("error must name path and field: %v", err)
	}
}

func TestLoadBrokenJSON(t *testing.T) {
	path := writeConfig(t, `{"model":`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("error must name path: %v", err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("error must name path: %v", err)
	}
}

func TestLoadRejectsInvalidDurations(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","pool":"p","task_timeout":"-1"}`,
		`{"model":"m","pool":"p","task_timeout":-1}`,
		`{"model":"m","pool":"p","task_timeout":"0s"}`,
		`{"model":"m","pool":"p","command_timeout":"-5s"}`,
		`{"model":"m","pool":"p","parking_ttl":"1h30"}`,
	} {
		path := writeConfig(t, body)
		_, err := Load(path)
		if err == nil {
			t.Fatalf("expected error for %s", body)
		}
		if !strings.Contains(err.Error(), path) {
			t.Fatalf("error must name path: %v", err)
		}
		if !strings.Contains(err.Error(), "task_timeout") && !strings.Contains(err.Error(), "command_timeout") && !strings.Contains(err.Error(), "parking_ttl") {
			t.Fatalf("error must name field: %v", err)
		}
	}
}

func TestLoadRejectsEmptyModelPool(t *testing.T) {
	for _, tc := range []struct {
		body  string
		field string
	}{
		{`{"pool":"p"}`, "model"},
		{`{"model":"m"}`, "pool"},
		{`{"model":"  ","pool":"p"}`, "model"},
		{`{"model":"m","pool":""}`, "pool"},
	} {
		path := writeConfig(t, tc.body)
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("body %s: expected error naming %s, got %v", tc.body, tc.field, err)
		}
	}
}

func TestLoadRejectsBadLimits(t *testing.T) {
	for _, tc := range []struct {
		body  string
		field string
	}{
		{`{"model":"m","pool":"p","plans_per_task":0}`, "plans_per_task"},
		{`{"model":"m","pool":"p","replies":-2}`, "replies"},
		{`{"model":"m","pool":"p","memory_notes":0}`, "memory_notes"},
		{`{"model":"m","pool":"p","tool_parallelism":0}`, "tool_parallelism"},
		{`{"model":"m","pool":"p","extra_turns":-1}`, "extra_turns"},
	} {
		path := writeConfig(t, tc.body)
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("body %s: expected error naming %s, got %v", tc.body, tc.field, err)
		}
	}
}

func TestLoadEnv(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"DEEPSEEK_API_KEY":  "sk-test",
		"DEEPSEEK_BASE_URL": "https://example.invalid/v1",
		"DEEPSEEK_MODEL":    " custom-model ",
		"TARGET_SSH_HOST":   "target",
		"TARGET_SSH_USER":   "ops",
		"TARGET_SSH_KEY":    keyFile,
		"AGENT_CONFIG":      "/etc/agent/custom.json",
	}
	lookup := func(k string) (string, bool) { v, ok := values[k]; return v, ok }
	env, err := LoadEnv(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if env.DeepSeekAPIKey != "sk-test" || env.TargetSSHHost != "target" || env.TargetSSHUser != "ops" ||
		env.TargetSSHKey != keyFile || env.DeepSeekBaseURL != "https://example.invalid/v1" ||
		env.DeepSeekModel != "custom-model" || env.ConfigPath != "/etc/agent/custom.json" {
		t.Fatalf("env = %+v", env)
	}

	values["AGENT_CONFIG"] = ""
	env, err = LoadEnv(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if env.ConfigPath != DefaultConfigPath {
		t.Fatalf("default config path = %q", env.ConfigPath)
	}
}

func TestLoadEnvMissingRequiredAndBadKeyPath(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := map[string]string{
		"DEEPSEEK_API_KEY": "sk-test",
		"TARGET_SSH_HOST":  "target",
		"TARGET_SSH_USER":  "ops",
		"TARGET_SSH_KEY":   keyFile,
	}
	for _, name := range []string{"DEEPSEEK_API_KEY", "TARGET_SSH_HOST", "TARGET_SSH_USER", "TARGET_SSH_KEY"} {
		values := map[string]string{}
		for k, v := range base {
			if k != name {
				values[k] = v
			}
		}
		_, err := LoadEnv(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("missing %s: got %v", name, err)
		}
	}
	values := map[string]string{}
	maps.Copy(values, base)
	values["TARGET_SSH_KEY"] = filepath.Join(t.TempDir(), "nope")
	_, err := LoadEnv(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	if err == nil || !strings.Contains(err.Error(), "TARGET_SSH_KEY") {
		t.Fatalf("bad key path: got %v", err)
	}
}

func TestResolveConfigPath(t *testing.T) {
	lookup := func(k string) (string, bool) { return "/from/env.json", k == "AGENT_CONFIG" }
	if got := ResolveConfigPath("/from/flag.json", lookup); got != "/from/flag.json" {
		t.Fatalf("flag precedence = %q", got)
	}
	if got := ResolveConfigPath("", lookup); got != "/from/env.json" {
		t.Fatalf("env path = %q", got)
	}
	if got := ResolveConfigPath("", func(string) (string, bool) { return "", false }); got != DefaultConfigPath {
		t.Fatalf("default path = %q", got)
	}
}

func TestParseArgs(t *testing.T) {
	inv, err := ParseArgs([]string{"--config", "/tmp/c.json", "status", "7"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.ConfigPath != "/tmp/c.json" || inv.Mode != "status" || len(inv.Args) != 1 || inv.Args[0] != "7" {
		t.Fatalf("invocation = %+v", inv)
	}

	inv, err = ParseArgs([]string{"--config=/tmp/c.json", "approve", "7", "looks good"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.ConfigPath != "/tmp/c.json" || inv.Mode != "approve" || len(inv.Args) != 2 {
		t.Fatalf("invocation = %+v", inv)
	}

	inv, err = ParseArgs([]string{"status", "--config", "/tmp/c.json"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.ConfigPath != "" || inv.Mode != "status" || len(inv.Args) != 2 {
		t.Fatalf("flag after mode must stay an argument: %+v", inv)
	}

	inv, err = ParseArgs([]string{"--sandbox-child", "3"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Mode != "sandbox-child" || len(inv.Args) != 1 {
		t.Fatalf("sandbox invocation = %+v", inv)
	}

	for _, args := range [][]string{
		{},
		{"--config"},
		{"--config="},
		{"--unknown", "serve"},
		{"nope"},
	} {
		if _, err := ParseArgs(args); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}

	for _, mode := range []string{"serve", "ask", "status", "approve", "reject", "reply", "watch"} {
		inv, err := ParseArgs([]string{mode})
		if err != nil || inv.Mode != mode {
			t.Fatalf("mode %s: %+v %v", mode, inv, err)
		}
	}
}

func TestValidateStateDirPath(t *testing.T) {
	valid := []string{
		"/var/lib/agent",
		"/tmp/state",
		"/srv/night-shift/state",
		"/home/agent/state",
		"/opt/night-shift/state",
	}
	for _, path := range valid {
		if err := ValidateStateDirPath(path); err != nil {
			t.Errorf("ValidateStateDirPath(%q) = %v, want nil", path, err)
		}
	}
	invalid := []string{
		"",
		"state",
		"/",
		"/state",
		"/var",
		"/var/lib",
		"/var/lib/../lib",
		"/var/lib/agent/",
		"/tmp",
		"/tmp/../var/lib",
		"/etc",
		"/etc/agent",
		"/usr/local/state",
		"/run/agent",
		"/home",
	}
	for _, path := range invalid {
		if err := ValidateStateDirPath(path); err == nil {
			t.Errorf("ValidateStateDirPath(%q) = nil, want error", path)
		}
	}
}

func TestLoadRejectsUnsafeStateDir(t *testing.T) {
	for _, path := range []string{"/var/lib", "/", "relative/state", "/etc/agent"} {
		body := `{"model":"m","pool":"p","state_dir":"` + path + `"}`
		_, err := Load(writeConfig(t, body))
		if err == nil || !strings.Contains(err.Error(), "state_dir") {
			t.Errorf("state_dir=%q error = %v, want state_dir rejection", path, err)
		}
	}
}

func TestLoadRejectsInvalidWatcherConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"https port", `{"model":"m","pool":"p","metrics_https_port":70000}`, "metrics_https_port"},
		{"relative backup dir", `{"model":"m","pool":"p","metrics_backup_dirs":["backups"]}`, "metrics_backup_dirs"},
		{"zero runs max", `{"model":"m","pool":"p","watcher_runs_max":0}`, "watcher_runs_max"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("Load error = %v, want field %q", err, tc.field)
			}
		})
	}
}

func TestWatcherCheckConfigValidation(t *testing.T) {
	path := writeConfig(t, `{
		"model":"m","pool":"p","watcher_enabled":true,"watcher_interval":"30s",
		"watcher_keep_conversation":true,"watcher_context_max_messages":12,
		"watcher_max_turns":5,"watcher_max_tool_calls":15,"watcher_max_duration":"90s"
	}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WatcherInterval.Duration() != 30*time.Second || !cfg.WatcherKeepConversation ||
		cfg.WatcherContextMaxMessages != 12 || cfg.WatcherMaxTurns != 5 ||
		cfg.WatcherMaxToolCalls != 15 || cfg.WatcherMaxDuration.Duration() != 90*time.Second {
		t.Fatalf("watcher check config = %+v", cfg)
	}
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"zero max turns", `{"model":"m","pool":"p","watcher_max_turns":0}`, "watcher_max_turns"},
		{"negative max tool calls", `{"model":"m","pool":"p","watcher_max_tool_calls":-2}`, "watcher_max_tool_calls"},
		{"zero context messages", `{"model":"m","pool":"p","watcher_context_max_messages":0}`, "watcher_context_max_messages"},
		{"negative duration", `{"model":"m","pool":"p","watcher_max_duration":"-1s"}`, "watcher_max_duration"},
		{"zero interval", `{"model":"m","pool":"p","watcher_interval":"0s"}`, "watcher_interval"},
		{"short interval", `{"model":"m","pool":"p","watcher_interval":"500ms"}`, "watcher_interval"},
		{"long interval", `{"model":"m","pool":"p","watcher_interval":"25h"}`, "watcher_interval"},
		{"sub-ms max duration", `{"model":"m","pool":"p","watcher_max_duration":"500us"}`, "watcher_max_duration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("Load error = %v, want field %q", err, tc.field)
			}
		})
	}
}

func TestExampleConfigLoadsWithDocumentedWatcherKeys(t *testing.T) {
	path := filepath.Join("..", "..", "config.example.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Пример должен перечислять все ключи Config и разбираться строгим Load.
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WatcherInterval.Duration() != 15*time.Minute ||
		cfg.WatcherMaxTurns != 8 || cfg.WatcherMaxToolCalls != 20 ||
		cfg.WatcherMaxDuration.Duration() != 2*time.Minute ||
		cfg.WatcherContextMaxMessages != 40 || cfg.WatcherKeepConversation {
		t.Fatalf("example watcher config = %+v", cfg)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"watcher_interval", "watcher_keep_conversation", "watcher_context_max_messages",
		"watcher_max_turns", "watcher_max_tool_calls", "watcher_max_duration",
	} {
		if _, ok := raw[key]; !ok {
			t.Errorf("config.example.json missing key %q", key)
		}
	}
}
