// session.go: сборка ops-сессии ядра: промпт с памятью, бюджет, опции, старт и id в файле задачи.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

const (
	// FrontID: зарегистрированный фронт ядра для ops и verify.
	FrontID = "agent"
	// UserID: единственный владелец сессий ядра.
	UserID = "duty"
)

// параметры бюджета сессии ядра из конфига сервиса.
type BudgetConfig struct {
	Model        string
	Pool         string
	MaxTurns     int
	MaxToolCalls int
	MaxDuration  time.Duration
	MaxCostUSD   float64
}

// BuildBudget отображает значения конфига в core.Budget с сентинелами -1.
func BuildBudget(cfg BudgetConfig) (core.Budget, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return core.Budget{}, errors.New(`config field "model": must not be empty`)
	}
	if strings.TrimSpace(cfg.Pool) == "" {
		return core.Budget{}, errors.New(`config field "pool": must not be empty`)
	}
	maxTurns, err := sessionLimit(cfg.MaxTurns, "session_max_turns")
	if err != nil {
		return core.Budget{}, err
	}
	maxToolCalls, err := sessionLimit(cfg.MaxToolCalls, "session_max_tool_calls")
	if err != nil {
		return core.Budget{}, err
	}
	if cfg.MaxDuration <= 0 {
		return core.Budget{}, errors.New(`config field "session_max_duration": must be positive`)
	}
	durationMS := cfg.MaxDuration.Milliseconds()
	if durationMS < 1 {
		return core.Budget{}, errors.New(`config field "session_max_duration": must be at least 1ms`)
	}
	cost := cfg.MaxCostUSD
	if cost <= 0 {
		cost = 0
	}
	return core.Budget{
		MaxTurns:          maxTurns,
		MaxCostUSD:        cost,
		MaxToolCalls:      maxToolCalls,
		MaxDurationMillis: durationMS,
		Model:             cfg.Model,
		Pool:              cfg.Pool,
	}, nil
}

func sessionLimit(value int, field string) (int, error) {
	switch {
	case value == -1:
		return math.MaxInt32, nil
	case value < 1:
		return 0, fmt.Errorf("config field %q: must be -1 or positive", field)
	default:
		return value, nil
	}
}

// вход сборки core.StartRequest для ops-сессии.
type SessionConfig struct {
	ConversationID string
	Text           string
	SystemPrompt   string
	Tools          core.ToolProvider
	DisableAskUser bool
	Budget         BudgetConfig
}

// BuildStartRequest собирает запрос старта ops-сессии с промптом, тулами, бюджетом и опциями.
func BuildStartRequest(cfg SessionConfig) (core.StartRequest, error) {
	budget, err := BuildBudget(cfg.Budget)
	if err != nil {
		return core.StartRequest{}, err
	}
	options := &core.Options{DisableAskUser: cfg.DisableAskUser}
	return core.StartRequest{
		FrontID:        FrontID,
		UserID:         UserID,
		ConversationID: cfg.ConversationID,
		SystemPrompt:   cfg.SystemPrompt,
		Text:           cfg.Text,
		Budget:         &budget,
		Options:        options,
		Tools:          cfg.Tools,
	}, nil
}

// LoadSystemPrompt собирает системный промпт ops с новейшими заметками памяти.
func LoadSystemPrompt(mem memory.Memory, host string, limit int, disableAskUser bool, logger *slog.Logger) string {
	if logger == nil {
		logger = slog.Default()
	}
	notes := []string{}
	if mem != nil && limit > 0 {
		loaded, err := mem.Notes(host, limit)
		if err != nil {
			logger.Warn("load memory notes failed, starting without notes", "error", err)
		} else {
			for _, note := range loaded {
				if text := strings.TrimSpace(note.Text); text != "" {
					notes = append(notes, text)
				}
			}
		}
	}
	return prompts.OpsSystem(notes, !disableAskUser)
}

// SaveSessionIDs сохраняет возвращённые ядром id сессии и диалога в файл задачи.
func SaveSessionIDs(
	repo planner.TaskRepository,
	taskID domain.TaskID,
	sessionID, conversationID string,
) (domain.Task, error) {
	if repo == nil {
		return domain.Task{}, errors.New("ops session: task repository is required")
	}
	if taskID == "" || sessionID == "" || conversationID == "" {
		return domain.Task{}, errors.New("ops session: task, session and conversation ids are required")
	}
	task, err := repo.Get(taskID)
	if err != nil {
		return domain.Task{}, fmt.Errorf("ops session: load task %s: %w", taskID, err)
	}
	task.OpsSessionID = sessionID
	task.OpsConversationID = conversationID
	if err := repo.Save(task); err != nil {
		return domain.Task{}, fmt.Errorf("ops session: save task %s: %w", taskID, err)
	}
	return task, nil
}

// RegisterFront регистрирует фронт agent один раз на процесс.
func RegisterFront(service agent.Agent) error {
	return service.RegisterFront(FrontID)
}

// параметры запуска ops-сессии задачи.
type StartParams struct {
	TaskID         domain.TaskID
	Repository     planner.TaskRepository
	Providers      *Providers
	ConversationID string
	Text           string
	SystemPrompt   string
	Tools          tools.ToolProvider
	DisableAskUser bool
	Budget         BudgetConfig
}

// StartSession стартует ops-сессию с пустым ConversationID и пишет id в файл задачи.
// Исполнение тулов придерживается до записи id, чтобы модель не обогнала сохранение задачи.
func StartSession(ctx context.Context, service agent.Agent, params StartParams) (agent.Session, error) {
	if params.TaskID == "" || params.Repository == nil {
		return agent.Session{}, errors.New("ops session: task id and repository are required")
	}
	if params.Tools == nil {
		return agent.Session{}, errors.New("ops session: tool provider is required")
	}
	request, err := BuildStartRequest(SessionConfig{
		ConversationID: params.ConversationID,
		SystemPrompt:   params.SystemPrompt,
		Text:           params.Text,
		Tools:          params.Tools,
		DisableAskUser: params.DisableAskUser,
		Budget:         params.Budget,
	})
	if err != nil {
		return agent.Session{}, err
	}
	ready := make(chan struct{})
	abort := make(chan struct{})
	request.Tools = &gatedProvider{inner: params.Tools, ready: ready, abort: abort}
	session, err := service.Start(ctx, request)
	if err != nil {
		close(abort)
		return agent.Session{}, fmt.Errorf("ops session: start: %w", err)
	}
	ref := core.SessionRef{SessionID: session.ID, UserID: UserID, ConversationID: session.ConversationID}
	if params.Providers != nil {
		params.Providers.Register(ref, params.Tools)
	}
	_, saveErr := SaveSessionIDs(params.Repository, params.TaskID, session.ID, session.ConversationID)
	if saveErr != nil {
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

// gatedProvider отдаёт тулы провайдера, но не исполняет вызов до закрытия ready
// и отказывает в исполнении при аварийном завершении старта.
type gatedProvider struct {
	inner tools.ToolProvider
	ready <-chan struct{}
	abort <-chan struct{}
}

func (g *gatedProvider) Discover(ctx context.Context, sources []string) ([]core.ToolDef, error) {
	return g.inner.Discover(ctx, sources)
}

func (g *gatedProvider) Execute(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	select {
	case <-g.ready:
	case <-g.abort:
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.inner.Execute(ctx, name, arguments)
}
