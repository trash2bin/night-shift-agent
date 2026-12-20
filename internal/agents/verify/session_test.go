// session_test.go: сборка verify-сессии, промпт, DisableAskUser, набор тулов и вердикт.
package verify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	agentfilestore "github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

func TestBuildStartRequestVerifyPromptAndNoAskUser(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	req, err := BuildStartRequest(SessionConfig{
		ConversationID: "verify-conv", Text: "input",
		Tools:  h.provider(t),
		Budget: core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxDurationMillis: 60_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if req.FrontID != "agent" || req.UserID != "duty" || req.ConversationID != "verify-conv" ||
		req.SystemPrompt != prompts.VerifySystem() || req.Options == nil || !req.Options.DisableAskUser {
		t.Fatalf("request = %+v", req)
	}
	restart, err := BuildRestartRequest(SessionConfig{
		ConversationID: "verify-conv", Text: "ignored",
		Tools:  h.provider(t),
		Budget: core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxDurationMillis: 60_000},
	}, "llm_error")
	if err != nil {
		t.Fatal(err)
	}
	if restart.ConversationID != "verify-conv" || restart.Text != prompts.VerifyRestart("llm_error") {
		t.Fatalf("restart request = %+v", restart)
	}
}

func TestVerifySessionUsesOwnConversationAndSavesIDs(t *testing.T) {
	task := sampleVerifyTask()
	task.OpsConversationID = "ops-conversation"
	h := newVerifyHarness(t, task)
	cb := &core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""}`),
	}
	scripted := &corellm.ScriptedClient{Responses: []corellm.Response{
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "tool_call", ToolCall: cb}}}},
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: "verified"}}}},
	}}
	fs, err := agentfilestore.Open(agentfilestore.Config{
		Root: filepath.Join(h.dir, "engine"),
		DefaultBudget: core.Budget{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxDurationMillis: 60_000,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := h.provider(t)
	service, err := agent.NewService(agent.Dependencies{
		LLM: scripted,
		Tools: func(core.SessionRef) tools.ToolProvider {
			return provider
		},
		Sessions: fs, Plans: fs, SessionSink: fs, UsageSink: fs, Conversations: fs, Index: fs,
		Guard:  agent.NilGuard{},
		Meter:  meter.Noop{},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Loop: core.LoopConfig{
			ExtraTurns: 2, MaxToolParallelism: 2, ToolRatePerSecond: 50, ToolRateBurst: 10,
			ParkingTTLMillis: 876000 * 3600 * 1000, WrapUpPrompt: prompts.WrapUp(),
		},
		Options: core.Options{DisableAskUser: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterFront("agent"); err != nil {
		t.Fatal(err)
	}
	input, err := BuildInput(task)
	if err != nil {
		t.Fatal(err)
	}
	session, err := StartSession(context.Background(), service, StartParams{
		TaskID: task.ID, Repository: h.repo, Providers: NewProviders(),
		ConversationID: "", Text: input, Tools: h.toolbox,
		Budget: core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDurationMillis: 60_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := collectVerifyEvents(t, session.Events)
	if session.ID == "" || session.ConversationID == "" || session.ConversationID == "ops-conversation" {
		t.Fatalf("session = %+v", session)
	}
	saved, err := h.repo.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.VerifySessionID != session.ID || saved.VerifyConversationID != session.ConversationID ||
		saved.OpsConversationID != "ops-conversation" {
		t.Fatalf("saved task = %+v", saved)
	}
	verdict, ok := h.toolbox.Verdict()
	if !ok || !verdict.OK || len(verdict.Checks) != 1 || verdict.Checks[0].Name != "nginx active" {
		t.Fatalf("verdict = %+v ok=%v", verdict, ok)
	}
	if len(scripted.Requests) < 1 {
		t.Fatal("no LLM requests recorded")
	}
	first := scripted.Requests[0]
	if first.SystemPrompt != prompts.VerifySystem() || first.ConversationID == "ops-conversation" {
		t.Fatalf("first request = %+v", first)
	}
	var names []string
	for _, def := range first.Tools {
		names = append(names, def.Name)
	}
	if len(names) != 5 {
		t.Fatalf("verify tools = %v", names)
	}
	for _, name := range names {
		if name == "ask_user" || name == "start_plan" || name == "remember" {
			t.Fatalf("forbidden verify tool %q in %v", name, names)
		}
	}
	state, err := service.State(context.Background(), session.ID, UserID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Options == nil || !state.Options.DisableAskUser {
		t.Fatalf("session options = %+v", state.Options)
	}
	if len(events) == 0 || events[len(events)-1].Kind != core.EventCompleted {
		t.Fatalf("events = %+v", events)
	}
}

func collectVerifyEvents(t *testing.T, events <-chan core.Event) []core.Event {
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
		t.Fatal("verify session events did not close")
		return nil
	}
}

func TestStartNewRoundUsesFreshConversationAndRestartRequiresConversation(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	agent := &startCaptureAgent{}
	params := StartParams{
		TaskID: "7", Repository: h.repo, Providers: NewProviders(),
		ConversationID: "old-verify-conversation", Text: "new round input", Tools: h.toolbox,
		Budget: core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxDurationMillis: 60_000},
	}
	if _, err := RestartRound(context.Background(), agent, StartParams{
		TaskID: "7", Repository: h.repo, Tools: h.toolbox,
		Budget: params.Budget,
	}, "llm_error"); err == nil {
		t.Fatal("restart without conversation accepted")
	}
	session, err := StartNewRound(context.Background(), agent, params)
	if err != nil {
		t.Fatal(err)
	}
	if len(agent.requests) != 1 || agent.requests[0].ConversationID != "" ||
		session.ConversationID == "old-verify-conversation" {
		t.Fatalf("new round request = %+v session = %+v", agent.requests, session)
	}
	params.ConversationID = session.ConversationID
	if _, err := RestartRound(context.Background(), agent, params, "ssh_error"); err != nil {
		t.Fatal(err)
	}
	if len(agent.requests) != 2 || agent.requests[1].ConversationID != session.ConversationID ||
		agent.requests[1].Text != prompts.VerifyRestart("ssh_error") {
		t.Fatalf("restart request = %+v", agent.requests)
	}
}
