// gate_test.go: формат отказов гейта и заметок памяти для модели.
package shared

import (
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/gate"
)

func TestGateRefusalFormat(t *testing.T) {
	cases := []struct {
		name   string
		result gate.Result
		want   string
	}{
		{
			name:   "mutate with cause",
			result: gate.Result{Class: gate.Mutate, Rule: "unknown-command", Cause: "unknown-tool --flag"},
			want:   "command requires a plan: unknown-command: unknown-tool --flag",
		},
		{
			name:   "mutate without cause",
			result: gate.Result{Class: gate.Mutate, Rule: "assignment"},
			want:   "command requires a plan: assignment",
		},
		{
			name:   "forbidden with cause",
			result: gate.Result{Class: gate.Forbidden, Rule: "forbidden-rm", Cause: "rm -rf /"},
			want:   "command is forbidden by rule forbidden-rm: rm -rf /",
		},
		{
			name:   "forbidden without cause",
			result: gate.Result{Class: gate.Forbidden, Rule: "forbidden-rm"},
			want:   "command is forbidden by rule forbidden-rm",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := GateRefusal(tc.result).Error(); got != tc.want {
				t.Fatalf("GateRefusal() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGateRefusalNote(t *testing.T) {
	note := GateRefusalNote("command", gate.Result{
		Class: gate.Forbidden,
		Rule:  "forbidden-rm",
		Cause: "rm -rf /var/lib/postgresql",
	}, "ls && rm -rf /var/lib/postgresql")
	if note != "gate refused command (forbidden-rm: rm -rf /var/lib/postgresql): ls && rm -rf /var/lib/postgresql" {
		t.Fatalf("forbidden note = %q", note)
	}
	note = GateRefusalNote("target_read", gate.Result{
		Class: gate.Mutate,
		Rule:  "unknown-command",
		Cause: "awk '{print}' /etc/hosts",
	}, "cat /etc/hosts; awk '{print}' /etc/hosts")
	if note != "gate required a plan for target_read (unknown-command: awk '{print}' /etc/hosts): cat /etc/hosts; awk '{print}' /etc/hosts" {
		t.Fatalf("mutate note = %q", note)
	}
}

func TestGateRefusalSensitiveReadFormat(t *testing.T) {
	cases := []struct {
		result gate.Result
		want   string
	}{
		{
			result: gate.Result{Class: gate.Mutate, Rule: "sensitive-read-env", Cause: ".env"},
			want:   "command requires a plan: sensitive-read-env: .env",
		},
		{
			result: gate.Result{Class: gate.Forbidden, Rule: "sensitive-read-env-forbid", Cause: ".env"},
			want:   "command is forbidden by rule sensitive-read-env-forbid: .env",
		},
	}
	for _, tc := range cases {
		if got := GateRefusal(tc.result).Error(); got != tc.want {
			t.Errorf("GateRefusal(%+v) = %q, want %q", tc.result, got, tc.want)
		}
	}
	if note := GateRefusalNote("target_read", cases[0].result, "cat .env"); note !=
		"gate required a plan for target_read (sensitive-read-env: .env): cat .env" {
		t.Fatalf("note = %q", note)
	}
}
