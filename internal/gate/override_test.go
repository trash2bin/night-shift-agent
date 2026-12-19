// override_test.go: загрузка файла переопределения и защита постоянного набора.
package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOverrideMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	engine, warnings, err := LoadOverride(path)
	if err != nil {
		t.Fatalf("LoadOverride(%q): %v", path, err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	if got := engine.Classify("cat /etc/hosts"); got.Class != Read {
		t.Fatalf("default engine classify = %+v", got)
	}
}

func TestLoadOverrideAddsRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate-rules.jsonc")
	data := []byte(`// override example with comments and trailing commas
{
  "read": [
    {"name": "systemctl-list-dependencies", "argv_prefix": ["systemctl", "list-dependencies"]},
  ],
  "mutate": [],
  "forbid": [
    {"name": "systemctl-reload-forbid", "argv_prefix": ["systemctl", "reload"]},
  ],
}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	engine, warnings, err := LoadOverride(path)
	if err != nil {
		t.Fatalf("LoadOverride(%q): %v", path, err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	cases := []struct {
		command string
		want    Result
	}{
		{"systemctl list-dependencies nginx", Result{Class: Read, Rule: "systemctl-list-dependencies"}},
		{"systemctl reload nginx", Result{Class: Forbidden, Rule: "systemctl-reload-forbid", Cause: "systemctl reload nginx"}},
	}
	for _, tc := range cases {
		if got := engine.Classify(tc.command); got != tc.want {
			t.Errorf("Classify(%q) = %+v, want %+v", tc.command, got, tc.want)
		}
	}
	rules, err := parseRules(data)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{
		"systemctl-list-dependencies": "systemctl list-dependencies nginx",
		"systemctl-reload-forbid":     "systemctl reload nginx",
	}
	for _, rule := range rules {
		command, ok := fixtures[rule.Name]
		if !ok {
			t.Errorf("override example rule %q has no fixture", rule.Name)
			continue
		}
		got := engine.Classify(command)
		if got.Class != rule.Class || got.Rule != rule.Name {
			t.Errorf("example fixture %q = %+v, want %s (%s)", command, got, rule.Class, rule.Name)
		}
	}
}

func TestLoadOverrideIgnoresPermanent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate-rules.jsonc")
	data := `{
  "read": [
    {"name": "loosen-rm", "argv_prefix": ["rm", "-rf", "/"]},
    {"name": "loosen-psql", "argv_prefix": ["psql"]},
    {"name": "loosen-tail", "argv_prefix": ["tail", "-f"]}
  ]
}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, warnings, err := LoadOverride(path)
	if err != nil {
		t.Fatalf("LoadOverride: %v", err)
	}
	if len(warnings) != 3 {
		t.Fatalf("warnings = %v, want 3", warnings)
	}
	for _, name := range []string{"loosen-rm", "loosen-psql", "loosen-tail"} {
		found := false
		for _, warning := range warnings {
			if strings.Contains(warning, name) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("warnings %v do not mention %q", warnings, name)
		}
	}
	checks := []struct {
		command string
		rule    string
	}{
		{"rm -rf /", "forbidden-rm"},
		{"psql", "forbidden-database"},
		{"tail -f /var/log/nginx/error.log", "forbidden-tail-follow"},
	}
	for _, tc := range checks {
		got := engine.Classify(tc.command)
		if got.Class != Forbidden || got.Rule != tc.rule {
			t.Errorf("Classify(%q) = %+v, want forbidden (%s)", tc.command, got, tc.rule)
		}
	}
}

func TestLoadOverrideMutateAndForbidRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate-rules.jsonc")
	data := `{
  "mutate": [
    {"name": "mutate-cat", "argv_prefix": ["cat"]}
  ],
  "forbid": [
    {"name": "forbid-sudo-cat", "argv_prefix": ["sudo", "cat"]}
  ]
}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, warnings, err := LoadOverride(path)
	if err != nil {
		t.Fatalf("LoadOverride: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	if got := engine.Classify("cat /etc/hosts"); got != (Result{Class: Mutate, Rule: "mutate-cat", Cause: "cat /etc/hosts"}) {
		t.Fatalf("mutate cat = %+v", got)
	}
	if got := engine.Classify("sudo cat /etc/hosts"); got != (Result{Class: Forbidden, Rule: "forbid-sudo-cat", Cause: "sudo cat /etc/hosts"}) {
		t.Fatalf("forbid sudo cat = %+v", got)
	}
	if got := engine.Classify("cat /etc/hosts > /tmp/x"); got.Class != Mutate {
		t.Fatalf("cat write = %+v", got)
	}
}

func TestLoadOverrideRejectsRestrictedReadRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate-rules.jsonc")
	data := `{
  "read": [
    {"name": "r-rm", "argv_prefix": ["rm"]},
    {"name": "r-nginx", "argv_prefix": ["nginx"]},
    {"name": "r-curl", "argv_prefix": ["curl"]},
    {"name": "r-chmod", "argv_prefix": ["chmod"]},
    {"name": "r-systemctl", "argv_prefix": ["systemctl"]}
  ]
}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, warnings, err := LoadOverride(path)
	if err != nil {
		t.Fatalf("LoadOverride: %v", err)
	}
	if len(warnings) != 5 {
		t.Fatalf("warnings = %v, want 5", warnings)
	}
	for _, command := range []string{
		"rm -rf /tmp/x",
		"nginx -s reload",
		"curl -s -o /tmp/x http://127.0.0.1/",
		"chmod 640 /tmp/x",
	} {
		if got := engine.Classify(command); got.Class == Read {
			t.Errorf("Classify(%q) = %+v, want non-read", command, got)
		}
	}
}

func TestLoadOverrideRejects(t *testing.T) {
	bad := []string{
		``,
		`not json`,
		`{"read":[{"name":"x","argv_prefix":[]}]}`,
		`{"read":[{"name":"x","argv_prefix":["ls"],"unknown":true}]}`,
		`{"read":[{"name":"x","argv_prefix":["ls"],"min_args":2,"max_args":1}]}`,
		`{"read":[{"name":"x","argv_prefix":["ls"]}],"forbid":[{"name":"x","argv_prefix":["rm"]}]}`,
		`{"read":[{"name":"read-ls","argv_prefix":["ls"]}]}`,
	}
	for i, data := range bad {
		path := filepath.Join(t.TempDir(), "gate-rules.jsonc")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOverride(path); err == nil {
			t.Errorf("case %d: LoadOverride(%s) expected error", i, data)
		}
	}
	if _, _, err := LoadOverride(t.TempDir()); err == nil {
		t.Error("LoadOverride(directory) expected error")
	}
}
