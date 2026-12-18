// provider.go: регистрация ops-тулов и провайдер по адресу сессии ядра.
package ops

import (
	"sync"

	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/planner"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// Register добавляет в реестр ядра ровно набор ops-тулов (без встроенного ask_user).
func (t *Toolbox) Register(r *tools.Registry) error {
	if err := tools.Register(r, tools.Typed[BashInput, BashOutput]{
		Name:          "bash",
		Description:   prompts.BashDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis,
		Handler:       t.bash,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[StartPlanInput, StartPlanOutput]{
		Name:        "start_plan",
		Description: prompts.StartPlanDescription(),
		Control:     true,
		Handler:     t.startPlan,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[AddActionsInput, planner.AddResult]{
		Name: "add_actions",
		Description: prompts.AddActionsDescription(
			t.limits.PlanMaxActions,
			t.limits.PlanAddBatchMax,
			t.limits.PlanAddCallsMax,
			t.limits.PlanActionRepeatMax),
		Control: true,
		Handler: t.addActions,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[FinishPlanInput, struct{}]{
		Name:        "finish_plan",
		Description: prompts.FinishPlanDescription(),
		Control:     true,
		Handler:     t.finishPlan,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[ExecutePlanActionInput, executor.ExecutionResult]{
		Name:        "execute_plan_action",
		Description: prompts.ExecutePlanActionDescription(),
		Control:     true,
		Handler:     t.executePlanAction,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[RunScriptInput, RunScriptOutput]{
		Name:          "run_script",
		Description:   prompts.RunScriptDescription(t.limits.ScriptMaxLines, t.limits.ScriptOutputCap),
		TimeoutMillis: ProviderToolTimeoutMillis,
		Handler:       t.runScript,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[RememberInput, RememberOutput]{
		Name:          "remember",
		Description:   prompts.RememberDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis,
		Handler:       t.remember,
	}); err != nil {
		return err
	}
	return nil
}

// Provider собирает провайдер тулов с отдельным реестром на сессию.
func (t *Toolbox) Provider() (tools.ToolProvider, error) {
	registry := tools.NewRegistry()
	if err := t.Register(registry); err != nil {
		return nil, err
	}
	return tools.NewProvider(registry), nil
}

// дресация провайдеров тулов по сессии/диалогу для Dependencies.Tools.
type Providers struct {
	mu             sync.RWMutex
	bySession      map[string]core.ToolProvider
	byConversation map[string]core.ToolProvider
}

// NewProviders создаёт пустой реестр провайдеров по адресу сессии.
func NewProviders() *Providers {
	return &Providers{
		bySession:      make(map[string]core.ToolProvider),
		byConversation: make(map[string]core.ToolProvider),
	}
}

// Register запоминает провайдер по id сессии и id диалога.
func (p *Providers) Register(ref core.SessionRef, provider core.ToolProvider) {
	if provider == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref.SessionID != "" {
		p.bySession[ref.SessionID] = provider
	}
	if ref.ConversationID != "" {
		p.byConversation[ref.ConversationID] = provider
	}
}

// Lookup находит провайдер по id сессии, затем по id диалога.
func (p *Providers) Lookup(ref core.SessionRef) core.ToolProvider {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if ref.SessionID != "" {
		if provider := p.bySession[ref.SessionID]; provider != nil {
			return provider
		}
	}
	if ref.ConversationID != "" {
		return p.byConversation[ref.ConversationID]
	}
	return nil
}

// Unregister удаляет провайдера сессии и диалога при завершении задачи.
func (p *Providers) Unregister(ref core.SessionRef) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref.SessionID != "" {
		delete(p.bySession, ref.SessionID)
	}
	if ref.ConversationID != "" {
		delete(p.byConversation, ref.ConversationID)
	}
}

// Factory подходит для agent.Dependencies.Tools: отдаёт провайдер по адресу сессии.
func (p *Providers) Factory(ref core.SessionRef) tools.ToolProvider {
	return p.Lookup(ref)
}
