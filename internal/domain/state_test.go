// state_test.go: проверка таблицы переходов и закрытых списков значений.
package domain

import "testing"

var allStates = []State{
	StateInvestigating,
	StateAwaitingApproval,
	StateAwaitingReply,
	StateExecuting,
	StateVerifying,
	StateDone,
	StateFailed,
}

var allEvents = []Event{
	EventFinishPlan,
	EventAskUser,
	EventApprove,
	EventReject,
	EventReply,
	EventExecuteAction,
	EventModelAnswered,
	EventVerifyRejected,
	EventVerifyPassed,
	EventFail,
}

func TestNextStateTransitions(t *testing.T) {
	allowed := []Transition{
		{From: StateInvestigating, Event: EventFinishPlan, To: StateAwaitingApproval},
		{From: StateInvestigating, Event: EventAskUser, To: StateAwaitingReply},
		{From: StateInvestigating, Event: EventExecuteAction, To: StateExecuting},
		{From: StateInvestigating, Event: EventModelAnswered, To: StateVerifying},
		{From: StateInvestigating, Event: EventFail, To: StateFailed},
		{From: StateExecuting, Event: EventFinishPlan, To: StateAwaitingApproval},
		{From: StateExecuting, Event: EventAskUser, To: StateAwaitingReply},
		{From: StateExecuting, Event: EventExecuteAction, To: StateExecuting},
		{From: StateExecuting, Event: EventModelAnswered, To: StateVerifying},
		{From: StateExecuting, Event: EventFail, To: StateFailed},
		{From: StateAwaitingApproval, Event: EventApprove, To: StateInvestigating},
		{From: StateAwaitingApproval, Event: EventReject, To: StateInvestigating},
		{From: StateAwaitingApproval, Event: EventFail, To: StateFailed},
		{From: StateAwaitingReply, Event: EventReply, To: StateInvestigating},
		{From: StateAwaitingReply, Event: EventFail, To: StateFailed},
		{From: StateVerifying, Event: EventVerifyRejected, To: StateInvestigating},
		{From: StateVerifying, Event: EventVerifyPassed, To: StateDone},
		{From: StateVerifying, Event: EventFail, To: StateFailed},
	}

	if len(transitions) != len(allowed) {
		t.Fatalf("transition table has %d rows, expected %d", len(transitions), len(allowed))
	}
	for i, want := range allowed {
		if transitions[i] != want {
			t.Errorf("transition row %d = %+v, want %+v", i, transitions[i], want)
		}
	}

	for _, from := range allStates {
		for _, event := range allEvents {
			got, ok := NextState(from, event)
			var want State
			found := false
			for _, tr := range allowed {
				if tr.From == from && tr.Event == event {
					want = tr.To
					found = true
					break
				}
			}
			if ok != found {
				t.Errorf("NextState(%q, %q) ok = %v, want %v", from, event, ok, found)
				continue
			}
			if found && got != want {
				t.Errorf("NextState(%q, %q) = %q, want %q", from, event, got, want)
			}
		}
	}
}

func TestTerminalStatesHaveNoTransitions(t *testing.T) {
	for _, from := range []State{StateDone, StateFailed} {
		if !from.IsTerminal() {
			t.Errorf("state %q must be terminal", from)
		}
		for _, event := range allEvents {
			if to, ok := NextState(from, event); ok {
				t.Errorf("NextState(%q, %q) = %q, want no transition", from, event, to)
			}
		}
	}
	for _, from := range []State{StateInvestigating, StateAwaitingApproval, StateAwaitingReply, StateExecuting, StateVerifying} {
		if from.IsTerminal() {
			t.Errorf("state %q must not be terminal", from)
		}
	}
}

func TestNextStateUnknownValues(t *testing.T) {
	if _, ok := NextState(State("unknown"), EventFail); ok {
		t.Error("unknown state must have no transitions")
	}
	if _, ok := NextState(StateInvestigating, Event("unknown")); ok {
		t.Error("unknown event must have no transitions")
	}
}

func TestStateValid(t *testing.T) {
	for _, s := range allStates {
		if !s.Valid() {
			t.Errorf("state %q must be valid", s)
		}
	}
	for _, s := range []State{"", "running", "DONE"} {
		if s.Valid() {
			t.Errorf("state %q must be invalid", s)
		}
	}
}

func TestFailureReasonValid(t *testing.T) {
	valid := []FailureReason{
		FailureTimeout, FailurePlansLimit, FailureRepliesLimit, FailureVerifyRounds,
		FailureBudgetToolCalls, FailureBudgetDuration, FailureBudgetCost, FailureBudgetTurns,
		FailureHostKeyMismatch, FailureSessionLost, FailureSSHError, FailureLLMError,
		FailureInterrupted,
	}
	if len(valid) != 13 {
		t.Fatalf("expected 13 failure reasons, got %d", len(valid))
	}
	for _, r := range valid {
		if !r.Valid() {
			t.Errorf("reason %q must be valid", r)
		}
	}
	for _, r := range []FailureReason{"", "unknown", "timeout "} {
		if r.Valid() {
			t.Errorf("reason %q must be invalid", r)
		}
	}
}

func TestRiskValid(t *testing.T) {
	for _, r := range []Risk{RiskLow, RiskMedium, RiskHigh} {
		if !r.Valid() {
			t.Errorf("risk %q must be valid", r)
		}
	}
	for _, r := range []Risk{"", "forbidden", "HIGH"} {
		if r.Valid() {
			t.Errorf("risk %q must be invalid", r)
		}
	}
}

func TestActiveStates(t *testing.T) {
	wantActive := map[State]bool{
		StateInvestigating:    true,
		StateAwaitingApproval: false,
		StateAwaitingReply:    false,
		StateExecuting:        true,
		StateVerifying:        true,
		StateDone:             false,
		StateFailed:           false,
	}
	for _, state := range allStates {
		if got := state.Active(); got != wantActive[state] {
			t.Errorf("%s.Active() = %v, want %v", state, got, wantActive[state])
		}
	}
}
