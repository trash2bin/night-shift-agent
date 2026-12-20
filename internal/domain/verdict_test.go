// verdict_test.go: совместимость старых вердиктов и четырёх исходов проверки.
package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVerdictEffectiveOutcomeAndTerminalFailure(t *testing.T) {
	cases := []struct {
		name     string
		verdict  Verdict
		want     VerdictOutcome
		terminal FailureReason
		isTerm   bool
	}{
		{"legacy passed", Verdict{OK: true}, VerdictOutcomePassed, "", false},
		{"legacy failed", Verdict{OK: false}, VerdictOutcomeFailed, "", false},
		{"explicit passed", Verdict{OK: true, Outcome: VerdictOutcomePassed}, VerdictOutcomePassed, "", false},
		{"unachievable", Verdict{OK: false, Outcome: VerdictOutcomeUnachievable}, VerdictOutcomeUnachievable, FailureUnachievable, true},
		{"refused", Verdict{OK: false, Outcome: VerdictOutcomeRefused}, VerdictOutcomeRefused, FailureRefused, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.verdict.EffectiveOutcome(); got != tc.want {
				t.Fatalf("EffectiveOutcome = %q, want %q", got, tc.want)
			}
			reason, ok := tc.verdict.TerminalFailure()
			if ok != tc.isTerm || reason != tc.terminal {
				t.Fatalf("TerminalFailure = %q, %v; want %q, %v", reason, ok, tc.terminal, tc.isTerm)
			}
		})
	}
	for _, outcome := range []VerdictOutcome{
		VerdictOutcomePassed, VerdictOutcomeFailed, VerdictOutcomeUnachievable, VerdictOutcomeRefused,
	} {
		if !outcome.Valid() {
			t.Errorf("outcome %q invalid", outcome)
		}
	}
	if VerdictOutcome("other").Valid() {
		t.Fatal("unknown outcome considered valid")
	}
}

func TestVerdictJSONBackwardCompatibility(t *testing.T) {
	var legacy Verdict
	if err := json.Unmarshal([]byte(`{"round":2,"ok":false,"checks":[],"remarks":"down"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Outcome != "" || legacy.EffectiveOutcome() != VerdictOutcomeFailed {
		t.Fatalf("legacy verdict = %+v outcome=%q", legacy, legacy.EffectiveOutcome())
	}
	data, err := json.Marshal(Verdict{Round: 1, OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"round":1,"ok":true,"checks":null,"remarks":""}` {
		t.Fatalf("legacy marshaled = %s", data)
	}
	data, err = json.Marshal(Verdict{Round: 1, OK: false, Outcome: VerdictOutcomeUnachievable, Remarks: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"round":1,"ok":false,"checks":null,"remarks":"x","outcome":"unachievable"}` {
		t.Fatalf("outcome marshaled = %s", data)
	}
}

func TestVerdictValidateRejectsContradictions(t *testing.T) {
	cases := []struct {
		name    string
		verdict Verdict
		wantErr string
	}{
		{
			"passed with failed check",
			Verdict{OK: true, Outcome: VerdictOutcomePassed, Checks: []Check{{Name: "nginx", Pass: false}}},
			"ok true requires all checks to pass",
		},
		{
			"legacy passed with failed check",
			Verdict{OK: true, Checks: []Check{{Name: "nginx", Pass: false}}},
			"ok true requires all checks to pass",
		},
		{
			"failed with only passing checks and no remarks",
			Verdict{OK: false, Checks: []Check{{Name: "nginx", Pass: true}}},
			"ok false requires failed checks or remarks",
		},
		{"refused without remarks", Verdict{OK: false, Outcome: VerdictOutcomeRefused, Remarks: "  "}, "requires non-empty remarks"},
		{"passed with ok false", Verdict{OK: false, Outcome: VerdictOutcomePassed, Remarks: "x"}, "requires ok true"},
		{"failed with ok true", Verdict{OK: true, Outcome: VerdictOutcomeFailed, Remarks: "x"}, "requires ok false"},
		{"unknown outcome", Verdict{OK: false, Outcome: "bogus", Remarks: "x"}, "invalid verdict outcome"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.verdict.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate err = %v, want %q", err, tc.wantErr)
			}
		})
	}
	valid := []Verdict{
		{OK: true},
		{OK: true, Checks: []Check{{Name: "nginx", Pass: true}}},
		{OK: false, Remarks: "down"},
		{OK: false, Checks: []Check{{Name: "nginx", Pass: false}}},
		{OK: false, Checks: []Check{{Name: "nginx", Pass: true}}, Remarks: "goal not met"},
		{OK: false, Outcome: VerdictOutcomeUnachievable, Remarks: "requires root"},
		{OK: false, Outcome: VerdictOutcomeRefused, Remarks: "ops refused"},
	}
	for i, verdict := range valid {
		if err := verdict.Validate(); err != nil {
			t.Fatalf("valid verdict %d rejected: %v (%+v)", i, err, verdict)
		}
	}
}
