// channel_integration_test.go: проверка реальной службы задач через control, unix-сокет, TCP и CLI.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/channel/cli"
	"github.com/trash2bin/night-shift-agent/internal/channel/control"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
	"github.com/trash2bin/night-shift-agent/internal/store"
)

func newRealService(t *testing.T) (*orchestrator.Service, *store.TaskStore) {
	t.Helper()
	dir := t.TempDir()
	taskStore, err := store.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	svc, err := orchestrator.NewService(orchestrator.Options{
		Store:   taskStore,
		Journal: writer,
		Limits: orchestrator.Limits{
			PlansPerTask: 10,
			Replies:      20,
			VerifyRounds: 3,
			TaskTimeout:  time.Hour,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, taskStore
}

func seedTask(t *testing.T, taskStore *store.TaskStore, id domain.TaskID, state domain.State) {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	task := domain.Task{
		ID:          id,
		Text:        "fix nginx",
		State:       state,
		Message:     "Investigating: task " + string(id) + " is in progress",
		PlansCount:  1,
		ActiveSince: now,
		UpdatedAt:   now,
	}
	if state == domain.StateAwaitingApproval {
		actions := []domain.Action{{
			Index:   1,
			Kind:    domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}},
			Reason:  "restart after config",
			Repeat:  1,
		}}
		task.Plan = &domain.Plan{
			ID:       domain.PlanID(id, 1),
			Task:     id,
			Summary:  "Fix nginx",
			Risk:     domain.RiskHigh,
			Actions:  actions,
			PlanHash: domain.HashActions(actions),
		}
		task.Message = "Plan ready: " + task.Plan.ID + " " + task.Plan.Summary
	}
	if err := taskStore.Save(task); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalsShareChecksOverUnixAndTCP(t *testing.T) {
	svc, taskStore := newRealService(t)
	seedTask(t, taskStore, "1", domain.StateAwaitingApproval)
	seedTask(t, taskStore, "2", domain.StateAwaitingApproval)
	seedTask(t, taskStore, "3", domain.StateInvestigating)
	handler := control.NewHandler(svc, control.Options{})

	tcpServer := httptest.NewServer(handler)
	defer tcpServer.Close()

	dir, err := os.MkdirTemp("", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	unixServer := httptest.NewUnstartedServer(handler)
	unixServer.Listener = ln
	unixServer.Start()
	defer unixServer.Close()
	unixClient := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	unixURL := "http://unix"

	post := func(client *http.Client, url string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &body)
		return resp.StatusCode, body.Error
	}

	if status, reason := post(unixClient, unixURL+"/tasks/1/approve"); status != http.StatusOK {
		t.Fatalf("unix approve task 1 = %d %q", status, reason)
	}
	task, err := taskStore.Get("1")
	if err != nil {
		t.Fatal(err)
	}
	if task.State != domain.StateInvestigating || task.Decision == nil || task.Decision.Decision != domain.DecisionApprove {
		t.Fatalf("task 1 after socket approval = %+v", task)
	}
	statusSocket, reasonSocket := post(unixClient, unixURL+"/tasks/1/approve")
	statusTCP, reasonTCP := post(tcpServer.Client(), tcpServer.URL+"/tasks/1/approve")
	if statusSocket != http.StatusConflict || statusTCP != http.StatusConflict ||
		reasonSocket != reasonTCP || !strings.Contains(reasonSocket, "already recorded") {
		t.Fatalf("repeated approval: socket=%d %q tcp=%d %q", statusSocket, reasonSocket, statusTCP, reasonTCP)
	}

	if status, reason := post(tcpServer.Client(), tcpServer.URL+"/tasks/2/approve"); status != http.StatusOK {
		t.Fatalf("tcp approve task 2 = %d %q", status, reason)
	}
	statusTCP, reasonTCP = post(tcpServer.Client(), tcpServer.URL+"/tasks/2/approve")
	statusSocket, reasonSocket = post(unixClient, unixURL+"/tasks/2/approve")
	if statusTCP != http.StatusConflict || statusSocket != http.StatusConflict || reasonTCP != reasonSocket {
		t.Fatalf("repeated tcp approval: tcp=%d %q socket=%d %q", statusTCP, reasonTCP, statusSocket, reasonSocket)
	}

	statusTCP, reasonTCP = post(tcpServer.Client(), tcpServer.URL+"/tasks/3/approve")
	statusSocket, reasonSocket = post(unixClient, unixURL+"/tasks/3/approve")
	if statusTCP != http.StatusConflict || statusSocket != http.StatusConflict ||
		reasonTCP != reasonSocket || !strings.Contains(reasonTCP, "not awaiting approval") {
		t.Fatalf("invalid approval: tcp=%d %q socket=%d %q", statusTCP, reasonTCP, statusSocket, reasonSocket)
	}
}

func TestCLIOverUnixAgainstRealService(t *testing.T) {
	svc, taskStore := newRealService(t)
	seedTask(t, taskStore, "7", domain.StateAwaitingApproval)
	seedTask(t, taskStore, "5", domain.StateDone)
	dir, err := os.MkdirTemp("", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: control.NewHandler(svc, control.Options{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-done
	})
	client := cli.New(socket)
	ctx := context.Background()

	var askOut bytes.Buffer
	if err := client.Run(ctx, "ask", []string{"site is down"}, &askOut); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(askOut.String())
	if id != "8" {
		t.Fatalf("ask printed %q, want 8", askOut.String())
	}
	var statusOut bytes.Buffer
	if err := client.Run(ctx, "status", []string{id}, &statusOut); err != nil {
		t.Fatal(err)
	}
	wantStatus := `[{"id":"8","state":"investigating","message":"Investigating: task 8 is in progress"}]` + "\n"
	if statusOut.String() != wantStatus {
		t.Fatalf("status %s = %q, want %q", id, statusOut.String(), wantStatus)
	}

	if err := client.Run(ctx, "approve", []string{"7"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	err = client.Run(ctx, "approve", []string{"7"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("repeated approve error = %v", err)
	}

	var watchOut bytes.Buffer
	if err := client.Run(ctx, "watch", []string{"5"}, &watchOut); err != nil {
		t.Fatal(err)
	}
	if watchOut.Len() != 0 {
		t.Fatalf("watch on done task printed %q", watchOut.String())
	}

	err = client.Run(ctx, "status", []string{"999"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "task not found") {
		t.Fatalf("unknown status error = %v", err)
	}
}
