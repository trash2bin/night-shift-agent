// provider_test.go: состав набора ops-тулов, control-флаги, таймауты и адресация по сессии.
package ops

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"
)

func TestToolDefinitionsMatchContract(t *testing.T) {
	h := newHarness(t)
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	defs, err := provider.Discover(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 9 {
		t.Fatalf("provider defs = %d, want 9 (ask_user is built into the kernel)", len(defs))
	}
	byName := map[string]core.ToolDef{}
	for _, def := range defs {
		byName[def.Name] = def
	}
	for _, name := range []string{"bash", "start_plan", "add_actions", "finish_plan", "execute_plan_action", "run_script", "remember", "db_connect", "db_query"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("missing tool %q", name)
		}
	}
	for _, name := range []string{"start_plan", "add_actions", "finish_plan", "execute_plan_action"} {
		if !byName[name].Control {
			t.Errorf("tool %q is not control", name)
		}
		if byName[name].TimeoutMillis != 0 {
			t.Errorf("control tool %q declares timeout %d", name, byName[name].TimeoutMillis)
		}
	}
	for _, name := range []string{"bash", "run_script", "remember", "db_connect", "db_query"} {
		if byName[name].Control {
			t.Errorf("provider tool %q is control", name)
		}
		if byName[name].TimeoutMillis <= 0 {
			t.Errorf("provider tool %q timeout = %d, want > 0", name, byName[name].TimeoutMillis)
		}
	}
	if _, ok := byName["ask_user"]; ok {
		t.Fatal("application must not register ask_user")
	}
	if _, err := provider.Execute(context.Background(), "db_query", []byte(`{}`)); err == nil {
		t.Fatal("call outside the closed set was accepted")
	}
}

func TestProviderSetLooksUpBySessionAndConversation(t *testing.T) {
	h := newHarness(t)
	provider, err := h.toolbox.Provider()
	if err != nil {
		t.Fatal(err)
	}
	providers := NewProviders()
	ref := core.SessionRef{SessionID: "sess-1", UserID: UserID, ConversationID: "conv-1"}
	providers.Register(ref, provider)
	if providers.Lookup(core.SessionRef{SessionID: "sess-1"}) == nil {
		t.Fatal("lookup by session id failed")
	}
	if providers.Lookup(core.SessionRef{ConversationID: "conv-1"}) == nil {
		t.Fatal("lookup by conversation id failed")
	}
	if providers.Lookup(core.SessionRef{SessionID: "missing"}) != nil {
		t.Fatal("unknown session returned a provider")
	}
	if providers.Factory(ref) == nil {
		t.Fatal("factory returned nil for a registered session")
	}
}

func TestAllToolSchemasCompileAndRegister(t *testing.T) {
	h := newHarness(t)
	r := tools.NewRegistry()
	if err := h.toolbox.Register(r); err != nil {
		t.Fatal(err)
	}
	if r.IsControl("bash") {
		t.Fatal("bash registered as control")
	}
	if !r.IsControl("add_actions") || r.IsControl("ask_user") {
		t.Fatal("control marks are wrong")
	}
}

func TestNoApplicationAskUserRegistration(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if ok && lit.Kind == token.STRING && lit.Value == `"ask_user"` {
				t.Errorf("%s registers ask_user itself", path)
			}
			return true
		})
	}
}
