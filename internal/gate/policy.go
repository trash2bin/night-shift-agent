// policy.go: JSON-политика гейта, вынесенная из кода в конфиг.
package gate

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/tidwall/jsonc"
)

//go:embed default_policy.jsonc
var defaultPolicyJSON []byte

// Policy задаёт таблицы и лимиты гейта, которые нельзя вывести из AST.
type Policy struct {
	Urls           URLPolicy            `json:"urls"`
	Paths          PathPolicy           `json:"paths"`
	SensitiveReads SensitiveReadsPolicy `json:"sensitive_reads"`
	Env            EnvPolicy            `json:"env"`
	Stdin          StdinPolicy          `json:"stdin"`
	Unprovable     UnprovablePolicy     `json:"unprovable"`
	Interactive    InteractivePolicy    `json:"interactive"`
	Commands       CommandsPolicy       `json:"commands"`
	SSH            SSHPolicy            `json:"ssh"`
	Firewall       FirewallPolicy       `json:"firewall"`
	Writes         WritesPolicy         `json:"writes"`
	Wrappers       WrappersPolicy       `json:"wrappers"`
	Resolve        ResolvePolicy        `json:"resolve"`
}

// задаёт PATH по умолчанию для env -i/command -p и лимит раскрытия симлинков.
type ResolvePolicy struct {
	DefaultPath []string `json:"default_path"`
	MaxSymlinks int      `json:"max_symlinks"`
}

// задаёт разрешённые схемы и локальные хосты для local_urls.
type URLPolicy struct {
	AllowedSchemes []string `json:"allowed_schemes"`
	LocalHosts     []string `json:"local_hosts"`
}

// задаёт устройства, системные корни и защищённые файлы.
type PathPolicy struct {
	SafeDevices           []string            `json:"safe_devices"`
	SafeDevicePrefixes    []string            `json:"safe_device_prefixes"`
	DevicePrefixes        []string            `json:"device_prefixes"`
	NetworkDevicePrefixes []string            `json:"network_device_prefixes"`
	StreamDevices         []string            `json:"stream_devices"`
	StreamPrefixes        []string            `json:"stream_prefixes"`
	SystemRoots           []string            `json:"system_roots"`
	SystemRootExceptions  []string            `json:"system_root_exceptions"`
	ProtectedFiles        []ProtectedFileRule `json:"protected_files"`
}

// сопоставляет путь с именем запрещающего правила.
type ProtectedFileRule struct {
	Rule     string   `json:"rule"`
	Exact    []string `json:"exact,omitempty"`
	Prefixes []string `json:"prefixes,omitempty"`
	Suffixes []string `json:"suffixes,omitempty"`
}

// задаёт правила чтения чувствительных путей с режимом plan или forbid.
type SensitiveReadsPolicy struct {
	Rules []SensitiveReadRule `json:"rules"`
}

// сопоставляет путь чтения с именем правила и режимом plan/forbid.
type SensitiveReadRule struct {
	Rule      string   `json:"rule"`
	Exact     []string `json:"exact,omitempty"`
	Prefixes  []string `json:"prefixes,omitempty"`
	Suffixes  []string `json:"suffixes,omitempty"`
	Basenames []string `json:"basenames,omitempty"`
	Mode      string   `json:"mode"`
}

// Режимы чтения чувствительного пути: plan требует явного плана, forbid запрещает всегда.
const (
	SensitiveReadModePlan   = "plan"
	SensitiveReadModeForbid = "forbid"
)

// задаёт безопасные и опасные переменные окружения.
type EnvPolicy struct {
	UnsafeVars   []string `json:"unsafe_vars"`
	SafeVars     []string `json:"safe_vars"`
	SafePrefixes []string `json:"safe_prefixes"`
}

// задаёт команды, читающие stdin, и их особенности разбора.
type StdinPolicy struct {
	StdinPaths []string      `json:"stdin_paths"`
	Readers    []StdinReader `json:"readers"`
}

// описывает читающую stdin команду.
type StdinReader struct {
	Command      string   `json:"command"`
	Pattern      bool     `json:"pattern,omitempty"`
	PatternFlags []string `json:"pattern_flags,omitempty"`
	Files0Flag   string   `json:"files0_flag,omitempty"`
}

// задаёт недоказуемые команды, оболочки, загрузчики и флаги.
type UnprovablePolicy struct {
	Commands            map[string]string  `json:"commands"`
	ShellNames          []string           `json:"shell_names"`
	LoaderPrefixes      []string           `json:"loader_prefixes"`
	OpaqueWriters       []OpaqueWriterRule `json:"opaque_writers"`
	HashCommand         string             `json:"hash_command"`
	FindCommand         string             `json:"find_command"`
	IPCommand           string             `json:"ip_command"`
	NginxCommand        string             `json:"nginx_command"`
	FlockCommand        string             `json:"flock_command"`
	OpenSSLCommand      string             `json:"openssl_command"`
	Shells              []string           `json:"shells"`
	Interpreters        []string           `json:"interpreters"`
	InterpreterPrefixes []string           `json:"interpreter_prefixes"`
	ScriptExtensions    []string           `json:"script_extensions"`
	FindFlags           []string           `json:"find_flags"`
	FindWriteFlags      []string           `json:"find_write_flags"`
	IPBatchFlags        []string           `json:"ip_batch_flags"`
	IPNetnsExec         []string           `json:"ip_netns_exec"`
	NginxConfigFlags    []string           `json:"nginx_config_flags"`
	FlockFlags          []string           `json:"flock_flags"`
	OpenSSLModuleFlags  []string           `json:"openssl_module_flags"`
	HashPathFlags       []string           `json:"hash_path_flags"`
}

// описывает команду, чьи записи/исполнение недоказуемы: пустой
// список flags/words означает запрет любой формы команды.
type OpaqueWriterRule struct {
	Command string   `json:"command"`
	Flags   []string `json:"flags,omitempty"`
	Words   []string `json:"words,omitempty"`
}

// задаёт роли флагов команды для GNU-разбора опций.
type FlagSet struct {
	ValueFlags         []string `json:"value_flags"`
	OptionalValueFlags []string `json:"optional_value_flags"`
	BoolFlags          []string `json:"bool_flags"`
}

// задаёт команды следования, интерактив и флаги-триггеры.
type InteractivePolicy struct {
	FlagTriggers       []FlagCommandRule `json:"flag_triggers"`
	Always             []CommandRule     `json:"always"`
	ForbidWithoutFlags []FlagCommandRule `json:"forbid_without_flags"`
}

// запрещает команду при наличии любого из флагов.
type FlagCommandRule struct {
	Command string   `json:"command"`
	Rule    string   `json:"rule"`
	Flags   []string `json:"flags"`
}

// запрещает команду целиком.
type CommandRule struct {
	Command string `json:"command"`
	Rule    string `json:"rule"`
}

// задаёт группы запрещённых команд и curl-ограничения.
type CommandsPolicy struct {
	Named      []NamedCommands `json:"named"`
	CurlEgress CurlEgressRule  `json:"curl_egress"`
}

// группа команд с общим правилом.
type NamedCommands struct {
	Rule     string   `json:"rule"`
	Names    []string `json:"names"`
	Prefixes []string `json:"prefixes,omitempty"`
}

// запрещает curl с перечисленными флагами выхода наружу.
type CurlEgressRule struct {
	Command string   `json:"command"`
	Rule    string   `json:"rule"`
	Flags   []string `json:"flags"`
}

// задаёт правила остановки SSH и связанные флаги systemctl.
type SSHPolicy struct {
	Rule                string   `json:"rule"`
	SystemctlCommand    string   `json:"systemctl_command"`
	ServiceCommand      string   `json:"service_command"`
	KillCommands        []string `json:"kill_commands"`
	KillAllCommands     []string `json:"kill_all_commands"`
	SystemctlValueFlags []string `json:"systemctl_value_flags"`
	SystemctlActions    []string `json:"systemctl_actions"`
	ServiceActions      []string `json:"service_actions"`
	Units               []string `json:"units"`
	UnitPrefixes        []string `json:"unit_prefixes"`
	KillContains        []string `json:"kill_contains"`
	HelpAction          string   `json:"help_action"`
	HelpRule            string   `json:"help_rule"`
}

// задаёт команды и флаги сброса firewall.
type FirewallPolicy struct {
	Rule             string   `json:"rule"`
	IptablesCommands []string `json:"iptables_commands"`
	IptablesFlags    []string `json:"iptables_flags"`
	RestoreCommands  []string `json:"restore_commands"`
	NftCommand       string   `json:"nft_command"`
	NftWords         []string `json:"nft_words"`
	UfwCommand       string   `json:"ufw_command"`
	UfwActions       []string `json:"ufw_actions"`
}

// задаёт пишущие команды, их флаги и PATH-каталоги исполняемых файлов.
type WritesPolicy struct {
	RMCommand        string               `json:"rm_command"`
	RMForbiddenFlags []string             `json:"rm_forbidden_flags"`
	RMFlags          FlagSet              `json:"rm_flags"`
	TeeCommand       string               `json:"tee_command"`
	TeeFlags         FlagSet              `json:"tee_flags"`
	CopyLike         []CopyLikePolicy     `json:"copy_like"`
	SimpleWriters    []SimpleWriterPolicy `json:"simple_writers"`
	Sed              SedPolicy            `json:"sed"`
	Permissions      PermissionsPolicy    `json:"permissions"`
	OutputWriters    []OutputWriterPolicy `json:"output_writers"`
	DDCommand        string               `json:"dd_command"`
	DDKeywords       []string             `json:"dd_keywords"`
	ExecDirs         []string             `json:"exec_dirs"`
}

// описывает копирующую/перемещающую команду.
type CopyLikePolicy struct {
	Command            string   `json:"command"`
	CheckAll           bool     `json:"check_all"`
	TargetDirFlags     []string `json:"target_dir_flags"`
	ValueFlags         []string `json:"value_flags"`
	OptionalValueFlags []string `json:"optional_value_flags,omitempty"`
	BoolFlags          []string `json:"bool_flags,omitempty"`
	DirectoryFlags     []string `json:"directory_flags,omitempty"`
	SymlinkFlags       []string `json:"symlink_flags,omitempty"`
	HardlinkFlags      []string `json:"hardlink_flags,omitempty"`
}

// описывает пишущую команду со списком флагов-значений;
// require_output/patch-поля задают команды вроде patch, пишущие только при -o.
type SimpleWriterPolicy struct {
	Command            string   `json:"command"`
	ValueFlags         []string `json:"value_flags"`
	OptionalValueFlags []string `json:"optional_value_flags,omitempty"`
	BoolFlags          []string `json:"bool_flags,omitempty"`
	OutputFlags        []string `json:"output_flags,omitempty"`
	InputFlags         []string `json:"input_flags,omitempty"`
	ChdirFlags         []string `json:"chdir_flags,omitempty"`
	RejectFlags        []string `json:"reject_flags,omitempty"`
	RequireOutput      bool     `json:"require_output,omitempty"`
	SingleOperand      bool     `json:"single_operand,omitempty"`
}

// описывает флаги in-place редактора sed.
type SedPolicy struct {
	Command            string   `json:"command"`
	InPlaceFlags       []string `json:"in_place_flags"`
	ValueFlags         []string `json:"value_flags"`
	ScriptFlags        []string `json:"script_flags"`
	BoolFlags          []string `json:"bool_flags,omitempty"`
	OptionalValueFlags []string `json:"optional_value_flags,omitempty"`
}

// описывает команды смены прав.
type PermissionsPolicy struct {
	Commands            []string `json:"commands"`
	ValueFlags          []string `json:"value_flags"`
	OptionalValueFlags  []string `json:"optional_value_flags,omitempty"`
	RecursiveFlags      []string `json:"recursive_flags"`
	BoolFlags           []string `json:"bool_flags,omitempty"`
	ModeOperandCommands []string `json:"mode_operand_commands,omitempty"`
}

// описывает команду с флагом выходного файла (например sort -o).
type OutputWriterPolicy struct {
	Command            string   `json:"command"`
	OutputFlags        []string `json:"output_flags"`
	ValueFlags         []string `json:"value_flags,omitempty"`
	OptionalValueFlags []string `json:"optional_value_flags,omitempty"`
	BoolFlags          []string `json:"bool_flags,omitempty"`
}

// задаёт лимит вложенности и флаги обёрток.
type WrappersPolicy struct {
	MaxDepth int          `json:"max_depth"`
	Sudo     OptionPolicy `json:"sudo"`
	Env      OptionPolicy `json:"env"`
	Nice     OptionPolicy `json:"nice"`
	Timeout  OptionPolicy `json:"timeout"`
	Command  OptionPolicy `json:"command"`
	Exec     OptionPolicy `json:"exec"`
	Builtin  OptionPolicy `json:"builtin"`
	Busybox  OptionPolicy `json:"busybox"`
	Nohup    OptionPolicy `json:"nohup"`
	Setsid   OptionPolicy `json:"setsid"`
	Stdbuf   OptionPolicy `json:"stdbuf"`
	Ionice   OptionPolicy `json:"ionice"`
	Time     OptionPolicy `json:"time"`
}

// описывает флаги и действия обёртки.
type OptionPolicy struct {
	Command            string       `json:"command"`
	ValueFlags         []string     `json:"value_flags"`
	OptionalValueFlags []string     `json:"optional_value_flags"`
	BoolFlags          []string     `json:"bool_flags"`
	Actions            []FlagAction `json:"actions"`
	LegacyAdjustment   bool         `json:"legacy_adjustment,omitempty"`
}

// связывает группу флагов с действием обёртки.
type FlagAction struct {
	Action string   `json:"action"`
	Flags  []string `json:"flags"`
}

var allowedActions = map[string]bool{
	"interactive": true, "edit": true, "background": true,
	"split": true, "lookup": true, "mutate": true,
}

var defaultPolicy = mustDefaultPolicy()

func mustDefaultPolicy() *Policy {
	policy, err := parsePolicy(defaultPolicyJSON)
	if err != nil {
		panic("gate default policy: " + err.Error())
	}
	return policy
}

func parsePolicy(data []byte) (*Policy, error) {
	dec := json.NewDecoder(bytes.NewReader(jsonc.ToJSON(data)))
	dec.DisallowUnknownFields()
	var policy Policy
	if err := dec.Decode(&policy); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing data after policy")
		}
		return nil, err
	}
	if err := policy.validate(); err != nil {
		return nil, err
	}
	return &policy, nil
}

func (p *Policy) validate() error {
	if p.Wrappers.MaxDepth <= 0 {
		return fmt.Errorf("wrappers.max_depth must be positive")
	}
	if err := validateStrings("urls.allowed_schemes", p.Urls.AllowedSchemes); err != nil {
		return err
	}
	if err := validateStrings("urls.local_hosts", p.Urls.LocalHosts); err != nil {
		return err
	}
	if err := p.Paths.validate(); err != nil {
		return err
	}
	if err := p.SensitiveReads.validate(); err != nil {
		return err
	}
	if err := validateStrings("env.unsafe_vars", p.Env.UnsafeVars); err != nil {
		return err
	}
	if err := validateStrings("env.safe_vars", p.Env.SafeVars); err != nil {
		return err
	}
	if err := validateStrings("env.safe_prefixes", p.Env.SafePrefixes); err != nil {
		return err
	}
	if err := validateStrings("stdin.stdin_paths", p.Stdin.StdinPaths); err != nil {
		return err
	}
	if len(p.Stdin.Readers) == 0 {
		return fmt.Errorf("stdin.readers is empty")
	}
	for _, reader := range p.Stdin.Readers {
		if reader.Command == "" {
			return fmt.Errorf("stdin.readers contains empty command")
		}
		if err := validateStrings("stdin.readers.pattern_flags", reader.PatternFlags); err != nil {
			return err
		}
	}
	if err := p.Unprovable.validate(); err != nil {
		return err
	}
	if err := p.Interactive.validate(); err != nil {
		return err
	}
	if err := p.Commands.validate(); err != nil {
		return err
	}
	if err := p.SSH.validate(); err != nil {
		return err
	}
	if err := p.Firewall.validate(); err != nil {
		return err
	}
	if err := p.Writes.validate(); err != nil {
		return err
	}
	if err := p.Wrappers.validate(); err != nil {
		return err
	}
	return p.Resolve.validate()
}

func validateStrings(field string, values []string) error {
	if slices.Contains(values, "") {
		return fmt.Errorf("%s contains empty value", field)
	}
	return nil
}

func validateCommandRule(field, command, rule string) error {
	if command == "" || rule == "" {
		return fmt.Errorf("%s requires command and rule", field)
	}
	return nil
}

func (p *PathPolicy) validate() error {
	for field, values := range map[string][]string{
		"paths.safe_devices":            p.SafeDevices,
		"paths.safe_device_prefixes":    p.SafeDevicePrefixes,
		"paths.device_prefixes":         p.DevicePrefixes,
		"paths.network_device_prefixes": p.NetworkDevicePrefixes,
		"paths.stream_devices":          p.StreamDevices,
		"paths.stream_prefixes":         p.StreamPrefixes,
		"paths.system_roots":            p.SystemRoots,
		"paths.system_root_exceptions":  p.SystemRootExceptions,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	for _, rule := range p.ProtectedFiles {
		if rule.Rule == "" {
			return fmt.Errorf("paths.protected_files requires rule")
		}
		if len(rule.Exact)+len(rule.Prefixes)+len(rule.Suffixes) == 0 {
			return fmt.Errorf("paths.protected_files %q has no path patterns", rule.Rule)
		}
		for field, values := range map[string][]string{
			"paths.protected_files.exact":    rule.Exact,
			"paths.protected_files.prefixes": rule.Prefixes,
			"paths.protected_files.suffixes": rule.Suffixes,
		} {
			if err := validateStrings(field, values); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *SensitiveReadsPolicy) validate() error {
	seen := make(map[string]bool, len(p.Rules))
	for _, rule := range p.Rules {
		if rule.Rule == "" {
			return fmt.Errorf("sensitive_reads.rules requires rule")
		}
		if seen[rule.Rule] {
			return fmt.Errorf("sensitive_reads rule %q is duplicated", rule.Rule)
		}
		seen[rule.Rule] = true
		if len(rule.Exact)+len(rule.Prefixes)+len(rule.Suffixes)+len(rule.Basenames) == 0 {
			return fmt.Errorf("sensitive_reads %q has no path patterns", rule.Rule)
		}
		if rule.Mode != SensitiveReadModePlan && rule.Mode != SensitiveReadModeForbid {
			return fmt.Errorf("sensitive_reads %q has unknown mode %q", rule.Rule, rule.Mode)
		}
		for field, values := range map[string][]string{
			"sensitive_reads.exact":     rule.Exact,
			"sensitive_reads.prefixes":  rule.Prefixes,
			"sensitive_reads.suffixes":  rule.Suffixes,
			"sensitive_reads.basenames": rule.Basenames,
		} {
			if err := validateStrings(field, values); err != nil {
				return err
			}
		}
		for _, pattern := range rule.Basenames {
			if _, err := path.Match(pattern, ""); err != nil {
				return fmt.Errorf("sensitive_reads %q has invalid basename pattern %q: %w", rule.Rule, pattern, err)
			}
		}
	}
	return nil
}

func (p *UnprovablePolicy) validate() error {
	for field, value := range map[string]string{
		"unprovable.hash_command":    p.HashCommand,
		"unprovable.find_command":    p.FindCommand,
		"unprovable.ip_command":      p.IPCommand,
		"unprovable.nginx_command":   p.NginxCommand,
		"unprovable.flock_command":   p.FlockCommand,
		"unprovable.openssl_command": p.OpenSSLCommand,
	} {
		if value == "" {
			return fmt.Errorf("%s is empty", field)
		}
	}
	for command, rule := range p.Commands {
		if command == "" || rule == "" {
			return fmt.Errorf("unprovable.commands contains empty key or rule")
		}
	}
	for field, values := range map[string][]string{
		"unprovable.shell_names":          p.ShellNames,
		"unprovable.loader_prefixes":      p.LoaderPrefixes,
		"unprovable.shells":               p.Shells,
		"unprovable.interpreters":         p.Interpreters,
		"unprovable.interpreter_prefixes": p.InterpreterPrefixes,
		"unprovable.script_extensions":    p.ScriptExtensions,
		"unprovable.find_flags":           p.FindFlags,
		"unprovable.find_write_flags":     p.FindWriteFlags,
		"unprovable.ip_batch_flags":       p.IPBatchFlags,
		"unprovable.ip_netns_exec":        p.IPNetnsExec,
		"unprovable.nginx_config_flags":   p.NginxConfigFlags,
		"unprovable.flock_flags":          p.FlockFlags,
		"unprovable.openssl_module_flags": p.OpenSSLModuleFlags,
		"unprovable.hash_path_flags":      p.HashPathFlags,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	for _, rule := range p.OpaqueWriters {
		if rule.Command == "" {
			return fmt.Errorf("unprovable.opaque_writers requires command")
		}
		if err := validateStrings("unprovable.opaque_writers.flags", rule.Flags); err != nil {
			return err
		}
		if err := validateStrings("unprovable.opaque_writers.words", rule.Words); err != nil {
			return err
		}
	}
	return nil
}

func (p *InteractivePolicy) validate() error {
	for _, rule := range p.FlagTriggers {
		if err := validateCommandRule("interactive.flag_triggers", rule.Command, rule.Rule); err != nil {
			return err
		}
		if len(rule.Flags) == 0 {
			return fmt.Errorf("interactive.flag_triggers %q has no flags", rule.Command)
		}
		if err := validateStrings("interactive.flag_triggers.flags", rule.Flags); err != nil {
			return err
		}
	}
	for _, rule := range p.ForbidWithoutFlags {
		if err := validateCommandRule("interactive.forbid_without_flags", rule.Command, rule.Rule); err != nil {
			return err
		}
		if len(rule.Flags) == 0 {
			return fmt.Errorf("interactive.forbid_without_flags %q has no flags", rule.Command)
		}
		if err := validateStrings("interactive.forbid_without_flags.flags", rule.Flags); err != nil {
			return err
		}
	}
	for _, rule := range p.Always {
		if err := validateCommandRule("interactive.always", rule.Command, rule.Rule); err != nil {
			return err
		}
	}
	return nil
}

func (p *CommandsPolicy) validate() error {
	for _, group := range p.Named {
		if group.Rule == "" || (len(group.Names) == 0 && len(group.Prefixes) == 0) {
			return fmt.Errorf("commands.named requires rule and names or prefixes")
		}
		if err := validateStrings("commands.named.names", group.Names); err != nil {
			return err
		}
		if err := validateStrings("commands.named.prefixes", group.Prefixes); err != nil {
			return err
		}
	}
	if err := validateCommandRule("commands.curl_egress", p.CurlEgress.Command, p.CurlEgress.Rule); err != nil {
		return err
	}
	if len(p.CurlEgress.Flags) == 0 {
		return fmt.Errorf("commands.curl_egress has no flags")
	}
	return validateStrings("commands.curl_egress.flags", p.CurlEgress.Flags)
}

func (p *SSHPolicy) validate() error {
	if p.Rule == "" {
		return fmt.Errorf("ssh.rule is empty")
	}
	if err := validateCommandRule("ssh.systemctl", p.SystemctlCommand, p.Rule); err != nil {
		return err
	}
	if p.ServiceCommand == "" {
		return fmt.Errorf("ssh.service_command is empty")
	}
	for field, values := range map[string][]string{
		"ssh.kill_commands":         p.KillCommands,
		"ssh.kill_all_commands":     p.KillAllCommands,
		"ssh.systemctl_value_flags": p.SystemctlValueFlags,
		"ssh.systemctl_actions":     p.SystemctlActions,
		"ssh.service_actions":       p.ServiceActions,
		"ssh.units":                 p.Units,
		"ssh.unit_prefixes":         p.UnitPrefixes,
		"ssh.kill_contains":         p.KillContains,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	if err := validateCommandRule("ssh.help", p.SystemctlCommand, p.HelpRule); p.HelpAction != "" && err != nil {
		return err
	}
	return nil
}

func (p *FirewallPolicy) validate() error {
	if p.Rule == "" {
		return fmt.Errorf("firewall.rule is empty")
	}
	for field, values := range map[string][]string{
		"firewall.iptables_commands": p.IptablesCommands,
		"firewall.iptables_flags":    p.IptablesFlags,
		"firewall.restore_commands":  p.RestoreCommands,
		"firewall.nft_words":         p.NftWords,
		"firewall.ufw_actions":       p.UfwActions,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	return nil
}

func (p *WritesPolicy) validate() error {
	if p.RMCommand == "" || p.TeeCommand == "" {
		return fmt.Errorf("writes.rm_command and tee_command must be set")
	}
	if err := validateStrings("writes.rm_forbidden_flags", p.RMForbiddenFlags); err != nil {
		return err
	}
	for field, flags := range map[string]FlagSet{
		"writes.rm_flags":  p.RMFlags,
		"writes.tee_flags": p.TeeFlags,
	} {
		if err := flags.validate(field); err != nil {
			return err
		}
	}
	for _, spec := range p.CopyLike {
		if err := validateCommandRule("writes.copy_like", spec.Command, "rule"); err != nil {
			return err
		}
		for field, values := range map[string][]string{
			"writes.copy_like.target_dir_flags":     spec.TargetDirFlags,
			"writes.copy_like.value_flags":          spec.ValueFlags,
			"writes.copy_like.optional_value_flags": spec.OptionalValueFlags,
			"writes.copy_like.bool_flags":           spec.BoolFlags,
			"writes.copy_like.directory_flags":      spec.DirectoryFlags,
			"writes.copy_like.symlink_flags":        spec.SymlinkFlags,
			"writes.copy_like.hardlink_flags":       spec.HardlinkFlags,
		} {
			if err := validateStrings(field, values); err != nil {
				return err
			}
		}
	}
	for _, spec := range p.SimpleWriters {
		if spec.Command == "" {
			return fmt.Errorf("writes.simple_writers contains empty command")
		}
		for field, values := range map[string][]string{
			"writes.simple_writers.value_flags":          spec.ValueFlags,
			"writes.simple_writers.optional_value_flags": spec.OptionalValueFlags,
			"writes.simple_writers.bool_flags":           spec.BoolFlags,
			"writes.simple_writers.output_flags":         spec.OutputFlags,
			"writes.simple_writers.input_flags":          spec.InputFlags,
			"writes.simple_writers.chdir_flags":          spec.ChdirFlags,
			"writes.simple_writers.reject_flags":         spec.RejectFlags,
		} {
			if err := validateStrings(field, values); err != nil {
				return err
			}
		}
	}
	if err := validateCommandRule("writes.sed", p.Sed.Command, "rule"); err != nil {
		return err
	}
	for field, values := range map[string][]string{
		"writes.sed.in_place_flags":       p.Sed.InPlaceFlags,
		"writes.sed.value_flags":          p.Sed.ValueFlags,
		"writes.sed.script_flags":         p.Sed.ScriptFlags,
		"writes.sed.bool_flags":           p.Sed.BoolFlags,
		"writes.sed.optional_value_flags": p.Sed.OptionalValueFlags,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	for _, spec := range p.OutputWriters {
		if spec.Command == "" || len(spec.OutputFlags) == 0 {
			return fmt.Errorf("writes.output_writers requires command and output_flags")
		}
		for field, values := range map[string][]string{
			"writes.output_writers.output_flags":         spec.OutputFlags,
			"writes.output_writers.value_flags":          spec.ValueFlags,
			"writes.output_writers.optional_value_flags": spec.OptionalValueFlags,
			"writes.output_writers.bool_flags":           spec.BoolFlags,
		} {
			if err := validateStrings(field, values); err != nil {
				return err
			}
		}
	}
	if p.DDCommand != "" {
		if err := validateStrings("writes.dd_keywords", p.DDKeywords); err != nil {
			return err
		}
		if len(p.DDKeywords) == 0 {
			return fmt.Errorf("writes.dd_keywords is empty")
		}
	}
	if err := validateStrings("writes.exec_dirs", p.ExecDirs); err != nil {
		return err
	}
	for _, dir := range p.ExecDirs {
		if !strings.HasPrefix(dir, "/") {
			return fmt.Errorf("writes.exec_dirs entry %q must be absolute", dir)
		}
	}
	if err := validateStrings("writes.permissions.commands", p.Permissions.Commands); err != nil {
		return err
	}
	for field, values := range map[string][]string{
		"writes.permissions.value_flags":           p.Permissions.ValueFlags,
		"writes.permissions.optional_value_flags":  p.Permissions.OptionalValueFlags,
		"writes.permissions.recursive_flags":       p.Permissions.RecursiveFlags,
		"writes.permissions.bool_flags":            p.Permissions.BoolFlags,
		"writes.permissions.mode_operand_commands": p.Permissions.ModeOperandCommands,
	} {
		if err := validateStrings(field, values); err != nil {
			return err
		}
	}
	return nil
}

func (p *FlagSet) validate(field string) error {
	for name, values := range map[string][]string{
		field + ".value_flags":          p.ValueFlags,
		field + ".optional_value_flags": p.OptionalValueFlags,
		field + ".bool_flags":           p.BoolFlags,
	} {
		if err := validateStrings(name, values); err != nil {
			return err
		}
	}
	return nil
}

func (p *ResolvePolicy) validate() error {
	if err := validateStrings("resolve.default_path", p.DefaultPath); err != nil {
		return err
	}
	for _, dir := range p.DefaultPath {
		if !strings.HasPrefix(dir, "/") {
			return fmt.Errorf("resolve.default_path entry %q must be absolute", dir)
		}
	}
	if len(p.DefaultPath) == 0 {
		return fmt.Errorf("resolve.default_path is empty")
	}
	if p.MaxSymlinks <= 0 {
		return fmt.Errorf("resolve.max_symlinks must be positive")
	}
	return nil
}

func (p *WrappersPolicy) validate() error {
	for name, spec := range map[string]OptionPolicy{
		"sudo": p.Sudo, "env": p.Env, "nice": p.Nice, "timeout": p.Timeout,
		"command": p.Command, "exec": p.Exec, "builtin": p.Builtin, "busybox": p.Busybox,
	} {
		if err := spec.validate("wrappers." + name); err != nil {
			return err
		}
	}
	for name, spec := range map[string]OptionPolicy{
		"nohup": p.Nohup, "setsid": p.Setsid, "stdbuf": p.Stdbuf,
		"ionice": p.Ionice, "time": p.Time,
	} {
		if spec.Command == "" {
			continue
		}
		if err := spec.validate("wrappers." + name); err != nil {
			return err
		}
	}
	return nil
}

func (p *OptionPolicy) validate(field string) error {
	if p.Command == "" {
		return fmt.Errorf("%s.command is empty", field)
	}
	for group, values := range map[string][]string{
		field + ".value_flags":          p.ValueFlags,
		field + ".optional_value_flags": p.OptionalValueFlags,
		field + ".bool_flags":           p.BoolFlags,
	} {
		if err := validateStrings(group, values); err != nil {
			return err
		}
	}
	for _, action := range p.Actions {
		if !allowedActions[action.Action] {
			return fmt.Errorf("%s has unknown action %q", field, action.Action)
		}
		if len(action.Flags) == 0 {
			return fmt.Errorf("%s action %q has no flags", field, action.Action)
		}
		if err := validateStrings(field+".actions.flags", action.Flags); err != nil {
			return err
		}
	}
	return nil
}

func (p *Policy) hasCommandPrefix(base string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool {
		return strings.HasPrefix(base, prefix)
	})
}
