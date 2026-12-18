// read_ops.go: тул read_ops_session — постраничное чтение истории ops-диалога из хранилища ядра.
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
)

// ReadOpsSessionInput аргументы read_ops_session по контракту.
type ReadOpsSessionInput struct {
	Query  string `json:"query,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// ReadOpsSessionItem одна запись страницы истории ops.
type ReadOpsSessionItem struct {
	Kind      string `json:"kind"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// ReadOpsSessionOutput результат read_ops_session по контракту.
type ReadOpsSessionOutput struct {
	Items        []ReadOpsSessionItem `json:"items"`
	TotalMatches int                  `json:"total_matches"`
	Offset       int                  `json:"offset"`
	HasMore      bool                 `json:"has_more"`
}

func (t *Toolbox) readOpsSession(ctx context.Context, _ string, in ReadOpsSessionInput) (ReadOpsSessionOutput, error) {
	if _, err := t.requireActive(ctx); err != nil {
		return ReadOpsSessionOutput{}, err
	}
	if strings.TrimSpace(t.opsConvID) == "" {
		return ReadOpsSessionOutput{}, errors.New("ops conversation is not configured")
	}
	if in.Offset < 0 {
		return ReadOpsSessionOutput{}, errors.New("offset must not be negative")
	}
	limit := in.Limit
	if limit == 0 {
		limit = readOpsDefaultLimit
	}
	if limit < 0 {
		return ReadOpsSessionOutput{}, errors.New("limit must not be negative")
	}
	if limit > readOpsMaxLimit {
		return ReadOpsSessionOutput{}, fmt.Errorf("limit %d exceeds maximum %d", limit, readOpsMaxLimit)
	}
	history, err := t.sessionStore.LoadHistory(ctx, t.opsConvID)
	if err != nil {
		return ReadOpsSessionOutput{}, fmt.Errorf("read ops session: %w", err)
	}
	all := flattenHistory(history)
	needle := strings.ToLower(in.Query)
	matched := make([]ReadOpsSessionItem, 0, len(all))
	for _, item := range all {
		if needle != "" && !strings.Contains(strings.ToLower(item.Text), needle) {
			continue
		}
		matched = append(matched, item)
	}
	total := len(matched)
	start := min(in.Offset, total)
	end := min(start+limit, total)
	page := make([]ReadOpsSessionItem, 0, end-start)
	for _, item := range matched[start:end] {
		text, truncated := shared.CapString(item.Text, readOpsTextMaxBytes, false)
		item.Text = text
		item.Truncated = truncated
		page = append(page, item)
	}
	return ReadOpsSessionOutput{
		Items: page, TotalMatches: total, Offset: start, HasMore: end < total,
	}, nil
}

func flattenHistory(history []core.Message) []ReadOpsSessionItem {
	items := make([]ReadOpsSessionItem, 0, len(history))
	for _, msg := range history {
		role := string(msg.Role)
		if role == "" {
			role = string(core.RoleAssistant)
		}
		for _, part := range msg.Parts {
			switch {
			case part.ToolCall != nil:
				text := strings.TrimSpace(part.ToolCall.Name + " " + string(part.ToolCall.Arguments))
				if text != "" {
					items = append(items, ReadOpsSessionItem{
						Kind: "tool_call", Role: string(core.RoleAssistant), Text: text,
					})
				}
			case part.ToolResult != nil:
				text := rawText(part.ToolResult.Output)
				if part.ToolResult.Error != "" {
					if text != "" {
						text += "\n"
					}
					text += part.ToolResult.Error
				}
				items = append(items, ReadOpsSessionItem{
					Kind: "tool_result", Role: string(core.RoleTool), Text: text,
				})
			case part.Text != "":
				items = append(items, ReadOpsSessionItem{
					Kind: "message", Role: role, Text: part.Text,
				})
			}
		}
	}
	return items
}

func rawText(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var decoded string
	if err := json.Unmarshal(data, &decoded); err == nil {
		return decoded
	}
	return string(data)
}
