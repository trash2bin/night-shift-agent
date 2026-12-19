// web_journal_test.go: одобрение через веб и CLI пишет одинаковые записи журнала.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/channel/control"
	"github.com/trash2bin/night-shift-agent/internal/channel/web"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

type noopSessionAgent struct{}

func (noopSessionAgent) Attach(context.Context, string, string) (core.Session, error) {
	return core.Session{}, nil
}

func (noopSessionAgent) Reply(context.Context, string, string, core.Reply) error { return nil }

func (noopSessionAgent) State(context.Context, string, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}

func (noopSessionAgent) Stop(context.Context, string, string) error { return nil }

func seedAwaitingApprovalTask(t *testing.T) (*orchestrator.Service, *journal.Writer, string) {
	t.Helper()
	dir := t.TempDir()
	tasks, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	actions := []domain.Action{{
		Index: 1,
		Kind:  domain.ActionKindCommand,
		Command: &domain.CommandAction{
			Argv: []string{"systemctl", "restart", "nginx"},
		},
		Reason: "restart after config",
		Repeat: 1,
	}}
	plan := domain.Plan{
		ID:       "7-1",
		Task:     "7",
		Summary:  "Fix nginx",
		Risk:     domain.RiskHigh,
		Actions:  actions,
		PlanHash: domain.HashActions(actions),
	}
	task := domain.Task{
		ID:         "7",
		Text:       "fix nginx",
		State:      domain.StateAwaitingApproval,
		Plan:       &plan,
		PlansCount: 1,
		UpdatedAt:  time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	task.Message = orchestrator.BuildMessage(task)
	if err := tasks.Save(task); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	never := make(chan time.Time)
	svc, err := orchestrator.NewService(orchestrator.Options{
		Store:   tasks,
		Journal: writer,
		Agent:   noopSessionAgent{},
		Limits: orchestrator.Limits{
			PlansPerTask: 10, Replies: 10, VerifyRounds: 3, TaskTimeout: time.Hour,
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		After:  func(time.Duration) (<-chan time.Time, func()) { return never, func() {} },
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, writer, journalPath
}

func approvalJournal(t *testing.T, viaWeb bool) []journal.Event {
	t.Helper()
	svc, writer, journalPath := seedAwaitingApprovalTask(t)
	api := control.NewHandler(svc, control.Options{})
	handler := api
	if viaWeb {
		handler = web.NewHandler(svc, api)
	}
	var req *http.Request
	if viaWeb {
		form := url.Values{"note": {"looks good"}}
		req = httptest.NewRequest(http.MethodPost, "/ui/tasks/7/approve", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		body, err := json.Marshal(map[string]string{"note": "looks good"})
		if err != nil {
			t.Fatal(err)
		}
		req = httptest.NewRequest(http.MethodPost, "/tasks/7/approve", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if viaWeb && resp.Code != http.StatusSeeOther {
		t.Fatalf("web approve status = %d body=%s", resp.Code, resp.Body.String())
	}
	if !viaWeb && resp.Code != http.StatusOK {
		t.Fatalf("cli approve status = %d body=%s", resp.Code, resp.Body.String())
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range events {
		events[i].Ts = time.Time{}
	}
	return events
}

func TestWebApprovalMatchesCLIJournal(t *testing.T) {
	viaCLI := approvalJournal(t, false)
	viaWeb := approvalJournal(t, true)
	if len(viaCLI) == 0 || !reflect.DeepEqual(viaCLI, viaWeb) {
		t.Fatalf("journal mismatch\ncli: %+v\nweb: %+v", viaCLI, viaWeb)
	}
	var sawApproval bool
	for _, ev := range viaWeb {
		if ev.Type == journal.TypeApproval && ev.Actor == journal.ActorHuman &&
			strings.Contains(ev.Content, `"note":"looks good"`) &&
			strings.Contains(ev.Content, `"decision":"approve"`) {
			sawApproval = true
		}
	}
	if !sawApproval {
		t.Fatalf("journal events = %+v", viaWeb)
	}
}
