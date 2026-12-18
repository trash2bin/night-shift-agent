// jsonc_test.go: интеграционные тесты JSONC-лайт файлов гейта.
package gate

import (
	"strings"
	"testing"
)

func TestParseRulesWithCommentsAndTrailingCommas(t *testing.T) {
	data := []byte(`// rules comment
{
  "read": [
    // one rule
    {"name": "commented", "argv_prefix": ["ls"],},
    {"name": "markers", "argv_prefix": ["echo", "http://host/*x*/"],},
  ],
  "mutate": [],
  "forbid": [], // end
}`)
	rules, err := parseRules(data)
	if err != nil {
		t.Fatalf("parseRules: %v", err)
	}
	if len(rules) != 2 || rules[0].Name != "commented" || rules[1].Name != "markers" {
		t.Fatalf("rules = %+v", rules)
	}
	if rules[1].ArgvPrefix[1] != "http://host/*x*/" {
		t.Fatalf("comment markers inside string changed: %q", rules[1].ArgvPrefix[1])
	}
}

func TestParsePolicyWithCommentsAndTrailingCommas(t *testing.T) {
	data := append([]byte("// policy comment\n"), defaultPolicyJSON...)
	data = append(data, []byte("\n/* end */\n")...)
	policy, err := parsePolicy(data)
	if err != nil {
		t.Fatalf("parsePolicy: %v", err)
	}
	if policy.Wrappers.MaxDepth != defaultPolicy.Wrappers.MaxDepth {
		t.Fatalf("max depth = %d", policy.Wrappers.MaxDepth)
	}

	trimmed := strings.TrimSpace(string(defaultPolicyJSON))
	if _, err := parsePolicy([]byte(trimmed[:len(trimmed)-1] + ",}")); err != nil {
		t.Fatalf("parsePolicy trailing comma: %v", err)
	}
}

func TestParseWithCommentsStillStrict(t *testing.T) {
	if _, err := parseRules([]byte(`{"read": [], "unknown": true} // c`)); err == nil {
		t.Fatal("unknown rule field accepted")
	}
	policy := strings.TrimSpace(string(defaultPolicyJSON))
	withUnknown := strings.Replace(policy, `"urls": {`, `"unknown": true, "urls": {`, 1)
	if _, err := parsePolicy([]byte(withUnknown)); err == nil {
		t.Fatal("unknown policy field accepted")
	}
	if _, err := parseRules([]byte(`{"read": []} {"read": []}`)); err == nil {
		t.Fatal("trailing data accepted")
	}
	if _, err := parseRules([]byte(`{"read": []} /*`)); err == nil {
		t.Fatal("unterminated block comment accepted")
	}
}
