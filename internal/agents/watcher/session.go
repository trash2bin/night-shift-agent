// session.go: запуск watcher-сессии ядра agentygo с отдельным промптом и тулами.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// SessionConfig вход сборки запроса watcher-сессии.
type SessionConfig struct {
	Text     string
	Language string
	Budget   core.Budget
}

// BuildStartRequest собирает запрос эфемерной watcher-сессии с отдельным системным промптом.
func BuildStartRequest(cfg SessionConfig, provider core.ToolProvider) (core.StartRequest, error) {
	if strings.TrimSpace(cfg.Text) == "" {
		return core.StartRequest{}, errors.New("watcher session: text is required")
	}
	if provider == nil {
		return core.StartRequest{}, errors.New("watcher session: tool provider is required")
	}
	if strings.TrimSpace(cfg.Budget.Model) == "" || strings.TrimSpace(cfg.Budget.Pool) == "" {
		return core.StartRequest{}, errors.New("watcher session: budget model and pool are required")
	}
	budget := cfg.Budget
	return core.StartRequest{
		FrontID:      shared.FrontID,
		UserID:       shared.UserID,
		SystemPrompt: prompts.WatcherSystem(cfg.Language),
		Text:         cfg.Text,
		Budget:       &budget,
		Ephemeral:    true,
		Options:      &core.Options{DisableAskUser: true},
		Tools:        provider,
	}, nil
}

// RunSession запускает watcher-сессию и ждёт её терминального результата.
func RunSession(
	ctx context.Context,
	service agent.Agent,
	providers *shared.Providers,
	toolbox *Toolbox,
	cfg SessionConfig,
) (core.SessionResult, error) {
	if service == nil {
		return core.SessionResult{}, errors.New("watcher session: agent service is required")
	}
	if toolbox == nil {
		return core.SessionResult{}, errors.New("watcher session: toolbox is required")
	}
	provider, err := toolbox.Provider()
	if err != nil {
		return core.SessionResult{}, fmt.Errorf("watcher session: build tool provider: %w", err)
	}
	request, err := BuildStartRequest(cfg, provider)
	if err != nil {
		return core.SessionResult{}, err
	}
	ready := make(chan struct{})
	abort := make(chan struct{})
	request.Tools = shared.NewGatedProvider(provider, ready, abort)
	session, err := service.Start(ctx, request)
	if err != nil {
		close(abort)
		return core.SessionResult{}, fmt.Errorf("watcher session: start: %w", err)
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
loop:
	for {
		select {
		case ev, ok := <-session.Events:
			if !ok {
				break loop
			}
			switch ev.Kind {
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
			return core.SessionResult{}, ctx.Err()
		}
	}
	if terminal == nil {
		return core.SessionResult{}, errors.New("watcher session: ended without result")
	}
	return *terminal, nil
}
