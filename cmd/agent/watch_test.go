// watch_test.go: CLI watch читает тот же SSE-поток control API с теми же полями событий.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/channel/cli"
	"github.com/trash2bin/night-shift-agent/internal/channel/control"
	"github.com/trash2bin/night-shift-agent/internal/domain"
)

type watchService struct {
	events <-chan domain.TaskEvent
}

func (s watchService) Create(context.Context, string) (domain.TaskID, error) {
	return "", errors.New("not used")
}

func (s watchService) List(context.Context) ([]domain.TaskView, error) { return nil, nil }

func (s watchService) Get(_ context.Context, id domain.TaskID) (domain.TaskView, error) {
	if id != "7" {
		return domain.TaskView{}, fmt.Errorf("task not found: %s", id)
	}
	return domain.TaskView{ID: "7", State: string(domain.StateInvestigating)}, nil
}

func (s watchService) Approve(context.Context, domain.TaskID, string) error {
	return errors.New("not used")
}

func (s watchService) Reject(context.Context, domain.TaskID, string) error {
	return errors.New("not used")
}

func (s watchService) Reply(context.Context, domain.TaskID, string) error {
	return errors.New("not used")
}

func (s watchService) Events(_ context.Context, id domain.TaskID) (<-chan domain.TaskEvent, error) {
	if id != "7" {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	return s.events, nil
}

func (s watchService) EventsAfter(ctx context.Context, id domain.TaskID, _ int64) (<-chan domain.TaskEvent, error) {
	return s.Events(ctx, id)
}

func (s watchService) EventHistory(_ context.Context, id domain.TaskID) ([]domain.TaskEvent, error) {
	if id != "7" {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	return nil, nil
}

func TestWatchStreamsContractFieldsFromControlAPI(t *testing.T) {
	events := make(chan domain.TaskEvent, 8)
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	code := 0
	events <- domain.TaskEvent{ID: 1, TS: ts, Task: "7", Event: domain.EventTool, Tool: "bash", Phase: "started", Status: "running"}
	events <- domain.TaskEvent{ID: 2, TS: ts, Task: "7", Event: domain.EventCommand, Command: "systemctl status nginx", ExitCode: &code, Status: "ok"}
	events <- domain.TaskEvent{ID: 3, TS: ts, Task: "7", Event: domain.EventUsage, InputTokens: 10, OutputTokens: 4, Cost: 0.01, Currency: "RUB"}
	events <- domain.TaskEvent{ID: 4, TS: ts, Task: "7", Event: domain.EventWarning, WarningCode: "budget_turns",
		Budget: &domain.BudgetEvent{Resource: "turns", Limit: 5, Used: 5}}
	events <- domain.TaskEvent{ID: 5, TS: ts, Task: "7", Event: domain.EventState, State: domain.StateDone}
	close(events)

	dir, err := os.MkdirTemp("", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	server := &http.Server{Handler: control.NewHandler(watchService{events: events}, control.Options{PingInterval: time.Second})}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	var out bytes.Buffer
	if err := cli.New(socket).Run(context.Background(), "watch", []string{"7"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"event: tool\n", `"tool":"bash"`,
		"event: command\n", `"command":"systemctl status nginx"`, `"exit_code":0`,
		"event: usage\n", `"input_tokens":10`, `"output_tokens":4`,
		"event: warning\n", `"warning_code":"budget_turns"`, `"budget":{"resource":"turns","limit":5,"used":5}`,
		"event: state\n", `"state":"done"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("watch output missing %q:\n%s", want, text)
		}
	}
	last := -1
	for _, id := range []string{"id: 1\n", "id: 2\n", "id: 3\n", "id: 4\n", "id: 5\n"} {
		pos := strings.Index(text, id)
		if pos < 0 || pos <= last {
			t.Fatalf("watch ids not monotonic for %q:\n%s", id, text)
		}
		last = pos
	}
	if strings.Contains(text, `"id":`) {
		t.Fatalf("watch data must not include id:\n%s", text)
	}
}
