// outcomes_test.go: терминальные исходы verify (unachievable/refused), журнал, message и scripted-рантайм.
package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func TestTerminalVerdictOutcomesFailWithoutOpsResume(t *testing.T) {
	cases := []struct {
		name    string
		outcome domain.VerdictOutcome
		reason  domain.FailureReason
	}{
		{"unachievable", domain.VerdictOutcomeUnachievable, domain.FailureUnachievable},
		{"refused", domain.VerdictOutcomeRefused, domain.FailureRefused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resumer := &fakeResumer{}
			h := newServiceHarness(t, func(opts *Options) {
				opts.Resumer = resumer
				opts.Limits.VerifyRounds = 1
			})
			ctx := context.Background()
			id := seedVerifying(t, h, sampleAction(1))
			verdict := domain.Verdict{
				Round:   1,
				OK:      false,
				Outcome: tc.outcome,
				Remarks: "verified facts",
				Checks:  []domain.Check{{Name: "fact", Expected: "yes", Actual: "no", Pass: false}},
			}
			if err := h.svc.ApplyVerdict(ctx, id, verdict); err != nil {
				t.Fatal(err)
			}
			task := h.task(t, id)
			if task.State != domain.StateFailed || task.Failed != tc.reason ||
				task.Message != "Failed: "+string(tc.reason) {
				t.Fatalf("task = %+v", task)
			}
			if task.Verdict == nil || task.Verdict.EffectiveOutcome() != tc.outcome ||
				len(task.VerdictHistory) != 1 || task.VerdictHistory[0].EffectiveOutcome() != tc.outcome {
				t.Fatalf("verdict=%+v history=%+v", task.Verdict, task.VerdictHistory)
			}
			if len(resumer.calls) != 0 || len(h.agent.replies()) != 0 {
				t.Fatalf("ops resumed on terminal outcome: calls=%+v replies=%+v", resumer.calls, h.agent.replies())
			}
			events := h.events(t)
			var sawVerify, sawResult bool
			for _, ev := range events {
				if ev.Type == journal.TypeVerify {
					sawVerify = true
					if !strings.Contains(ev.Content, `"outcome":"`+string(tc.outcome)+`"`) {
						t.Fatalf("verify event missing outcome: %+v", ev)
					}
				}
				if ev.Type == journal.TypeResult {
					want := `{"state":"failed","reason":"` + string(tc.reason) + `"}`
					if ev.Content == want {
						sawResult = true
					}
				}
			}
			if !sawVerify || !sawResult {
				t.Fatalf("journal missing verify/result: %+v", events)
			}
			view, err := h.svc.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if view.Failed != string(tc.reason) || view.Verdict == nil ||
				view.Verdict.Outcome != tc.outcome || view.State != string(domain.StateFailed) {
				t.Fatalf("view = %+v", view)
			}
		})
	}
}

func TestTerminalOutcomeProcessedBeforeVerifyRoundLimit(t *testing.T) {
	h := newServiceHarness(t, func(opts *Options) { opts.Limits.VerifyRounds = 1 })
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 1, OK: false, Outcome: domain.VerdictOutcomeRefused, Remarks: "ops refused",
	}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.Failed != domain.FailureRefused || task.Message != "Failed: refused" {
		t.Fatalf("task = %+v", task)
	}
}

func TestOrdinaryFailedOutcomeStillResumesOps(t *testing.T) {
	resumer := &fakeResumer{}
	h := newServiceHarness(t, func(opts *Options) { opts.Resumer = resumer })
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 1, OK: false, Outcome: domain.VerdictOutcomeFailed, Remarks: "try again",
	}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateInvestigating || task.Failed != "" || len(resumer.calls) != 1 {
		t.Fatalf("task = %+v resumer=%d", task, len(resumer.calls))
	}
}

func TestInvalidVerdictOutcomeRejectedWithoutTransition(t *testing.T) {
	h := newServiceHarness(t, nil)
	ctx := context.Background()
	id := seedVerifying(t, h, sampleAction(1))
	if err := h.svc.ApplyVerdict(ctx, id, domain.Verdict{
		Round: 1, OK: false, Outcome: "bogus", Remarks: "x",
	}); err == nil || !strings.Contains(err.Error(), "invalid verdict outcome") {
		t.Fatalf("err = %v", err)
	}
	if task := h.task(t, id); task.State != domain.StateVerifying || task.Verdict != nil {
		t.Fatalf("task changed after invalid outcome: %+v", task)
	}
}

func TestContradictoryVerdictRejectedWithoutTransition(t *testing.T) {
	cases := []struct {
		name    string
		verdict domain.Verdict
		wantErr string
	}{
		{
			"passed with failed check",
			domain.Verdict{Round: 1, OK: true, Outcome: domain.VerdictOutcomePassed, Checks: []domain.Check{{Name: "c", Pass: false}}},
			"ok true requires all checks to pass",
		},
		{
			"failed with passing checks and empty remarks",
			domain.Verdict{Round: 1, OK: false, Checks: []domain.Check{{Name: "c", Pass: true}}},
			"ok false requires failed checks or remarks",
		},
		{
			"refused without remarks",
			domain.Verdict{Round: 1, OK: false, Outcome: domain.VerdictOutcomeRefused},
			"requires non-empty remarks",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceHarness(t, nil)
			ctx := context.Background()
			id := seedVerifying(t, h, sampleAction(1))
			if err := h.svc.ApplyVerdict(ctx, id, tc.verdict); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ApplyVerdict err = %v, want %q", err, tc.wantErr)
			}
			task := h.task(t, id)
			if task.State != domain.StateVerifying || task.Verdict != nil || len(task.VerdictHistory) != 0 {
				t.Fatalf("task changed after rejected verdict: %+v", task)
			}
		})
	}
}

func TestRuntimeScriptedTerminalVerifyOutcomesDoNotResumeOps(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome string
		reason  domain.FailureReason
	}{
		{"unachievable", "unachievable", domain.FailureUnachievable},
		{"refused", "refused", domain.FailureRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verdictArgs := `{"ok":false,"outcome":"` + tc.outcome + `","checks":[{"name":"fact","expected":"ok","actual":"blocked","pass":false}],"remarks":"facts from the server"}`
			h := newRuntimeHarness(t, nil,
				runtimeText("I cannot change this server"),
				runtimeCalls(core.ToolCall{ID: "v1", Name: "submit_verdict", Arguments: json.RawMessage(verdictArgs)}),
				runtimeText("verification complete"),
			)
			ctx := context.Background()
			id, err := h.svc.Create(ctx, "impossible task")
			if err != nil {
				t.Fatal(err)
			}
			task := waitTaskState(t, h.store, id, domain.StateFailed)
			if task.Failed != tc.reason || task.Message != "Failed: "+string(tc.reason) {
				t.Fatalf("task = %+v", task)
			}
			if task.Verdict == nil || string(task.Verdict.Outcome) != tc.outcome ||
				len(task.VerdictHistory) != 1 {
				t.Fatalf("verdict = %+v history=%+v", task.Verdict, task.VerdictHistory)
			}
			// Никакого нового ответа ops после терминального исхода быть не должно.
			history, err := h.sessions.LoadHistory(ctx, task.OpsConversationID)
			if err != nil {
				t.Fatal(err)
			}
			if len(history) > 2 {
				t.Fatalf("ops conversation grew after terminal verdict: %d messages", len(history))
			}
			events, err := journal.Read(h.journalPath)
			if err != nil {
				t.Fatal(err)
			}
			var sawVerify, sawResult bool
			for _, ev := range events {
				if ev.Type == journal.TypeVerify && strings.Contains(ev.Content, `"outcome":"`+tc.outcome+`"`) {
					sawVerify = true
				}
				if ev.Type == journal.TypeResult &&
					ev.Content == `{"state":"failed","reason":"`+string(tc.reason)+`"}` {
					sawResult = true
				}
			}
			if !sawVerify || !sawResult {
				t.Fatalf("journal missing terminal events: %+v", events)
			}
		})
	}
}
