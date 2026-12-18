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

type Config struct {
	Model                  string   `json:"model"`
	Pool                   string   `json:"pool"`
	ModelRegistry          string   `json:"model_registry"`
	StateDir               string   `json:"state_dir"`
	JournalPath            string   `json:"journal_path"`
	ControlSocket          string   `json:"control_socket"`
	GateRules              string   `json:"gate_rules"`
	GatePolicy             string   `json:"gate_policy"`
	PlansPerTask           int      `json:"plans_per_task"`
	VerifyRounds           int      `json:"verify_rounds"`
	PlanMaxActions         int      `json:"plan_max_actions"`
	PlanAddBatchMax        int      `json:"plan_add_batch_max"`
	PlanAddCallsMax        int      `json:"plan_add_calls_max"`
	PlanActionRepeatMax    int      `json:"plan_action_repeat_max"`
	PlanPoolResetOnNewPlan bool     `json:"plan_pool_reset_on_new_plan"`
	DisableAskUser         bool     `json:"disable_ask_user"`
	ScriptMaxLines         int      `json:"script_max_lines"`
	Replies                int      `json:"replies"`
	TaskTimeout            Duration `json:"task_timeout"`
	ScriptOutputCap        int      `json:"script_output_cap"`
	ReadOutputCap          int      `json:"read_output_cap"`
	CommandTimeout         Duration `json:"command_timeout"`
	CommandTimeoutMax      Duration `json:"command_timeout_max"`
	MemoryNotes            int      `json:"memory_notes"`
	MemoryNoteMaxBytes     int      `json:"memory_note_max_bytes"`
	SessionMaxTurns        int      `json:"session_max_turns"`
	SessionMaxToolCalls    int      `json:"session_max_tool_calls"`
	SessionMaxDuration     Duration `json:"session_max_duration"`
	SessionMaxCostUSD      float64  `json:"session_max_cost_usd"`
	ParkingTTL             Duration `json:"parking_ttl"`
	ToolParallelism        int      `json:"tool_parallelism"`
	ToolRatePerSecond      int      `json:"tool_rate_per_second"`
	ToolRateBurst          int      `json:"tool_rate_burst"`
	ExtraTurns             int      `json:"extra_turns"`
}

func DefaultConfig() Config {
	return Config{
		ModelRegistry:       "/etc/agent/models.json",
		StateDir:            "/var/lib/agent",
		JournalPath:         "/var/log/agent/journal.jsonl",
		ControlSocket:       "/var/lib/agent/control.sock",
		PlansPerTask:        10,
		VerifyRounds:        3,
		PlanMaxActions:      20,
		PlanAddBatchMax:     20,
		PlanAddCallsMax:     10,
		PlanActionRepeatMax: 5,
		ScriptMaxLines:      120,
		Replies:             20,
		TaskTimeout:         Duration(30 * time.Minute),
		ScriptOutputCap:     262144,
		ReadOutputCap:       262144,
		CommandTimeout:      Duration(30 * time.Second),
		CommandTimeoutMax:   Duration(300 * time.Second),
		MemoryNotes:         40,
		MemoryNoteMaxBytes:  4096,
		SessionMaxTurns:     60,
		SessionMaxToolCalls: 300,
		SessionMaxDuration:  Duration(30 * time.Minute),
		SessionMaxCostUSD:   -1,
		ParkingTTL:          Duration(876000 * time.Hour),
		ToolParallelism:     6,
		ToolRatePerSecond:   50,
		ToolRateBurst:       10,
		ExtraTurns:          2,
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
		{"model_registry", c.ModelRegistry},
		{"state_dir", c.StateDir},
		{"journal_path", c.JournalPath},
		{"control_socket", c.ControlSocket},
	} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("field %q: must not be empty", f.name)
		}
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
		{"memory_notes", c.MemoryNotes},
		{"memory_note_max_bytes", c.MemoryNoteMaxBytes},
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

	for _, f := range []struct {
		name  string
		value Duration
	}{
		{"task_timeout", c.TaskTimeout},
		{"command_timeout", c.CommandTimeout},
		{"command_timeout_max", c.CommandTimeoutMax},
		{"session_max_duration", c.SessionMaxDuration},
		{"parking_ttl", c.ParkingTTL},
	} {
		if f.value.Duration() <= 0 {
			return fmt.Errorf("field %q: must be a positive Go duration", f.name)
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
	env.ConfigPath = ResolveConfigPath("", lookup)
	if _, err := os.Stat(env.TargetSSHKey); err != nil {
		return Env{}, fmt.Errorf("environment TARGET_SSH_KEY: path %q: %w", env.TargetSSHKey, err)
	}
	return env, nil
}

type Env struct {
	DeepSeekAPIKey  string
	DeepSeekBaseURL string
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
