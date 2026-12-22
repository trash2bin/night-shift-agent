// provider.go: регистрация ops-тулов и провайдер по адресу сессии ядра.
package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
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
	if err := tools.Register(r, tools.Typed[DBConnectInput, DBConnectOutput]{
		Name:          "db_connect",
		Description:   prompts.DBConnectDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis,
		Handler:       t.dbConnect,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[DBQueryInput, DBQueryOutput]{
		Name:          "db_query",
		Description:   prompts.DBQueryDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis,
		Handler:       t.dbQuery,
	}); err != nil {
		return err
	}
	return nil
}

// schemaErrorProvider приводит ошибки валидации аргументов ядром к машинному префиксу schema_error:.
type schemaErrorProvider struct {
	inner tools.ToolProvider
}

func (p schemaErrorProvider) Discover(ctx context.Context, names []string) ([]core.ToolDef, error) {
	return p.inner.Discover(ctx, names)
}

func (p schemaErrorProvider) Execute(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	out, err := p.inner.Execute(ctx, name, args)
	if err != nil && strings.HasPrefix(err.Error(), "jsonschema validation failed") {
		return out, fmt.Errorf("schema_error: %w", err)
	}
	return out, err
}

// Provider собирает провайдер тулов с отдельным реестром на сессию.
func (t *Toolbox) Provider() (tools.ToolProvider, error) {
	registry := tools.NewRegistry()
	if err := t.Register(registry); err != nil {
		return nil, err
	}
	return schemaErrorProvider{inner: tools.NewProvider(registry)}, nil
}

// Providers адресует провайдеры ops-тулов по id сессии и диалога.
type Providers = shared.Providers

// NewProviders создаёт пустой реестр провайдеров по адресу сессии.
func NewProviders() *Providers { return shared.NewProviders() }
