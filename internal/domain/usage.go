// usage.go: накопленный расход модели по задаче для веба и GET /tasks/{id}.
package domain

// Usage — суммарный расход всех сессий задачи; считается ядром и хранится в файле задачи.
type Usage struct {
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	Cost             float64 `json:"cost"`
	Currency         string  `json:"currency,omitempty"`
	Turns            int     `json:"turns"`
	ToolCalls        int     `json:"tool_calls"`
}
