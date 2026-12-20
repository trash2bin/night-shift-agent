// policy_test.go: тесты JSON-политики и её калибровки.
package gate

import (
	"encoding/json"
	"testing"

	"github.com/tidwall/jsonc"
)

func mutatePolicyJSON(t *testing.T, mutate func(doc map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(jsonc.ToJSON(defaultPolicyJSON), &doc); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(doc)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPolicyValidationRejects(t *testing.T) {
	rawBad := []string{
		`not json`,
		`{"unknown":true}`,
		`{"read":[]}`,
	}
	for _, data := range rawBad {
		if _, err := parsePolicy([]byte(data)); err == nil {
			t.Errorf("parsePolicy(%s): expected error", data)
		}
	}
	mutations := []func(map[string]any){
		func(doc map[string]any) { doc["wrappers"].(map[string]any)["max_depth"] = 0 },
		func(doc map[string]any) {
			doc["paths"].(map[string]any)["protected_files"] = []any{
				map[string]any{"rule": "x"},
			}
		},
		func(doc map[string]any) {
			doc["paths"].(map[string]any)["protected_files"] = []any{
				map[string]any{"rule": "", "exact": []any{"/tmp/x"}},
			}
		},
		func(doc map[string]any) {
			doc["wrappers"].(map[string]any)["sudo"].(map[string]any)["command"] = ""
		},
		func(doc map[string]any) {
			doc["wrappers"].(map[string]any)["sudo"].(map[string]any)["actions"] = []any{
				map[string]any{"action": "nope", "flags": []any{"-x"}},
			}
		},
		func(doc map[string]any) {
			doc["wrappers"].(map[string]any)["sudo"].(map[string]any)["actions"] = []any{
				map[string]any{"action": "edit", "flags": []any{}},
			}
		},
		func(doc map[string]any) {
			doc["unprovable"].(map[string]any)["commands"].(map[string]any)["eval"] = ""
		},
		func(doc map[string]any) {
			doc["env"].(map[string]any)["unsafe_vars"] = []any{""}
		},
		func(doc map[string]any) {
			doc["stdin"].(map[string]any)["readers"] = []any{}
		},
		func(doc map[string]any) {
			doc["resolve"].(map[string]any)["default_path"] = []any{"bin"}
		},
		func(doc map[string]any) {
			doc["resolve"].(map[string]any)["default_path"] = []any{}
		},
		func(doc map[string]any) {
			doc["resolve"].(map[string]any)["max_symlinks"] = 0
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["exec_dirs"] = []any{"usr/bin"}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["output_writers"] = []any{
				map[string]any{"command": "sort", "output_flags": []any{}},
			}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["dd_command"] = "dd"
			doc["writes"].(map[string]any)["dd_keywords"] = []any{}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["tee_flags"] = map[string]any{"value_flags": []any{""}}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["rm_flags"] = map[string]any{"bool_flags": []any{""}}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["permissions"].(map[string]any)["mode_operand_commands"] = []any{""}
		},
		func(doc map[string]any) {
			doc["unprovable"].(map[string]any)["shell_names"] = []any{""}
		},
		func(doc map[string]any) {
			doc["unprovable"].(map[string]any)["loader_prefixes"] = []any{""}
		},
		func(doc map[string]any) {
			doc["unprovable"].(map[string]any)["opaque_writers"] = []any{
				map[string]any{"command": ""},
			}
		},
		func(doc map[string]any) {
			doc["unprovable"].(map[string]any)["opaque_writers"] = []any{
				map[string]any{"command": "tar", "flags": []any{""}},
			}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["copy_like"].([]any)[0].(map[string]any)["optional_value_flags"] = []any{""}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["simple_writers"].([]any)[0].(map[string]any)["bool_flags"] = []any{""}
		},
		func(doc map[string]any) {
			doc["writes"].(map[string]any)["sed"].(map[string]any)["bool_flags"] = []any{""}
		},
	}
	for i, mutate := range mutations {
		if _, err := parsePolicy(mutatePolicyJSON(t, mutate)); err == nil {
			t.Errorf("mutation %d: expected error", i)
		}
	}
}

func TestPolicyWithoutOptionalWrappersStillValid(t *testing.T) {
	policy, err := parsePolicy(mutatePolicyJSON(t, func(doc map[string]any) {
		wrappers := doc["wrappers"].(map[string]any)
		for _, name := range []string{"nohup", "setsid", "stdbuf", "ionice", "time"} {
			delete(wrappers, name)
		}
	}))
	if err != nil {
		t.Fatalf("parsePolicy without optional wrappers: %v", err)
	}
	if got := policy.Wrappers.Nohup.Command; got != "" {
		t.Fatalf("absent nohup wrapper command = %q", got)
	}
}

func TestPolicyFullOverride(t *testing.T) {
	policy, err := parsePolicy(mutatePolicyJSON(t, func(doc map[string]any) {
		doc["wrappers"].(map[string]any)["max_depth"] = 2
	}))
	if err != nil {
		t.Fatalf("parsePolicy: %v", err)
	}
	if policy.Wrappers.MaxDepth != 2 || len(policy.Paths.SystemRoots) == 0 || len(policy.Stdin.Readers) == 0 {
		t.Fatalf("full policy lost defaults: %+v", policy)
	}
}

func TestPolicyCalibration(t *testing.T) {
	policy, err := parsePolicy(mutatePolicyJSON(t, func(doc map[string]any) {
		paths := doc["paths"].(map[string]any)
		paths["safe_devices"] = []any{"/dev/null"}
		paths["protected_files"] = []any{
			map[string]any{"rule": "forbidden-write-calibration", "exact": []any{"/srv/locked"}},
		}
		doc["env"].(map[string]any)["unsafe_vars"] = []any{"FOO"}
		doc["stdin"].(map[string]any)["readers"] = []any{
			map[string]any{"command": "cat"},
		}
	}))
	if err != nil {
		t.Fatalf("parsePolicy: %v", err)
	}
	rules, err := parseRules(defaultRulesJSON)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{policy: policy, rules: rules}
	cases := []struct {
		command string
		want    Result
	}{
		{"echo x > /srv/locked", Result{Class: Forbidden, Rule: "forbidden-write-calibration", Cause: "redirect > /srv/locked"}},
		{"echo x > /etc/sudoers", Result{Class: Mutate, Rule: "redirect-write", Cause: "redirect > /etc/sudoers"}},
		{"cat data > /dev/zero", Result{Class: Forbidden, Rule: "forbidden-write-device", Cause: "redirect > /dev/zero"}},
		{"cat data > /dev/null", Result{Class: Read, Rule: "read-cat"}},
		{"FOO=bar cat /etc/hosts", Result{Class: Forbidden, Rule: "forbidden-env-assignment", Cause: "FOO=bar"}},
		{"PATH=/tmp cat /etc/hosts", Result{Class: Mutate, Rule: "assignment", Cause: "PATH=/tmp"}},
		{"head -n 20", Result{Class: Read, Rule: "read-head"}},
	}
	for _, tc := range cases {
		if got := engine.Classify(tc.command); got != tc.want {
			t.Errorf("Classify(%q) = %+v, want %+v", tc.command, got, tc.want)
		}
	}
}
