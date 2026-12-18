// client.go: OpenAI-совместимый клиент ядра по DEEPSEEK_API_KEY и DEEPSEEK_BASE_URL.
package llm

import (
	"errors"
	"net/url"
	"strings"

	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/llm/openai"
)

// NewClient создаёт клиент llm.Client ядра поверх OpenAI SDK с базовым URL из окружения.
func NewClient(apiKey, baseURL string) (corellm.Client, error) {
	apiKey = strings.TrimSpace(apiKey)
	baseURL = strings.TrimSpace(baseURL)
	if apiKey == "" {
		return nil, errors.New("environment DEEPSEEK_API_KEY: must be set")
	}
	if baseURL == "" {
		return nil, errors.New("environment DEEPSEEK_BASE_URL: must be set")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("environment DEEPSEEK_BASE_URL: must be an absolute http(s) URL")
	}
	sdkClient := sdk.NewClient(
		option.WithAPIKey(apiKey),
		option.WithBaseURL(baseURL),
		option.WithMaxRetries(0),
	)
	client, err := openai.New(&sdkClient)
	if err != nil {
		return nil, err
	}
	return client, nil
}
