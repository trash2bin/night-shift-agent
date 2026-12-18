// filestore_test.go: тесты адаптера filestore, рестарта, истории, планов и sink-ов.
package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"
	agentstore "github.com/trash2bin/agentygo/store"
)

func testBudget(turns int) core.Budget {
	return core.Budget{
		MaxTurns:          turns,
		MaxDurationMillis: 60_000,
		Model:             "deepseek",
		Pool:              "default",
	}
}

func TestFileStoreRoundTripAndRestart(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	defaultBudget := testBudget(5)
	st, err := OpenFileStore(root, defaultBudget)
	if err != nil {
		t.Fatal(err)
	}

	conv := core.Conversation{ID: "conv-1", UserID: "duty"}
	if err := st.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	state := core.SessionState{
		ID:             "sess-1",
		UserID:         "duty",
		ConversationID: "conv-1",
		Status:         core.StatusSucceeded,
		Budget:         defaultBudget,
		UpdatedAtUnix:  time.Now().Unix(),
		CommitSeq:      1,
	}
	msgs := []core.Message{{
		Role:  core.RoleUser,
		Parts: []core.Part{{Kind: "text", Text: "check nginx"}},
	}}
	if err := st.CommitTurn(ctx, state, msgs); err != nil {
		t.Fatal(err)
	}
	loadedState, err := st.LoadState(ctx, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if loadedState.ID != "sess-1" || loadedState.ConversationID != "conv-1" || loadedState.CommitSeq != 1 {
		t.Fatalf("loaded state = %+v", loadedState)
	}
	history, err := st.LoadHistory(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Parts[0].Text != "check nginx" {
		t.Fatalf("history = %+v", history)
	}
	loadedContext, err := st.LoadContext(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedContext) != 1 {
		t.Fatalf("context = %+v", loadedContext)
	}
	latest, err := st.LatestSession(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != "sess-1" {
		t.Fatalf("latest session = %+v", latest)
	}
	loadedConv, err := st.LoadConversation(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if loadedConv.ID != "conv-1" || loadedConv.UserID != "duty" {
		t.Fatalf("conversation = %+v", loadedConv)
	}
	listed, err := st.ListConversations(ctx, "duty")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != "conv-1" {
		t.Fatalf("conversations = %+v", listed)
	}

	if err := st.SetBudget("duty", testBudget(9)); err != nil {
		t.Fatal(err)
	}
	budget, err := st.ResolveBudget(ctx, "duty")
	if err != nil {
		t.Fatal(err)
	}
	if budget.MaxTurns != 9 {
		t.Fatalf("resolved budget = %+v", budget)
	}
	otherBudget, err := st.ResolveBudget(ctx, "stranger")
	if err != nil {
		t.Fatal(err)
	}
	if otherBudget.MaxTurns != 5 {
		t.Fatalf("default budget = %+v", otherBudget)
	}

	if err := st.AppendUsage(ctx, agentstore.UsageRecord{SessionID: "sess-1", Turn: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendToolUsage(ctx, agentstore.ToolUsageRecord{SessionID: "sess-1", ToolName: "bash"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendSession(ctx, agentstore.SessionRecord{ID: "sess-1", UserID: "duty"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"usage.jsonl", "tool_usage.jsonl", "sessions.jsonl"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || len(data) == 0 {
			t.Fatalf("sink file %s: len=%d err=%v", name, len(data), err)
		}
	}

	restarted, err := OpenFileStore(root, defaultBudget)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.LoadState(ctx, "sess-1"); err != nil {
		t.Fatal(err)
	}
	history, err = restarted.LoadHistory(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Parts[0].Text != "check nginx" {
		t.Fatalf("history after restart = %+v", history)
	}
	if _, err := restarted.LoadConversation(ctx, "conv-1"); err != nil {
		t.Fatal(err)
	}
	listed, err = restarted.ListConversations(ctx, "duty")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("conversations after restart = %+v", listed)
	}
	budget, err = restarted.ResolveBudget(ctx, "duty")
	if err != nil {
		t.Fatal(err)
	}
	if budget.MaxTurns != 9 {
		t.Fatalf("budget after restart = %+v", budget)
	}
}

func TestOpenFileStoreRejectsIncompleteBudget(t *testing.T) {
	if _, err := OpenFileStore(t.TempDir(), core.Budget{}); err == nil {
		t.Fatal("expected error for incomplete default budget")
	}
}
