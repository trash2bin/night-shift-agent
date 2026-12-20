// provider.go: ровно пять verify-тулов и провайдер по адресу сессии ядра.
package verify

import (
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// Register добавляет в реестр ядра ровно набор verify-тулов без ask_user и ops-тулов.
func (t *Toolbox) Register(r *tools.Registry) error {
	if err := tools.Register(r, tools.Typed[BashInput, BashOutput]{
		Name: "bash", Description: prompts.VerifyBashDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis, Handler: t.bash,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[ReadOpsSessionInput, ReadOpsSessionOutput]{
		Name: "read_ops_session", Description: prompts.ReadOpsSessionDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis, Handler: t.readOpsSession,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[RunScriptInput, RunScriptOutput]{
		Name:          "run_script",
		Description:   prompts.RunScriptDescription(t.limits.ScriptMaxLines, t.limits.ScriptOutputCap),
		TimeoutMillis: ProviderToolTimeoutMillis, Handler: t.runScript,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[SubmitVerdictInput, SubmitVerdictOutput]{
		Name: "submit_verdict", Description: prompts.SubmitVerdictDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis, Handler: t.submitVerdict,
	}); err != nil {
		return err
	}
	if err := tools.Register(r, tools.Typed[DBQueryInput, DBQueryOutput]{
		Name: "db_query", Description: prompts.DBQueryDescription(),
		TimeoutMillis: ProviderToolTimeoutMillis, Handler: t.dbQuery,
	}); err != nil {
		return err
	}
	return nil
}

// Provider собирает провайдер verify-тулов с отдельным реестром на сессию.
func (t *Toolbox) Provider() (tools.ToolProvider, error) {
	registry := tools.NewRegistry()
	if err := t.Register(registry); err != nil {
		return nil, err
	}
	return tools.NewProvider(registry), nil
}

// адресует провайдеры verify-тулов по id сессии и диалога.
type Providers = shared.Providers

// создаёт пустой реестр провайдеров verify-сессий.
func NewProviders() *Providers { return shared.NewProviders() }
