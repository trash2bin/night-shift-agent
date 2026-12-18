// restart_test.go: перезапуск verify-сессии в том же диалоге после llm_error и usage обеих сессий.
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	agentfilestore "github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type scriptedStreamClient struct {
	mu        sync.Mutex
	responses []corellm.Response
	failAt    map[int]error
	requests  []corellm.Request
	position  int
}

func (c *scriptedStreamClient) Stream(ctx context.Context, request corellm.Request, _ func(corellm.StreamEvent) error) (corellm.Response, error) {
	if err := ctx.Err(); err != nil {
		return corellm.Response{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := c.position
	c.position++
	c.requests = append(c.requests, request)
	if err := c.failAt[idx]; err != nil {
		return corellm.Response{}, err
	}
	if idx >= len(c.responses) {
		return corellm.Response{}, errors.New("no scripted response")
	}
	return c.responses[idx], nil
}

func TestVerifyRestartInSameConversationAfterLLMError(t *testing.T) {
	task := sampleVerifyTask()
	task.OpsConversationID = "ops-conversation"
	h := newVerifyHarness(t, task, shellEntry("systemctl status nginx", target.Result{
		ExitCode: 0, Stdout: []byte("active"),
	}))
	fs, err := agentfilestore.Open(agentfilestore.Config{
		Root: filepath.Join(h.dir, "engine"),
		DefaultBudget: core.Budget{
			Model: "deepseek-chat", Pool: "smart", MaxTurns: 10, MaxDurationMillis: 60_000,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	readCall := &core.ToolCall{
		ID: "c1", Name: "bash", Arguments: json.RawMessage(`{"command":"systemctl status nginx"}`),
	}
	verdictCall := &core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: json.RawMessage(`{"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""}`),
	}
	client := &scriptedStreamClient{
		responses: []corellm.Response{
			{
				Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{
					{Kind: "tool_call", ToolCall: readCall},
				}},
				Usage: core.Usage{InputTokens: 10, OutputTokens: 2, CostUSD: 0.01},
			},
			{
				Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{
					{Kind: "tool_call", ToolCall: verdictCall},
				}},
				Usage: core.Usage{InputTokens: 20, OutputTokens: 3, CostUSD: 0.02},
			},
			{
				Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{
					{Kind: "tool_call", ToolCall: verdictCall},
				}},
				Usage: core.Usage{InputTokens: 20, OutputTokens: 3, CostUSD: 0.02},
			},
			{
				Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{
					{Kind: "text", Text: "verified"},
				}},
				Usage: core.Usage{InputTokens: 5, OutputTokens: 1, CostUSD: 0.005},
			},
		},
		failAt: map[int]error{1: errors.New("provider down")},
	}
	provider := h.provider(t)
	service, err := agent.NewService(agent.Dependencies{
		LLM: client,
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
	budget := core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 5, MaxToolCalls: 10, MaxDurationMillis: 60_000}
	input, err := BuildInput(task)
	if err != nil {
		t.Fatal(err)
	}
	first, err := StartSession(context.Background(), service, StartParams{
		TaskID: task.ID, Repository: h.repo, Text: input, Tools: h.toolbox, Budget: budget,
		ConversationID: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	events := collectVerifyEvents(t, first.Events)
	var failed *core.SessionResult
	for _, ev := range events {
		if ev.Kind == core.EventFailed && ev.Result != nil {
			failed = ev.Result
		}
	}
	if failed == nil || failed.Reason != core.StopReasonLLMError {
		t.Fatalf("first session events = %+v", events)
	}
	if failed.InputTokens <= 0 || failed.CostUSD <= 0 {
		t.Fatalf("first session usage missing in result: %+v", failed)
	}

	restartReq, err := BuildRestartRequest(SessionConfig{
		ConversationID: first.ConversationID, Tools: provider, Budget: budget,
	}, string(domain.FailureLLMError))
	if err != nil {
		t.Fatal(err)
	}
	if restartReq.ConversationID != first.ConversationID || restartReq.Text != prompts.VerifyRestart("llm_error") {
		t.Fatalf("restart request = %+v", restartReq)
	}
	second, err := StartSession(context.Background(), service, StartParams{
		TaskID: task.ID, Repository: h.repo, Providers: NewProviders(),
		ConversationID: first.ConversationID, Text: prompts.VerifyRestart("llm_error"),
		Tools: h.toolbox, Budget: budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	events = collectVerifyEvents(t, second.Events)
	if second.ID == first.ID || second.ConversationID != first.ConversationID {
		t.Fatalf("restart session = %+v first=%+v", second, first)
	}
	var completed *core.SessionResult
	for _, ev := range events {
		if ev.Kind == core.EventCompleted && ev.Result != nil && ev.Result.Status == core.StatusSucceeded {
			completed = ev.Result
		}
	}
	if completed == nil || completed.InputTokens <= 0 || completed.CostUSD <= 0 {
		t.Fatalf("restart events = %+v", events)
	}
	if verdict, ok := h.toolbox.Verdict(); !ok || !verdict.OK {
		t.Fatalf("restarted verdict = %+v ok=%v", verdict, ok)
	}
	history, err := fs.LoadHistory(context.Background(), first.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]bool{}
	results := map[string]bool{}
	for _, msg := range history {
		for _, part := range msg.Parts {
			if part.ToolCall != nil {
				calls[part.ToolCall.ID] = true
			}
			if part.ToolResult != nil {
				results[part.ToolResult.CallID] = true
			}
		}
	}
	for id := range calls {
		if !results[id] {
			t.Fatalf("dangling tool call %q left in history: %+v", id, history)
		}
	}
	var sawRestartText bool
	for _, msg := range history {
		for _, part := range msg.Parts {
			if strings.Contains(part.Text, prompts.VerifyRestart("llm_error")) {
				sawRestartText = true
			}
		}
	}
	if !sawRestartText {
		t.Fatalf("restart text missing in conversation history")
	}
	saved, err := h.repo.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.VerifySessionID != second.ID || saved.VerifyConversationID != first.ConversationID {
		t.Fatalf("saved task = %+v", saved)
	}
}
