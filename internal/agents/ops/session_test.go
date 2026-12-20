// session_test.go: сборка ops-сессии ядра, бюджеты, ask_user и сохранение id в файл задачи.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/tools"

	agentfilestore "github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

type engineHarness struct {
	h       *testHarness
	service *agent.Service
	llm     *corellm.ScriptedClient
	store   *agentfilestore.Store
}

func textResponse(text string) corellm.Response {
	return corellm.Response{Message: core.Message{
		Role:  core.RoleAssistant,
		Parts: []core.Part{{Kind: "text", Text: text}},
	}}
}

func callsResponse(calls ...core.ToolCall) corellm.Response {
	parts := make([]core.Part, 0, len(calls))
	for i := range calls {
		call := calls[i]
		parts = append(parts, core.Part{Kind: "tool_call", ToolCall: &call})
	}
	return corellm.Response{Message: core.Message{Role: core.RoleAssistant, Parts: parts}}
}

func newEngineHarness(t *testing.T, h *testHarness, responses ...corellm.Response) *engineHarness {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(h.logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fs, err := agentfilestore.Open(agentfilestore.Config{
		Root: filepath.Join(h.dir, "engine"),
		DefaultBudget: core.Budget{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxDurationMillis: 60_000,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	scripted := &corellm.ScriptedClient{Responses: responses}
	service, err := agent.NewService(agent.Dependencies{
		LLM: scripted,
		Tools: func(core.SessionRef) tools.ToolProvider {
			return h.provider(t)
		},
		Sessions: fs, Plans: fs, SessionSink: fs, UsageSink: fs, Conversations: fs, Index: fs,
		Guard:   agent.NilGuard{},
		Meter:   meter.Noop{},
		Logger:  logger,
		Loop:    core.LoopConfig{ExtraTurns: 2, MaxToolParallelism: 2, ToolRatePerSecond: 50, ToolRateBurst: 10, ParkingTTLMillis: 876000 * 3600 * 1000, WrapUpPrompt: prompts.WrapUp()},
		Options: core.Options{DisableAskUser: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterFront(service); err != nil {
		t.Fatal(err)
	}
	return &engineHarness{h: h, service: service, llm: scripted, store: fs}
}

func (e *engineHarness) start(t *testing.T, taskID domain.TaskID, text string, disableAsk bool) (agent.Session, []core.Event) {
	t.Helper()
	task, err := e.h.repo.Get(taskID)
	if err != nil {
		t.Fatal(err)
	}
	session, err := StartSession(context.Background(), e.service, StartParams{
		TaskID:       taskID,
		Repository:   e.h.repo,
		Text:         text,
		SystemPrompt: "system prompt for " + string(taskID),
		Tools:        e.h.provider(t),
		Budget: BudgetConfig{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 3, MaxToolCalls: 5,
			MaxDuration: time.Minute, MaxCostUSD: -1,
		},
		DisableAskUser: disableAsk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.ConversationID == "" {
		t.Fatalf("session = %+v", session)
	}
	if task.ID != taskID {
		t.Fatalf("task = %+v", task)
	}
	events := collectEvents(t, session.Events)
	return session, events
}

func collectEvents(t *testing.T, events <-chan core.Event) []core.Event {
	t.Helper()
	done := make(chan []core.Event, 1)
	go func() {
		var out []core.Event
		for ev := range events {
			out = append(out, ev)
		}
		done <- out
	}()
	select {
	case out := <-done:
		return out
	case <-time.After(5 * time.Second):
		t.Fatal("session events did not close")
		return nil
	}
}

func waitEvent(t *testing.T, events <-chan core.Event, kind core.EventKind) core.Event {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("event stream closed before %q", kind)
			}
			if ev.Kind == kind {
				return ev
			}
		case <-timeout:
			t.Fatalf("timed out waiting for event %q", kind)
		}
	}
}

func TestOpsSessionAssemblyBudgetAndTools(t *testing.T) {
	h := newHarness(t)
	eh := newEngineHarness(t, h, textResponse("done"), textResponse("done again"))
	first, firstEvents := eh.start(t, "7", "fix nginx", false)
	firstState, err := eh.service.State(context.Background(), first.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if firstState.Budget.Model != "deepseek-chat" || firstState.Budget.Pool != "smart" ||
		firstState.Budget.MaxTurns != 3 || firstState.Budget.MaxToolCalls != 5 ||
		firstState.Budget.MaxDurationMillis != 60_000 || firstState.Budget.MaxCostUSD != 0 {
		t.Fatalf("state budget = %+v", firstState.Budget)
	}
	if firstState.SystemPrompt != "system prompt for 7" {
		t.Fatalf("state system prompt = %q", firstState.SystemPrompt)
	}
	if firstState.Options == nil || firstState.Options.DisableAskUser {
		t.Fatalf("state options = %+v, want request override false", firstState.Options)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.OpsSessionID != first.ID || task.OpsConversationID != first.ConversationID {
		t.Fatalf("task session ids = %q/%q, want %q/%q",
			task.OpsSessionID, task.OpsConversationID, first.ID, first.ConversationID)
	}
	if len(firstEvents) == 0 || firstEvents[len(firstEvents)-1].Kind != core.EventCompleted {
		t.Fatalf("first session events = %+v", firstEvents)
	}

	requests := eh.llm.Requests
	if len(requests) != 1 {
		t.Fatalf("llm requests = %d, want 1", len(requests))
	}
	assertToolNames(t, requests[0].Tools, 10)

	second, secondEvents := eh.start(t, "7", "fix nginx again", true)
	state, err := eh.service.State(context.Background(), second.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Options == nil || !state.Options.DisableAskUser {
		t.Fatalf("second options = %+v, want DisableAskUser true", state.Options)
	}
	assertToolNames(t, eh.llm.Requests[1].Tools, 9)
	if len(secondEvents) == 0 || secondEvents[len(secondEvents)-1].Kind != core.EventCompleted {
		t.Fatalf("second session events = %+v", secondEvents)
	}
}

func assertToolNames(t *testing.T, defs []core.ToolDef, want int) {
	t.Helper()
	if len(defs) != want {
		names := make([]string, 0, len(defs))
		for _, def := range defs {
			names = append(names, def.Name)
		}
		t.Fatalf("tool defs = %d %v, want %d", len(defs), names, want)
	}
	names := map[string]bool{}
	for _, def := range defs {
		names[def.Name] = true
	}
	for _, name := range []string{"bash", "start_plan", "add_actions", "finish_plan", "execute_plan_action", "run_script", "remember"} {
		if !names[name] {
			t.Errorf("missing tool %q in %v", name, names)
		}
	}
	if want == 8 && !names["ask_user"] {
		t.Errorf("ask_user missing in eight-tool set: %v", names)
	}
	if want == 7 && names["ask_user"] {
		t.Errorf("ask_user present in disabled set: %v", names)
	}
}

func TestBuildBudgetMappingAndErrors(t *testing.T) {
	budget, err := BuildBudget(BudgetConfig{
		Model: "deepseek-chat", Pool: "smart", MaxTurns: -1, MaxToolCalls: -1,
		MaxDuration: 30 * time.Minute, MaxCostUSD: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if budget.MaxTurns != math.MaxInt32 || budget.MaxToolCalls != math.MaxInt32 ||
		budget.MaxCostUSD != 0 || budget.MaxDurationMillis != 1_800_000 || budget.Model != "deepseek-chat" || budget.Pool != "smart" {
		t.Fatalf("budget = %+v", budget)
	}
	if _, err := BuildBudget(BudgetConfig{Model: "", Pool: "smart", MaxTurns: 1, MaxToolCalls: 1, MaxDuration: time.Second}); err == nil || !strings.Contains(err.Error(), `"model"`) {
		t.Fatalf("empty model error = %v", err)
	}
	if _, err := BuildBudget(BudgetConfig{Model: "m", Pool: "", MaxTurns: 1, MaxToolCalls: 1, MaxDuration: time.Second}); err == nil || !strings.Contains(err.Error(), `"pool"`) {
		t.Fatalf("empty pool error = %v", err)
	}
	if _, err := BuildBudget(BudgetConfig{Model: "m", Pool: "p", MaxTurns: 0, MaxToolCalls: 1, MaxDuration: time.Second}); err == nil {
		t.Fatal("zero turns accepted")
	}
	if _, err := BuildBudget(BudgetConfig{Model: "m", Pool: "p", MaxTurns: 1, MaxToolCalls: 1, MaxDuration: 500 * time.Microsecond}); err == nil {
		t.Fatal("sub-millisecond duration accepted")
	}
	request, err := BuildStartRequest(SessionConfig{
		Text: "do it", SystemPrompt: "prompt", DisableAskUser: true,
		Budget: BudgetConfig{Model: "m", Pool: "p", MaxTurns: -1, MaxToolCalls: -1, MaxDuration: time.Minute, MaxCostUSD: 2.5},
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.FrontID != FrontID || request.UserID != UserID || request.ConversationID != "" ||
		request.Text != "do it" || request.SystemPrompt != "prompt" ||
		request.Options == nil || !request.Options.DisableAskUser ||
		request.Budget == nil || request.Budget.MaxCostUSD != 2.5 || request.Budget.MaxTurns != math.MaxInt32 {
		t.Fatalf("start request = %+v", request)
	}
}

func TestAskUserFreeTextReplyMapping(t *testing.T) {
	h := newHarness(t)
	call := core.ToolCall{
		ID: "call-1", Name: "ask_user",
		Arguments: json.RawMessage(`{"title":"Port","free_text":[{"id":"q1","title":"Which port?","required":true}]}`),
	}
	eh := newEngineHarness(t, h, callsResponse(call), textResponse("configured"))
	session, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "fix nginx", SystemPrompt: "ops prompt",
		Tools:  h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	interaction := waitEvent(t, session.Events, core.EventInteraction)
	if interaction.Interaction == nil || interaction.Interaction.Kind != core.InteractionKindQuestion ||
		len(interaction.Interaction.FreeText) != 1 || interaction.Interaction.FreeText[0].ID != "q1" {
		t.Fatalf("interaction = %+v", interaction.Interaction)
	}
	state, err := eh.service.State(context.Background(), session.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if state.PendingInput == nil || state.PendingInput.Kind != core.InteractionKindQuestion {
		t.Fatalf("pending input = %+v", state.PendingInput)
	}
	if err := eh.service.Reply(context.Background(), session.ID, UserID, core.Reply{Text: "8080"}); err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, session.Events)
	if len(events) == 0 || events[len(events)-1].Kind != core.EventCompleted {
		t.Fatalf("events after reply = %+v", events)
	}
	if len(eh.llm.Requests) != 2 {
		t.Fatalf("llm requests = %d, want 2", len(eh.llm.Requests))
	}
	history, err := eh.store.LoadHistory(context.Background(), session.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range history {
		for _, part := range msg.Parts {
			if part.ToolResult != nil && strings.Contains(string(part.ToolResult.Output), "8080") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("history has no ask_user tool result with answer: %+v", history)
	}
}

func TestCoreSessionRejectsForeignUserAndTaskUnchanged(t *testing.T) {
	h := newHarness(t)
	call := core.ToolCall{
		ID: "call-owned", Name: "ask_user",
		Arguments: json.RawMessage(`{"title":"Port","free_text":[{"id":"q1","title":"Which port?","required":true}]}`),
	}
	eh := newEngineHarness(t, h, callsResponse(call), textResponse("configured"))
	session, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "fix nginx", SystemPrompt: "ops prompt",
		Tools:  h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, session.Events, core.EventInteraction)
	before, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	const foreign = "stranger"
	if err := eh.service.Reply(context.Background(), session.ID, foreign, core.Reply{Text: "8080"}); !errors.Is(err, core.ErrSessionOwned) {
		t.Fatalf("foreign reply = %v, want ErrSessionOwned", err)
	}
	if _, err := eh.service.Attach(context.Background(), session.ID, foreign); !errors.Is(err, core.ErrSessionOwned) {
		t.Fatalf("foreign attach = %v, want ErrSessionOwned", err)
	}
	if _, err := eh.service.State(context.Background(), session.ID, foreign); !errors.Is(err, core.ErrSessionOwned) {
		t.Fatalf("foreign state = %v, want ErrSessionOwned", err)
	}
	if err := eh.service.Stop(context.Background(), session.ID, foreign); !errors.Is(err, core.ErrSessionOwned) {
		t.Fatalf("foreign stop = %v, want ErrSessionOwned", err)
	}
	after, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	afterJSON, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterJSON) != string(beforeJSON) {
		t.Fatalf("task changed after foreign calls: before=%s after=%s", beforeJSON, afterJSON)
	}
	_ = eh.service.Stop(context.Background(), session.ID, UserID)
}

func TestAskUserChoiceRequiresAnswers(t *testing.T) {
	h := newHarness(t)
	call := core.ToolCall{
		ID: "call-2", Name: "ask_user",
		Arguments: json.RawMessage(`{"title":"Choose","choices":[{"id":"c1","title":"Color?","options":[{"id":"red","label":"Red"}],"required":true}]}`),
	}
	eh := newEngineHarness(t, h, callsResponse(call), textResponse("done"))
	session, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "choose color", SystemPrompt: "ops prompt",
		Tools:  h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, session.Events, core.EventInteraction)
	if err := eh.service.Reply(context.Background(), session.ID, UserID, core.Reply{Text: "red"}); err == nil || !errors.Is(err, core.ErrInvalidReply) {
		t.Fatalf("text reply on choice = %v, want ErrInvalidReply", err)
	}
	state, err := eh.service.State(context.Background(), session.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if state.PendingInput == nil || len(state.PendingInput.Choices) != 1 {
		t.Fatalf("session lost pending choice: %+v", state.PendingInput)
	}
	answer := core.Reply{Answers: []core.Answer{{QuestionID: state.PendingInput.Choices[0].ID, Values: []string{"red"}}}}
	if err := eh.service.Reply(context.Background(), session.ID, UserID, answer); err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, session.Events)
	if len(events) == 0 || events[len(events)-1].Kind != core.EventCompleted {
		t.Fatalf("events after answers reply = %+v", events)
	}
}

func TestLoadSystemPromptNoMemory(t *testing.T) {
	prompt := LoadSystemPrompt(nil, "target", 10, false, slog.Default())
	if strings.TrimSpace(prompt) == "" {
		t.Fatal("empty system prompt")
	}
}

func TestStartSessionWithUnlimitedBudgetAndEmptyModelError(t *testing.T) {
	h := newHarness(t)
	eh := newEngineHarness(t, h, textResponse("done"))
	session, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "work", SystemPrompt: "ops",
		Tools: h.provider(t),
		Budget: BudgetConfig{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: -1, MaxToolCalls: -1,
			MaxDuration: time.Minute, MaxCostUSD: -1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = collectEvents(t, session.Events)
	state, err := eh.service.State(context.Background(), session.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Budget.MaxTurns != math.MaxInt32 || state.Budget.MaxToolCalls != math.MaxInt32 || state.Budget.MaxCostUSD != 0 {
		t.Fatalf("unlimited budget state = %+v", state.Budget)
	}
	_, err = StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "work", SystemPrompt: "ops",
		Tools:  h.provider(t),
		Budget: BudgetConfig{Model: "", Pool: "smart", MaxTurns: 1, MaxToolCalls: 1, MaxDuration: time.Minute},
	})
	if err == nil || !strings.Contains(err.Error(), `"model"`) {
		t.Fatalf("empty model start error = %v", err)
	}
}

func TestDraftToolsAndApprovalReplyInSession(t *testing.T) {
	h := newHarness(t)
	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"touch marker"}`)}
	add := core.ToolCall{ID: "c2", Name: "add_actions", Arguments: json.RawMessage(`{"actions":[{"kind":"command","command":{"argv":["touch","/tmp/x"]}}]}`)}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"touch marker"}`)}
	eh := newEngineHarness(t, h, callsResponse(start, add, finish), textResponse("approved and done"))
	session, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "touch marker", SystemPrompt: "ops",
		Tools:  h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxToolCalls: 20, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	interaction := waitEvent(t, session.Events, core.EventInteraction)
	if interaction.Interaction == nil || interaction.Interaction.Kind != "approval" {
		t.Fatalf("interaction = %+v", interaction.Interaction)
	}
	var plan domain.Plan
	if err := json.Unmarshal(interaction.Interaction.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.ID != "7-1" || len(plan.Actions) != 1 {
		t.Fatalf("parked plan = %+v", plan)
	}
	decision, err := json.Marshal(DecisionPayload{
		Decision: domain.DecisionApprove, Note: "looks good", PlanID: plan.ID, PlanHash: plan.PlanHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eh.service.Reply(context.Background(), session.ID, UserID, core.Reply{Payload: decision}); err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, session.Events)
	if len(events) == 0 || events[len(events)-1].Kind != core.EventCompleted {
		t.Fatalf("events after approval = %+v", events)
	}
	task, err := h.repo.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if task.Draft != nil || task.Plan == nil || task.Plan.ID != "7-1" || task.PlansCount != 1 {
		t.Fatalf("task after approval = %+v", task)
	}
	if task.OpsSessionID != session.ID || task.OpsConversationID != session.ConversationID {
		t.Fatalf("task session ids were lost: %+v", task)
	}
	history, err := eh.store.LoadHistory(context.Background(), session.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range history {
		for _, part := range msg.Parts {
			if part.ToolResult != nil && part.ToolResult.Name == "finish_plan" &&
				strings.Contains(string(part.ToolResult.Output), `"decision":"approve"`) &&
				strings.Contains(string(part.ToolResult.Output), `"plan_id":"7-1"`) {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("finish_plan tool result does not carry the decision: %+v", history)
	}
}

func TestStartSessionRegistersProviderAndContinuesConversation(t *testing.T) {
	h := newHarness(t)
	eh := newEngineHarness(t, h, textResponse("first"), textResponse("second"))
	providers := NewProviders()
	first, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Providers: providers,
		Text: "first turn", SystemPrompt: "ops", Tools: h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = collectEvents(t, first.Events)
	if providers.Lookup(core.SessionRef{SessionID: first.ID}) == nil ||
		providers.Lookup(core.SessionRef{ConversationID: first.ConversationID}) == nil {
		t.Fatal("provider was not registered by session and conversation")
	}
	second, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Providers: providers,
		ConversationID: first.ConversationID,
		Text:           "second turn", SystemPrompt: "ops", Tools: h.provider(t),
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDuration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = collectEvents(t, second.Events)
	if second.ConversationID != first.ConversationID {
		t.Fatalf("continuation conversation = %q, want %q", second.ConversationID, first.ConversationID)
	}
	if _, err := StartSession(context.Background(), eh.service, StartParams{
		TaskID: "7", Repository: h.repo, Text: "x", SystemPrompt: "ops",
		Budget: BudgetConfig{Model: "deepseek-chat", Pool: "smart", MaxTurns: 1, MaxToolCalls: 1, MaxDuration: time.Minute},
	}); err == nil {
		t.Fatal("StartSession without tools accepted")
	}
}
