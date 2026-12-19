// session.go: сборка и запуск verify-сессии ядра в собственном диалоге без ask_user.
package verify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

const (
	// FrontID зарегистрированный фронт ядра для ops и verify.
	FrontID = shared.FrontID
	// UserID единственный владелец сессий ядра.
	UserID = shared.UserID
)

// вход сборки core.StartRequest verify-сессии.
type SessionConfig struct {
	ConversationID string
	Text           string
	Language       string
	Tools          core.ToolProvider
	Budget         core.Budget
}

// BuildStartRequest собирает запрос старта verify-сессии с отдельным промптом и DisableAskUser.
func BuildStartRequest(cfg SessionConfig) (core.StartRequest, error) {
	if strings.TrimSpace(cfg.Text) == "" {
		return core.StartRequest{}, errors.New("verify session: text is required")
	}
	if cfg.Tools == nil {
		return core.StartRequest{}, errors.New("verify session: tool provider is required")
	}
	if strings.TrimSpace(cfg.Budget.Model) == "" || strings.TrimSpace(cfg.Budget.Pool) == "" {
		return core.StartRequest{}, errors.New("verify session: budget model and pool are required")
	}
	budget := cfg.Budget
	return core.StartRequest{
		FrontID:        FrontID,
		UserID:         UserID,
		ConversationID: cfg.ConversationID,
		SystemPrompt:   prompts.VerifySystem(cfg.Language),
		Text:           cfg.Text,
		Budget:         &budget,
		Options:        &core.Options{DisableAskUser: true},
		Tools:          cfg.Tools,
	}, nil
}

// BuildRestartRequest собирает Start в том же диалоге с текстом перезапуска из prompts.
func BuildRestartRequest(cfg SessionConfig, reason string) (core.StartRequest, error) {
	cfg.Text = prompts.VerifyRestart(reason)
	return BuildStartRequest(cfg)
}

// StartParams параметры запуска verify-сессии задачи.
type StartParams struct {
	TaskID         domain.TaskID
	Repository     SessionIDWriter
	Providers      *Providers
	ConversationID string
	Text           string
	Language       string
	Tools          *Toolbox
	Budget         core.Budget
}

// StartSession стартует verify-сессию, регистрирует провайдер и сохраняет id в файл задачи.
func StartSession(ctx context.Context, service agent.Agent, params StartParams) (agent.Session, error) {
	if params.TaskID == "" || params.Repository == nil {
		return agent.Session{}, errors.New("verify session: task id and repository are required")
	}
	if params.Tools == nil {
		return agent.Session{}, errors.New("verify session: toolbox is required")
	}
	params.Tools.BeginSession()
	provider, err := params.Tools.Provider()
	if err != nil {
		return agent.Session{}, fmt.Errorf("verify session: build tool provider: %w", err)
	}
	request, err := BuildStartRequest(SessionConfig{
		ConversationID: params.ConversationID, Text: params.Text,
		Language: params.Language, Tools: provider, Budget: params.Budget,
	})
	if err != nil {
		return agent.Session{}, err
	}
	ready := make(chan struct{})
	abort := make(chan struct{})
	request.Tools = shared.NewGatedProvider(provider, ready, abort)
	session, err := service.Start(ctx, request)
	if err != nil {
		close(abort)
		return agent.Session{}, fmt.Errorf("verify session: start: %w", err)
	}
	ref := core.SessionRef{SessionID: session.ID, UserID: UserID, ConversationID: session.ConversationID}
	if params.Providers != nil {
		params.Providers.Register(ref, provider)
	}
	if _, saveErr := params.Repository.SaveVerifySessionIDs(
		ctx,
		params.TaskID,
		session.ID,
		session.ConversationID); saveErr != nil {

		_ = service.Stop(context.Background(), session.ID, UserID)
		if params.Providers != nil {
			params.Providers.Unregister(ref)
		}
		close(abort)
		return agent.Session{}, saveErr
	}
	close(ready)
	return session, nil
}

// StartNewRound запускает новый раунд проверки в новом диалоге, без истории прошлых раундов.
func StartNewRound(ctx context.Context, service agent.Agent, params StartParams) (agent.Session, error) {
	params.ConversationID = ""
	return StartSession(ctx, service, params)
}

// RestartRound продолжает прерванный раунд в том же диалоге с текстом перезапуска.
func RestartRound(ctx context.Context, service agent.Agent, params StartParams, reason string) (agent.Session, error) {
	if strings.TrimSpace(params.ConversationID) == "" {
		return agent.Session{}, errors.New("verify session: restart requires conversation id")
	}
	params.Text = prompts.VerifyRestart(reason)
	return StartSession(ctx, service, params)
}

// SessionIDWriter сохраняет id verify-сессии и диалога через владельца состояния задачи.
type SessionIDWriter interface {
	SaveVerifySessionIDs(
		ctx context.Context,
		taskID domain.TaskID,
		sessionID,
		conversationID string) (domain.Task, error)
}
