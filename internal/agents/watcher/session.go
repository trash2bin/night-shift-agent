// session.go: запуск watcher-сессии ядра agentygo с отдельным промптом, диалогом и тулами.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
)

// SessionConfig вход сборки запроса watcher-сессии или сжатия диалога.
type SessionConfig struct {
	Text           string
	SystemPrompt   string
	ConversationID string
	Ephemeral      bool
	Budget         core.Budget
}

// RunOutcome результат сессии, её идентификаторы и транскрипт для архива прогонов.
type RunOutcome struct {
	Result         core.SessionResult
	SessionID      string
	ConversationID string
	Messages       []RunMessage
}

// BuildStartRequest собирает запрос watcher-сессии с отдельным системным промптом.
func BuildStartRequest(cfg SessionConfig, provider core.ToolProvider) (core.StartRequest, error) {
	if strings.TrimSpace(cfg.Text) == "" {
		return core.StartRequest{}, errors.New("watcher session: text is required")
	}
	if strings.TrimSpace(cfg.SystemPrompt) == "" {
		return core.StartRequest{}, errors.New("watcher session: system prompt is required")
	}
	if provider == nil {
		return core.StartRequest{}, errors.New("watcher session: tool provider is required")
	}
	if strings.TrimSpace(cfg.Budget.Model) == "" || strings.TrimSpace(cfg.Budget.Pool) == "" {
		return core.StartRequest{}, errors.New("watcher session: budget model and pool are required")
	}
	if cfg.Ephemeral && cfg.ConversationID != "" {
		return core.StartRequest{}, errors.New("watcher session: ephemeral session cannot continue a conversation")
	}
	budget := cfg.Budget
	return core.StartRequest{
		FrontID:        shared.FrontID,
		UserID:         shared.UserID,
		ConversationID: cfg.ConversationID,
		SystemPrompt:   cfg.SystemPrompt,
		Text:           cfg.Text,
		Budget:         &budget,
		Ephemeral:      cfg.Ephemeral,
		Options:        &core.Options{DisableAskUser: true},
		Tools:          provider,
	}, nil
}

// RunSession запускает watcher-сессию и ждёт её терминального результата.
func RunSession(
	ctx context.Context,
	service agent.Agent,
	providers *shared.Providers,
	toolbox *Toolbox,
	cfg SessionConfig,
) (RunOutcome, error) {
	if service == nil {
		return RunOutcome{}, errors.New("watcher session: agent service is required")
	}
	if toolbox == nil {
		return RunOutcome{}, errors.New("watcher session: toolbox is required")
	}
	provider, err := toolbox.Provider()
	if err != nil {
		return RunOutcome{}, fmt.Errorf("watcher session: build tool provider: %w", err)
	}
	request, err := BuildStartRequest(cfg, provider)
	if err != nil {
		return RunOutcome{}, err
	}
	ready := make(chan struct{})
	abort := make(chan struct{})
	request.Tools = shared.NewGatedProvider(provider, ready, abort)
	messages := []RunMessage{{Role: "user", Parts: []RunPart{{Kind: "text", Text: cfg.Text}}}}
	session, err := service.Start(ctx, request)
	if err != nil {
		close(abort)
		return RunOutcome{Messages: messages}, fmt.Errorf("watcher session: start: %w", err)
	}
	ref := core.SessionRef{
		SessionID: session.ID, UserID: shared.UserID, ConversationID: session.ConversationID,
	}
	if providers != nil {
		providers.Register(ref, provider)
		defer providers.Unregister(ref)
	}
	close(ready)

	var terminal *core.SessionResult
	var textBuf strings.Builder
	finalText := ""
	flushText := func() {
		if strings.TrimSpace(textBuf.String()) == "" {
			textBuf.Reset()
			return
		}
		messages = append(messages, RunMessage{
			Role: "assistant", Parts: []RunPart{{Kind: "text", Text: textBuf.String()}},
		})
		textBuf.Reset()
	}
loop:
	for {
		select {
		case ev, ok := <-session.Events:
			if !ok {
				break loop
			}
			switch ev.Kind {
			case core.EventText:
				textBuf.WriteString(ev.Text)
			case core.EventToolStarted:
				flushText()
				messages = append(messages, RunMessage{
					Role: "assistant",
					Parts: []RunPart{{
						Kind: "tool_call", ToolName: ev.ToolName, ToolCallID: ev.ToolCallID,
					}},
				})
			case core.EventToolFinished:
				part := RunPart{
					Kind: "tool_result", ToolName: ev.ToolName, ToolCallID: ev.ToolCallID, Error: ev.Error,
				}
				if len(ev.Output) > 0 {
					part.Output = string(ev.Output)
				}
				messages = append(messages, RunMessage{Role: "tool", Parts: []RunPart{part}})
			case core.EventFinalText:
				finalText = ev.Text
			case core.EventCompleted, core.EventFailed:
				if ev.Result != nil {
					copied := *ev.Result
					terminal = &copied
				}
			case core.EventCancelled, core.EventSuperseded, core.EventExpired:
				terminal = &core.SessionResult{Status: core.StatusCancelled, Error: ev.Error}
			}
		case <-ctx.Done():
			_ = service.Stop(context.Background(), session.ID, shared.UserID)
			return RunOutcome{
				SessionID: session.ID, ConversationID: session.ConversationID, Messages: messages,
			}, ctx.Err()
		}
	}
	streamed := textBuf.String()
	flushText()
	if strings.TrimSpace(finalText) != "" && strings.TrimSpace(streamed) != strings.TrimSpace(finalText) {
		messages = append(messages, RunMessage{
			Role: "assistant", Parts: []RunPart{{Kind: "text", Text: finalText}},
		})
	}
	allCalls := make([]ToolCallRecord, 0)
	for _, call := range toolbox.Calls() {
		allCalls = append(allCalls, call)
	}
	sort.Slice(allCalls, func(i, j int) bool { return allCalls[i].Order < allCalls[j].Order })
	used := make([]bool, len(allCalls))
	byEventCall := map[string]int{}
	findCall := func(name string) int {
		for i, call := range allCalls {
			if !used[i] && call.Name == name {
				used[i] = true
				return i
			}
		}
		return -1
	}
	for i := range messages {
		for j := range messages[i].Parts {
			part := &messages[i].Parts[j]
			switch part.Kind {
			case "tool_call":
				index := findCall(part.ToolName)
				if index < 0 {
					continue
				}
				call := allCalls[index]
				if part.ToolCallID != "" {
					byEventCall[part.ToolCallID] = index
				}
				part.Arguments = call.Arguments
				if part.ToolName == "" {
					part.ToolName = call.Name
				}
			case "tool_result":
				index, exists := byEventCall[part.ToolCallID]
				if !exists {
					index = findCall(part.ToolName)
					if index >= 0 && part.ToolCallID != "" {
						byEventCall[part.ToolCallID] = index
					}
				}
				if index < 0 {
					continue
				}
				call := allCalls[index]
				if part.Output == "" && call.Output != "" {
					part.Output = call.Output
				}
				if part.Error == "" && call.Error != "" {
					part.Error = call.Error
				}
				if part.ToolName == "" {
					part.ToolName = call.Name
				}
			}
		}
	}
	for i, call := range allCalls {
		if used[i] {
			continue
		}
		messages = append(messages,
			RunMessage{Role: "assistant", Parts: []RunPart{{
				Kind: "tool_call", ToolName: call.Name, ToolCallID: call.CallID,
				Arguments: call.Arguments,
			}}},
			RunMessage{Role: "tool", Parts: []RunPart{{
				Kind: "tool_result", ToolName: call.Name, ToolCallID: call.CallID,
				Output: call.Output, Error: call.Error,
			}}},
		)
	}
	outcome := RunOutcome{
		SessionID: session.ID, ConversationID: session.ConversationID, Messages: messages,
	}
	if terminal == nil {
		return outcome, errors.New("watcher session: ended without result")
	}
	outcome.Result = *terminal
	return outcome, nil
}
