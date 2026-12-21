// message_test.go: шаблоны message, слоты вопроса/плана, причины failed и проекции status/веба.
package orchestrator

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
)

func TestBuildMessageAllStatesAndFailureReasons(t *testing.T) {
	plan := samplePlan("7", 1, sampleAction(1))
	plan.Actions = append(plan.Actions, sampleAction(2))
	plan.PlanHash = domain.HashActions(plan.Actions)
	twoActions := []domain.ApprovedAction{
		{PlanID: plan.ID, Index: 1, ExecutionsUsed: 1, Repeat: 1},
		{PlanID: plan.ID, Index: 2, ExecutionsUsed: 0, Repeat: 1},
	}
	verdict := &domain.Verdict{
		Round: 1, OK: true,
		Checks: []domain.Check{
			{Name: "nginx active", Expected: "active", Actual: "active", Pass: true},
			{Name: "config valid", Expected: "ok", Actual: "ok", Pass: true},
		},
	}
	for _, tc := range []struct {
		name string
		task domain.Task
		want string
	}{
		{
			name: "investigating",
			task: domain.Task{ID: "7", State: domain.StateInvestigating},
			want: "Investigating: task 7 is in progress",
		},
		{
			name: "awaiting approval",
			task: domain.Task{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan},
			want: "Plan ready: 7-1 Fix nginx config and restart",
		},
		{
			name: "awaiting reply",
			task: domain.Task{ID: "7", State: domain.StateAwaitingReply, AwaitText: "Which unit?"},
			want: "Question: Which unit?",
		},
		{
			name: "awaiting reply no text",
			task: domain.Task{ID: "7", State: domain.StateAwaitingReply},
			want: "Question: (no text)",
		},
		{
			name: "executing plan",
			task: domain.Task{ID: "7", State: domain.StateExecuting, Plan: &plan},
			want: "Executing plan 7-1 (2 actions)",
		},
		{
			name: "executing waiting for lock",
			task: domain.Task{
				ID: "7", State: domain.StateExecuting, Plan: &plan, Message: executor.WaitMessage,
			},
			want: "Waiting for another plan to finish",
		},
		{
			name: "verifying with plan",
			task: domain.Task{
				ID: "7", State: domain.StateVerifying, Plan: &plan, VerifyRound: 2,
			},
			want: "Verifying plan 7-1, round 2",
		},
		{
			name: "verifying without plan",
			task: domain.Task{ID: "7", State: domain.StateVerifying, VerifyRound: 3},
			want: "Verifying task 7, round 3",
		},
		{
			name: "verifying first round default",
			task: domain.Task{ID: "7", State: domain.StateVerifying},
			want: "Verifying task 7, round 1",
		},
		{
			name: "done checks",
			task: domain.Task{ID: "7", State: domain.StateDone, Verdict: verdict},
			want: "Done: verify passed (2 checks)",
		},
		{
			name: "failed timeout in executing",
			task: domain.Task{
				ID: "7", State: domain.StateFailed, Failed: domain.FailureTimeout,
				FailedFrom: domain.StateExecuting, Plan: &plan, Pool: twoActions,
			},
			want: "Failed: timeout (1/2 actions executed)",
		},
		{
			name: "failed interrupted in executing",
			task: domain.Task{
				ID: "7", State: domain.StateFailed, Failed: domain.FailureInterrupted,
				FailedFrom: domain.StateExecuting, Plan: &plan, Pool: twoActions,
			},
			want: "Failed: interrupted (1/2 actions executed)",
		},
		{
			name: "failed timeout outside executing has no counters",
			task: domain.Task{
				ID: "7", State: domain.StateFailed, Failed: domain.FailureTimeout,
				FailedFrom: domain.StateInvestigating, Plan: &plan, Pool: twoActions,
			},
			want: "Failed: timeout",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMessage(tc.task)
			if got != tc.want {
				t.Fatalf("BuildMessage = %q, want %q", got, tc.want)
			}
			if again := BuildMessage(tc.task); again != got {
				t.Fatalf("BuildMessage not stable: %q vs %q", again, got)
			}
			if got == "" || strings.Contains(got, "\n") || utf8.RuneCountInString(got) > maxMessageRunes {
				t.Fatalf("invalid message %q", got)
			}
		})
	}
	for _, reason := range []domain.FailureReason{
		domain.FailureTimeout,
		domain.FailurePlansLimit,
		domain.FailureRepliesLimit,
		domain.FailureVerifyRounds,
		domain.FailureBudgetToolCalls,
		domain.FailureBudgetDuration,
		domain.FailureBudgetCost,
		domain.FailureBudgetTurns,
		domain.FailureHostKeyMismatch,
		domain.FailureSessionLost,
		domain.FailureSSHError,
		domain.FailureLLMError,
		domain.FailureInterrupted,
		domain.FailureUnachievable,
		domain.FailureRefused,
	} {
		task := domain.Task{
			ID: "7", State: domain.StateFailed, Failed: reason, FailedFrom: domain.StateInvestigating,
		}
		want := "Failed: " + string(reason)
		if got := BuildMessage(task); got != want {
			t.Errorf("failure %s message = %q, want %q", reason, got, want)
		}
	}
}

func TestBuildMessageTruncatesSlotsAndRemovesNewlines(t *testing.T) {
	plan := samplePlan("7", 1, sampleAction(1))
	plan.Summary = strings.Repeat("s", 400) + "\nsecond line"
	approval := BuildMessage(domain.Task{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan})
	if utf8.RuneCountInString(approval) > maxMessageRunes ||
		strings.Contains(approval, "\n") ||
		!strings.HasPrefix(approval, "Plan ready: 7-1 ") {
		t.Fatalf("approval message = %q", approval)
	}
	if approval != BuildMessage(domain.Task{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan}) {
		t.Fatal("truncated approval message is not stable")
	}
	question := BuildMessage(domain.Task{
		ID: "7", State: domain.StateAwaitingReply, AwaitText: strings.Repeat("q", 400) + "\nnext",
	})
	if utf8.RuneCountInString(question) > maxMessageRunes ||
		strings.Contains(question, "\n") ||
		!strings.HasPrefix(question, "Question: ") {
		t.Fatalf("question message = %q", question)
	}
	exec := domain.Task{
		ID: "7", State: domain.StateFailed, Failed: domain.FailureInterrupted,
		FailedFrom: domain.StateExecuting, Plan: &plan,
		Pool: domain.ApprovedPool{{PlanID: plan.ID, Index: 1, ExecutionsUsed: 1}},
	}
	if got := BuildMessage(exec); got != "Failed: interrupted (1/1 actions executed)" {
		t.Fatalf("interrupted message = %q", got)
	}
}

func TestAwaitingReplyMessageExtractedFromInteractionAndPersisted(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		interaction core.Interaction
		wantText    string
	}{
		{
			name: "title wins",
			interaction: core.Interaction{
				Kind:  core.InteractionKindQuestion,
				Title: "Choose a unit",
				FreeText: []core.FreeTextQuestion{{
					ID: "q1", Title: "Which unit?",
				}},
			},
			wantText: "Choose a unit",
		},
		{
			name: "questions joined",
			interaction: core.Interaction{
				Kind: core.InteractionKindQuestion,
				FreeText: []core.FreeTextQuestion{{
					ID: "q1", Title: "Which unit?",
				}},
				Choices: []core.ChoiceQuestion{{
					ID: "c1", Title: "Color?",
					Options: []core.Option{{ID: "red", Label: "Red"}},
				}},
			},
			wantText: "Which unit?; Color?",
		},
		{
			name: "empty interaction",
			interaction: core.Interaction{
				Kind:  core.InteractionKindQuestion,
				Title: "  ",
			},
			wantText: "(no text)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceHarness(t, nil)
			id, err := h.svc.Create(ctx, "fix")
			if err != nil {
				t.Fatal(err)
			}
			if err := h.svc.ApplyQuestion(ctx, id, tc.interaction); err != nil {
				t.Fatal(err)
			}
			task := h.task(t, id)
			wantMessage := "Question: " + tc.wantText
			if task.State != domain.StateAwaitingReply || task.AwaitText != tc.wantText ||
				task.Message != wantMessage {
				t.Fatalf("awaiting_reply task = %+v", task)
			}
			view, err := h.svc.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			status := domain.StatusViewOf(view)
			if view.Message != wantMessage || status.Message != wantMessage {
				t.Fatalf("status/web message mismatch: task=%q view=%q status=%q",
					task.Message, view.Message, status.Message)
			}
		})
	}
}

func TestStatusAndTaskViewShareMessageForEveryState(t *testing.T) {
	plan := samplePlan("7", 1, sampleAction(1))
	verdict := &domain.Verdict{
		Round: 1, OK: true,
		Checks: []domain.Check{{Name: "check", Expected: "a", Actual: "a", Pass: true}},
	}
	for _, task := range []domain.Task{
		{ID: "7", State: domain.StateInvestigating},
		{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan},
		{ID: "7", State: domain.StateAwaitingReply, AwaitText: "Which unit?"},
		{ID: "7", State: domain.StateExecuting, Plan: &plan},
		{ID: "7", State: domain.StateExecuting, Plan: &plan, Message: executor.WaitMessage},
		{ID: "7", State: domain.StateVerifying, Plan: &plan, VerifyRound: 1},
		{ID: "7", State: domain.StateVerifying, VerifyRound: 2},
		{ID: "7", State: domain.StateDone, Verdict: verdict},
		{ID: "7", State: domain.StateFailed, Failed: domain.FailureInterrupted,
			FailedFrom: domain.StateExecuting, Plan: &plan,
			Pool: domain.ApprovedPool{{PlanID: plan.ID, Index: 1, ExecutionsUsed: 1}}},
		{ID: "7", State: domain.StateFailed, Failed: domain.FailureSessionLost},
	} {
		message := BuildMessage(task)
		if task.Message == executor.WaitMessage {
			message = executor.WaitMessage
		}
		task.Message = message
		view := taskView(task)
		status := domain.StatusViewOf(view)
		if view.Message != message || status.Message != message {
			t.Fatalf("state %s message mismatch: want=%q taskView=%q status=%q",
				task.State, message, view.Message, status.Message)
		}
	}
}

func TestExecutingWaitMessageSurvivesActorCommit(t *testing.T) {
	ctx := context.Background()
	h := newServiceHarness(t, nil)
	id, err := h.svc.Create(ctx, "fix")
	if err != nil {
		t.Fatal(err)
	}
	plan := samplePlan(id, 1, sampleAction(1))
	h.seedAwaitingPlan(t, id, plan)
	if err := h.svc.Approve(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	actor, err := h.svc.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Mutate(ctx, domain.EventExecuteAction, func(next *domain.Task) error {
		next.Message = executor.WaitMessage
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	task := h.task(t, id)
	if task.State != domain.StateExecuting || task.Message != executor.WaitMessage ||
		BuildMessage(task) != executor.WaitMessage {
		t.Fatalf("executing wait task = %+v", task)
	}
}

func TestFitSlotTrimsCutAndDoesNotExceedFixedTemplate(t *testing.T) {
	got := fitSlot("Plan ready: ", "7-1 "+strings.Repeat("x", 2100), "", "")
	if utf8.RuneCountInString(got) != maxMessageRunes ||
		!strings.HasPrefix(got, "Plan ready: 7-1 ") || strings.HasSuffix(got, " ") ||
		!strings.HasSuffix(got, "…") {
		t.Fatalf("cut slot message = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	summary := strings.Repeat("s", 496)
	plan := samplePlan("7", 1, sampleAction(1))
	plan.Summary = summary
	full := BuildMessage(domain.Task{ID: "7", State: domain.StateAwaitingApproval, Plan: &plan})
	if !strings.Contains(full, summary) {
		t.Fatalf("496-rune summary was truncated: %q", full)
	}
	fixed := "prefix " + strings.Repeat("f", maxMessageRunes) + " suffix"
	if got := fitSlot(fixed, "slot", "", ""); got != fixed {
		t.Fatalf("overlong fixed template = %q, want unchanged fixed text", got)
	}
	if got := BuildMessage(domain.Task{ID: "7", State: domain.StateExecuting}); got != "Executing plan (0 actions)" {
		t.Fatalf("executing without plan = %q", got)
	}
	if got := fitSlot("Question: ", "a\r\nb\nc\rd", "", ""); got != "Question: a b c d" {
		t.Fatalf("newline normalization = %q", got)
	}
}
