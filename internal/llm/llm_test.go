// llm_test.go: тесты клиента DeepSeek, строгого реестра, проверки model/pool и учёта стоимости.
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/store"
)

const testRegistryJSON = `{
  "models": {
    "deepseek-chat": {
      "id": "deepseek-chat",
      "provider": "deepseek",
      "capabilities": {"streaming": true, "tool_calling": true},
      "pricing": {"input_per_million": 1, "output_per_million": 2}
    }
  },
  "providers": {
    "deepseek": {"name": "deepseek", "retries": 1, "timeout_ms": 5000, "error_patterns": []}
  },
  "pools": {"smart": ["deepseek"]}
}`

func writeRegistry(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNewClientValidationDoesNotLeakSecrets(t *testing.T) {
	if _, err := NewClient("", "https://api.example.invalid/v1"); err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
		t.Fatalf("empty key error = %v", err)
	}
	if _, err := NewClient("key", ""); err == nil || !strings.Contains(err.Error(), "DEEPSEEK_BASE_URL") {
		t.Fatalf("empty base url error = %v", err)
	}
	if _, err := NewClient("key", "://user:secret-marker@bad"); err == nil || strings.Contains(err.Error(), "secret-marker") {
		t.Fatalf("malformed base url leaked secret: %v", err)
	}
}

func TestLoadRegistryStrictAndModelPoolCheck(t *testing.T) {
	path := writeRegistry(t, testRegistryJSON)
	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckModelPool(registry, "deepseek-chat", "smart"); err != nil {
		t.Fatal(err)
	}
	if err := CheckModelPool(registry, "missing", "smart"); err == nil || !strings.Contains(err.Error(), `"model"`) {
		t.Fatalf("unknown model error = %v", err)
	}
	if err := CheckModelPool(registry, "deepseek-chat", "missing"); err == nil || !strings.Contains(err.Error(), `"pool"`) {
		t.Fatalf("unknown pool error = %v", err)
	}
	if err := CheckModelPool(registry, "", "smart"); err == nil || !strings.Contains(err.Error(), `"model"`) {
		t.Fatalf("empty model error = %v", err)
	}
	if err := CheckModelPool(registry, "deepseek-chat", ""); err == nil || !strings.Contains(err.Error(), `"pool"`) {
		t.Fatalf("empty pool error = %v", err)
	}
	badPath := writeRegistry(t, strings.Replace(testRegistryJSON, `"timeout_ms": 5000`, `"timeout_ms": 5000, "pool": "smart"`, 1))
	if _, err := LoadRegistry(badPath); err == nil || !strings.Contains(err.Error(), badPath) || !strings.Contains(err.Error(), "pool") {
		t.Fatalf("unknown field error = %v", err)
	}
	binding := writeRegistry(t, `{"models":{},"providers":{},"pools":{}}`)
	if _, err := LoadRegistry(binding); err == nil {
		t.Fatal("empty registry accepted")
	}
}

func TestNewRouterComputesCostUSD(t *testing.T) {
	path := writeRegistry(t, testRegistryJSON)
	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/") {
			t.Errorf("request path = %q, want configured /v1 base URL", r.URL.Path)
		}
		if !strings.Contains(r.Header.Get("Authorization"), "sk-test-key") {
			t.Errorf("authorization header = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, completedStream)
	}))
	defer server.Close()
	usage := store.NewMemory(core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 1, MaxDurationMillis: 1000})
	var logs strings.Builder
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router, err := NewRouter(registry, "sk-test-key", server.URL+"/v1", usage, meter.Noop{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	response, err := router.Stream(context.Background(), corellm.Request{
		SessionID: "s1", Model: "deepseek-chat", Pool: "smart",
		Messages: []core.Message{{Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "hi"}}}},
	}, func(corellm.StreamEvent) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if response.Usage.CostUSD <= 0 || response.Usage.Currency != "USD" {
		t.Fatalf("usage = %+v, want positive cost in default USD", response.Usage)
	}
	records, err := usage.LoadUsage(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Usage.CostUSD <= 0 || records[0].Usage.Currency != "USD" {
		t.Fatalf("usage records = %+v, want positive cost in default USD", records)
	}
	if strings.Contains(logs.String(), "sk-test-key") {
		t.Fatalf("API key leaked in logs: %s", logs.String())
	}
}

const completedStream = "event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1,\"status\":\"completed\",\"model\":\"deepseek-chat\",\"output\":[],\"usage\":{\"input_tokens\":1000000,\"input_tokens_details\":{\"cached_tokens\":0},\"output_tokens\":500000,\"output_tokens_details\":{\"reasoning_tokens\":0}}}}\n\n"

func TestLoadRegistryForModelAddsMissingModel(t *testing.T) {
	path := writeRegistry(t, testRegistryJSON)
	const customModel = "vendor/model@route/x&flag=false"
	registry, err := LoadRegistryForModel(path, customModel, "smart")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckModelPool(registry, customModel, "smart"); err != nil {
		t.Fatal(err)
	}
	spec, ok := registry.Models[customModel]
	if !ok || spec.Provider != "deepseek" || !spec.Capabilities.Streaming || !spec.Capabilities.ToolCalling {
		t.Fatalf("custom model = %+v, ok=%v", spec, ok)
	}
	if !strings.Contains(strings.Join(registry.Pools["smart"], ","), "deepseek") {
		t.Fatalf("pool chain = %v", registry.Pools["smart"])
	}
	existing, err := LoadRegistryForModel(path, "deepseek-chat", "smart")
	if err != nil {
		t.Fatal(err)
	}
	if existing.Models["deepseek-chat"].Pricing.InputPerMillion != 1 {
		t.Fatalf("existing pricing changed: %+v", existing.Models["deepseek-chat"].Pricing)
	}
	plain, err := LoadRegistryForModel(path, "", "smart")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plain.Models[customModel]; ok {
		t.Fatal("empty env model must not modify registry")
	}
}

func TestRootExampleConfigMatchesRegistry(t *testing.T) {
	registry, err := LoadRegistry(filepath.Join("..", "..", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var example struct {
		Model string `json:"model"`
		Pool  string `json:"pool"`
	}
	if err := json.Unmarshal(data, &example); err != nil {
		t.Fatal(err)
	}
	if err := CheckModelPool(registry, example.Model, example.Pool); err != nil {
		t.Fatal(err)
	}
	if example.Model != "deepseek-flash" || example.Pool != "smart" {
		t.Fatalf("example model/pool = %q/%q, want deepseek-flash/smart", example.Model, example.Pool)
	}
	if registry.Currency != "USD" {
		t.Fatalf("registry currency = %q, want USD", registry.Currency)
	}
	if _, ok := registry.Models["deepseek-flash"]; !ok {
		t.Fatal("registry is missing deepseek-flash")
	}
}

func TestLoadRegistryCarriesDeclaredCurrency(t *testing.T) {
	declared := strings.Replace(testRegistryJSON, `{`, `{"currency":"RUB",`, 1)
	registry, err := LoadRegistry(writeRegistry(t, declared))
	if err != nil {
		t.Fatal(err)
	}
	if registry.Currency != "RUB" {
		t.Fatalf("registry currency = %q, want RUB", registry.Currency)
	}
	defaulted, err := LoadRegistry(writeRegistry(t, testRegistryJSON))
	if err != nil {
		t.Fatal(err)
	}
	if defaulted.Currency != "USD" {
		t.Fatalf("default registry currency = %q, want USD", defaulted.Currency)
	}
}

func TestNewRouterShareClientAcrossRegistryProviders(t *testing.T) {
	multi := `{
  "models": {
    "deepseek-chat": {"id":"deepseek-chat","provider":"deepseek","capabilities":{"streaming":true},"pricing":{}},
    "backup-chat": {"id":"backup-chat","provider":"backup","capabilities":{"streaming":true},"pricing":{}}
  },
  "providers": {
    "deepseek": {"name":"deepseek","retries":1,"timeout_ms":5000},
    "backup": {"name":"backup","retries":1,"timeout_ms":5000}
  },
  "pools": {"smart":["deepseek","backup"]}
}`
	registry, err := LoadRegistry(writeRegistry(t, multi))
	if err != nil {
		t.Fatal(err)
	}
	usage := store.NewMemory(core.Budget{Model: "deepseek-chat", Pool: "smart", MaxTurns: 1, MaxDurationMillis: 1000})
	router, err := NewRouter(registry, "sk-test-key", "https://api.example.invalid/v1", usage, meter.Noop{}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if router == nil {
		t.Fatal("router is nil")
	}
}

func TestNewClientUsesConfiguredBaseURL(t *testing.T) {
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad request","type":"invalid_request_error","code":"bad"}}`))
	}))
	defer server.Close()
	client, err := NewClient("sk-secret-marker", server.URL+"/v1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Stream(context.Background(), corellm.Request{
		Model:    "deepseek-chat",
		Messages: []core.Message{{Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "hi"}}}},
	}, func(corellm.StreamEvent) error { return nil })
	if err == nil {
		t.Fatal("HTTP 400 accepted as success")
	}
	if !strings.HasPrefix(gotPath, "/v1/") {
		t.Fatalf("request path = %q, want configured /v1 base URL", gotPath)
	}
	if !strings.Contains(gotAuth, "sk-secret-marker") {
		t.Fatalf("authorization header = %q, want API key", gotAuth)
	}
	if strings.Contains(err.Error(), "sk-secret-marker") {
		t.Fatalf("API key leaked in error: %v", err)
	}
}
