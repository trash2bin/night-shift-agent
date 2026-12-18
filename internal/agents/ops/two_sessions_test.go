// two_sessions_test.go: две запаркованные сессии в разных диалогах и возобновление после рестарта.
package ops

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	agentfilestore "github.com/trash2bin/agentygo/store/filestore"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

type multiSessionEngine struct {
	service *agent.Service
	llm     *corellm.ScriptedClient
	store   *agentfilestore.Store
	root    string
}

func newMultiSessionEngine(
	t *testing.T,
	root string,
	providers *Providers,
	responses ...corellm.Response,
) *multiSessionEngine {
	t.Helper()
	fs, err := agentfilestore.Open(agentfilestore.Config{
		Root: root,
		DefaultBudget: core.Budget{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxDurationMillis: 60_000,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	scripted := &corellm.ScriptedClient{Responses: responses}
	service, err := agent.NewService(agent.Dependencies{
		LLM:           scripted,
		Tools:         providers.Lookup,
		Sessions:      fs,
		Plans:         fs,
		SessionSink:   fs,
		UsageSink:     fs,
		Conversations: fs,
		Index:         fs,
		Guard:         agent.NilGuard{},
		Meter:         meter.Noop{},
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Loop:          core.LoopConfig{ExtraTurns: 2, MaxToolParallelism: 2, ToolRatePerSecond: 50, ToolRateBurst: 10, ParkingTTLMillis: 876000 * 3600 * 1000, WrapUpPrompt: prompts.WrapUp()},
		Options:       core.Options{DisableAskUser: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterFront(service); err != nil {
		t.Fatal(err)
	}
	return &multiSessionEngine{service: service, llm: scripted, store: fs, root: root}
}

func planToolCalls(prefix, title string, argv []string) []core.ToolCall {
	actions, err := json.Marshal(map[string]any{
		"actions": []map[string]any{{
			"kind":    "command",
			"command": map[string]any{"argv": argv},
		}},
	})
	if err != nil {
		panic(err)
	}
	startArgs, _ := json.Marshal(map[string]string{"title": title})
	finishArgs, _ := json.Marshal(map[string]string{"summary": title})
	return []core.ToolCall{
		{ID: prefix + "-start", Name: "start_plan", Arguments: startArgs},
		{ID: prefix + "-add", Name: "add_actions", Arguments: actions},
		{ID: prefix + "-finish", Name: "finish_plan", Arguments: finishArgs},
	}
}

func startTaskSession(
	t *testing.T,
	engine *multiSessionEngine,
	h *testHarness,
	providers *Providers,
	taskID domain.TaskID,
	text string,
) agent.Session {
	t.Helper()
	task, err := h.repo.Get(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != taskID {
		t.Fatalf("task = %+v, want id %s", task, taskID)
	}
	session, err := StartSession(context.Background(), engine.service, StartParams{
		TaskID: taskID, Repository: h.repo, Providers: providers,
		Text: text, SystemPrompt: "system prompt for " + string(taskID),
		Tools: h.provider(t),
		Budget: BudgetConfig{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxToolCalls: 20,
			MaxDuration: time.Minute, MaxCostUSD: -1,
		},
		DisableAskUser: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func decodeParkedPlan(t *testing.T, interaction core.Event) domain.Plan {
	t.Helper()
	if interaction.Interaction == nil || interaction.Interaction.Kind != "approval" {
		t.Fatalf("interaction = %+v", interaction.Interaction)
	}
	var plan domain.Plan
	if err := json.Unmarshal(interaction.Interaction.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestTwoParkedSessionsInDifferentConversationsResumeAfterEngineRestart(t *testing.T) {
	ctx := context.Background()
	hA := newHarnessWith(t, harnessOptions{taskID: "7"})
	hB := newHarnessWith(t, harnessOptions{taskID: "8"})
	providers1 := NewProviders()
	root := filepath.Join(t.TempDir(), "engine")
	engine1 := newMultiSessionEngine(t, root, providers1,
		callsResponse(planToolCalls("a", "fix nginx A", []string{"touch", "/tmp/a"})...),
		callsResponse(planToolCalls("b", "fix nginx B", []string{"touch", "/tmp/b"})...),
	)

	sessionA := startTaskSession(t, engine1, hA, providers1, "7", "fix nginx on A")
	interactionA := waitEvent(t, sessionA.Events, core.EventInteraction)
	planA := decodeParkedPlan(t, interactionA)
	sessionB := startTaskSession(t, engine1, hB, providers1, "8", "fix nginx on B")
	interactionB := waitEvent(t, sessionB.Events, core.EventInteraction)
	planB := decodeParkedPlan(t, interactionB)

	if sessionA.ID == sessionB.ID || sessionA.ConversationID == sessionB.ConversationID {
		t.Fatalf("sessions share ids: A=%+v B=%+v", sessionA, sessionB)
	}
	if planA.ID != "7-1" || planB.ID != "8-1" {
		t.Fatalf("parked plans = %+v / %+v", planA, planB)
	}
	if interactionA.Interaction.ID == "" ||
		interactionA.Interaction.ID == interactionB.Interaction.ID {
		t.Fatalf("pending input ids = %q / %q, want distinct non-empty",
			interactionA.Interaction.ID, interactionB.Interaction.ID)
	}
	stateA1, err := engine1.service.State(ctx, sessionA.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	stateB1, err := engine1.service.State(ctx, sessionB.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if stateA1.Status != core.StatusWaiting || stateA1.PendingInput == nil ||
		stateA1.PendingInput.ID != interactionA.Interaction.ID ||
		stateB1.Status != core.StatusWaiting || stateB1.PendingInput == nil ||
		stateB1.PendingInput.ID != interactionB.Interaction.ID {
		t.Fatalf("parked states = %+v / %+v", stateA1, stateB1)
	}

	// Новый процесс: новая служба ядра над тем же хранилищем и провайдеры по сохранённым id.
	providers2 := NewProviders()
	providers2.Register(core.SessionRef{
		SessionID: sessionA.ID, ConversationID: sessionA.ConversationID,
	}, hA.provider(t))
	providers2.Register(core.SessionRef{
		SessionID: sessionB.ID, ConversationID: sessionB.ConversationID,
	}, hB.provider(t))
	engine2 := newMultiSessionEngine(t, root, providers2,
		textResponse("A approved and completed"),
		textResponse("B handled separately"),
	)

	attachedA, err := engine2.service.Attach(ctx, sessionA.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	redeliveredA := waitEvent(t, attachedA.Events, core.EventInteraction)
	if redeliveredA.Interaction == nil || redeliveredA.Interaction.ID != interactionA.Interaction.ID {
		t.Fatalf("redelivered A interaction = %+v, want id %s",
			redeliveredA.Interaction, interactionA.Interaction.ID)
	}
	attachedB, err := engine2.service.Attach(ctx, sessionB.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	redeliveredB := waitEvent(t, attachedB.Events, core.EventInteraction)
	if redeliveredB.Interaction == nil || redeliveredB.Interaction.ID != interactionB.Interaction.ID {
		t.Fatalf("redelivered B interaction = %+v, want id %s",
			redeliveredB.Interaction, interactionB.Interaction.ID)
	}
	restoredA, err := engine2.service.State(ctx, sessionA.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	restoredB, err := engine2.service.State(ctx, sessionB.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if restoredA.PendingInput == nil || restoredA.PendingInput.ID != interactionA.Interaction.ID ||
		restoredB.PendingInput == nil || restoredB.PendingInput.ID != interactionB.Interaction.ID {
		t.Fatalf("restored pending inputs = %+v / %+v", restoredA.PendingInput, restoredB.PendingInput)
	}
	if restoredA.ConversationID != sessionA.ConversationID ||
		restoredB.ConversationID != sessionB.ConversationID {
		t.Fatalf("restored conversations = %q/%q, want %q/%q",
			restoredA.ConversationID, restoredB.ConversationID,
			sessionA.ConversationID, sessionB.ConversationID)
	}

	// Одобряем и завершаем только первую задачу.
	if _, err := hA.coord.Mutate(ctx, domain.EventApprove, func(task *domain.Task) error {
		task.Decision = &domain.Decision{
			PlanID: planA.ID, PlanHash: planA.PlanHash,
			Decision: domain.DecisionApprove, Note: "approve A",
		}
		task.PendingNote = ""
		return executor.ApprovePlan(task, false)
	}); err != nil {
		t.Fatal(err)
	}
	approvalA, err := json.Marshal(DecisionPayload{
		Decision: domain.DecisionApprove, Note: "approve A",
		PlanID: planA.ID, PlanHash: planA.PlanHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine2.service.Reply(ctx, sessionA.ID, UserID, core.Reply{Payload: approvalA}); err != nil {
		t.Fatal(err)
	}
	eventsA := collectEvents(t, attachedA.Events)
	assertCompletedSession(t, eventsA)

	// Вторая задача осталась запаркована со своим вопросом и планом.
	stateBAfterA, err := engine2.service.State(ctx, sessionB.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if stateBAfterA.Status != core.StatusWaiting || stateBAfterA.PendingInput == nil ||
		stateBAfterA.PendingInput.ID != interactionB.Interaction.ID {
		t.Fatalf("task B changed after approving A: %+v", stateBAfterA)
	}
	taskB, err := hB.repo.Get("8")
	if err != nil {
		t.Fatal(err)
	}
	if taskB.State != domain.StateAwaitingApproval || taskB.Plan == nil ||
		taskB.Plan.ID != "8-1" || taskB.Plan.PlanHash != planB.PlanHash || taskB.Decision != nil {
		t.Fatalf("task B state changed after approving A: %+v", taskB)
	}

	// Вторая задача возобновляется отдельно и получает свой ответ модели.
	if _, err := hB.coord.Mutate(ctx, domain.EventApprove, func(task *domain.Task) error {
		task.Decision = &domain.Decision{
			PlanID: planB.ID, PlanHash: planB.PlanHash,
			Decision: domain.DecisionApprove, Note: "approve B",
		}
		task.PendingNote = ""
		return executor.ApprovePlan(task, false)
	}); err != nil {
		t.Fatal(err)
	}
	approvalB, err := json.Marshal(DecisionPayload{
		Decision: domain.DecisionApprove, Note: "approve B",
		PlanID: planB.ID, PlanHash: planB.PlanHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine2.service.Reply(ctx, sessionB.ID, UserID, core.Reply{Payload: approvalB}); err != nil {
		t.Fatal(err)
	}
	eventsB := collectEvents(t, attachedB.Events)
	assertCompletedSession(t, eventsB)

	historyA, err := engine2.store.LoadHistory(ctx, sessionA.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	historyB, err := engine2.store.LoadHistory(ctx, sessionB.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	historyAJSON, err := json.Marshal(historyA)
	if err != nil {
		t.Fatal(err)
	}
	historyBJSON, err := json.Marshal(historyB)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(historyAJSON), "fix nginx on A") ||
		strings.Contains(string(historyAJSON), "fix nginx on B") ||
		strings.Contains(string(historyAJSON), "touch /tmp/b") {
		t.Fatalf("history A contaminated: %s", historyAJSON)
	}
	if !strings.Contains(string(historyBJSON), "fix nginx on B") ||
		strings.Contains(string(historyBJSON), "fix nginx on A") ||
		strings.Contains(string(historyBJSON), "touch /tmp/a") {
		t.Fatalf("history B contaminated: %s", historyBJSON)
	}
	if len(engine2.llm.Requests) != 2 {
		t.Fatalf("resumed llm requests = %d, want 2", len(engine2.llm.Requests))
	}
}
