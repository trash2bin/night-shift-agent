// remember.go: тул remember: заметка в память сервера или общий пул.
package ops

import (
	"context"
	"fmt"
	"strconv"

	"github.com/trash2bin/night-shift-agent/internal/memory"
)

// аргументы remember по контракту.
type RememberInput struct {
	Note  string `json:"note" jsonschema:"minLength=1"`
	Scope string `json:"scope,omitempty" jsonschema:"enum=global,enum=server"`
}

// результат remember по контракту.
type RememberOutput struct {
	Stored bool `json:"stored"`
}

func (t *Toolbox) remember(ctx context.Context, _ string, in RememberInput) (out RememberOutput, err error) {
	scope := in.Scope
	if scope == "" {
		scope = memory.ScopeServer
	}
	finish := t.startTool("remember", "scope="+scope+" chars="+strconv.Itoa(len(in.Note)))
	defer func() { finish(err) }()

	if _, err := t.requireActive(ctx); err != nil {
		return RememberOutput{}, err
	}
	note := memory.Note{
		Source: memory.SourceTool,
		Scope:  scope,
		Task:   t.taskID,
		Text:   in.Note,
	}
	if scope == memory.ScopeServer {
		note.Host = t.host
	}
	if err := t.memory.Add(note); err != nil {
		return RememberOutput{}, fmt.Errorf("remember failed: %w", err)
	}
	return RememberOutput{Stored: true}, nil
}
