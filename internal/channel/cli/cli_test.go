// cli_test.go: проверка контрактного вывода, кодов ошибок и запросов CLI через фейковый демон.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func shortSocketPath(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, name)
}

func startUnixServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	socket := shortSocketPath(t, "c.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})
	return socket
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Error(err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func TestAskPrintsIDImmediately(t *testing.T) {
	var gotMethod, gotPath, gotText string
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		var req createTaskRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotText = req.Text
		writeJSON(t, w, http.StatusOK, taskIDResponse{ID: "7"})
	}))
	var out bytes.Buffer
	if err := New(socket).Run(context.Background(), "ask", []string{"fix nginx"}, &out); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/tasks" || gotText != "fix nginx" {
		t.Fatalf("request = %s %s text=%q", gotMethod, gotPath, gotText)
	}
	if out.String() != "7\n" {
		t.Fatalf("stdout = %q, want %q", out.String(), "7\n")
	}
}

func TestStatusPrintsDeterministicContractJSON(t *testing.T) {
	updated := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	view := domain.TaskView{
		ID:        "7",
		State:     string(domain.StateAwaitingApproval),
		Message:   "Plan ready: 7-1 Fix nginx",
		UpdatedAt: updated,
		Plan: &domain.Plan{
			ID:       "7-1",
			Task:     "7",
			Summary:  "Fix nginx",
			Risk:     domain.RiskHigh,
			PlanHash: "hash",
		},
		VerifyRound: 2,
		PlansCount:  1,
	}
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tasks":
			writeJSON(t, w, http.StatusOK, []domain.StatusView{domain.StatusViewOf(view)})
		case "/tasks/7":
			writeJSON(t, w, http.StatusOK, view)
		default:
			http.NotFound(w, r)
		}
	}))
	client := New(socket)
	var all bytes.Buffer
	if err := client.Run(context.Background(), "status", nil, &all); err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"7","state":"awaiting_approval","message":"Plan ready: 7-1 Fix nginx","plan_id":"7-1","plan_hash":"hash","risk":"high","verify_round":2}]` + "\n"
	if all.String() != want {
		t.Fatalf("status all = %q\nwant %q", all.String(), want)
	}
	var one bytes.Buffer
	if err := client.Run(context.Background(), "status", []string{"7"}, &one); err != nil {
		t.Fatal(err)
	}
	wantOne := `[{"id":"7","state":"awaiting_approval","message":"Plan ready: 7-1 Fix nginx","plan_id":"7-1","plan_hash":"hash","risk":"high","verify_round":2}]` + "\n"
	if one.String() != wantOne {
		t.Fatalf("status 7 = %q\nwant %q", one.String(), wantOne)
	}
	if strings.Contains(one.String(), "updated_at") {
		t.Fatalf("status leaked updated_at: %s", one.String())
	}
	var repeat bytes.Buffer
	if err := client.Run(context.Background(), "status", []string{"7"}, &repeat); err != nil {
		t.Fatal(err)
	}
	if repeat.String() != one.String() {
		t.Fatalf("status is not deterministic: %q vs %q", repeat.String(), one.String())
	}
}

func TestStatusUnknownIDAndServiceRejection(t *testing.T) {
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tasks/999":
			writeJSON(t, w, http.StatusNotFound, errorResponse{Error: "task not found: 999"})
		case "/tasks/7/approve":
			writeJSON(t, w, http.StatusConflict, errorResponse{Error: "decision for plan 7-1 is already recorded"})
		default:
			http.NotFound(w, r)
		}
	}))
	client := New(socket)
	var out bytes.Buffer
	err := client.Run(context.Background(), "status", []string{"999"}, &out)
	if err == nil || err.Error() != "task not found: 999" {
		t.Fatalf("unknown id error = %v", err)
	}
	err = client.Run(context.Background(), "approve", []string{"7"}, &out)
	if err == nil || err.Error() != "decision for plan 7-1 is already recorded" {
		t.Fatalf("rejected decision error = %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("failed commands must not print stdout: %q", out.String())
	}
}

func TestRejectEmptyReasonDoesNotContactService(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.sock")
	client := New(missing)
	var out bytes.Buffer
	for _, reason := range []string{"", "   "} {
		err := client.Run(context.Background(), "reject", []string{"7", reason}, &out)
		if err == nil || err.Error() != "reject reason must not be empty" {
			t.Fatalf("reject reason %q error = %v", reason, err)
		}
	}
}

func TestDeadDaemonMessage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.sock")
	client := New(missing)
	want := fmt.Sprintf("task service unavailable at %s; is the agent daemon running?", missing)
	for _, call := range []struct {
		mode string
		args []string
	}{
		{"status", nil},
		{"ask", []string{"fix"}},
	} {
		err := client.Run(context.Background(), call.mode, call.args, io.Discard)
		if err == nil || err.Error() != want {
			t.Fatalf("%s error = %v, want %q", call.mode, err, want)
		}
	}
	// Путь существует, но это не сокет: сообщение содержит путь и причину.
	regular := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := New(regular).Run(context.Background(), "status", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "task service unavailable at "+regular+":") {
		t.Fatalf("regular file error = %v", err)
	}
}

func TestDecisionRequests(t *testing.T) {
	type recorded struct {
		method string
		path   string
		body   string
	}
	var mu sync.Mutex
	var calls []recorded
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, recorded{method: r.Method, path: r.URL.Path, body: string(data)})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	client := New(socket)
	ctx := context.Background()
	var out bytes.Buffer
	cases := []struct {
		mode string
		args []string
		body string
	}{
		{"approve", []string{"7", "looks good"}, `{"note":"looks good"}`},
		{"approve", []string{"7"}, `{"note":""}`},
		{"reject", []string{"7", "wrong unit"}, `{"reason":"wrong unit"}`},
		{"reply", []string{"7", "nginx"}, `{"text":"nginx"}`},
	}
	for _, tc := range cases {
		if err := client.Run(ctx, tc.mode, tc.args, &out); err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if out.Len() != 0 {
			t.Fatalf("%s printed stdout %q", tc.mode, out.String())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != len(cases) {
		t.Fatalf("got %d requests, want %d", len(calls), len(cases))
	}
	for i, tc := range cases {
		if calls[i].method != http.MethodPost || calls[i].path != "/tasks/7/"+tc.mode || calls[i].body != tc.body {
			t.Errorf("request %d = %+v, want POST /tasks/7/%s %s", i, calls[i], tc.mode, tc.body)
		}
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWatchCopiesEventStream(t *testing.T) {
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tasks/7/events" {
			http.NotFound(w, r)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer is not flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: state\ndata: {\"state\":\"done\"}\nid: 1\n\n")
		flusher.Flush()
	}))
	var out bytes.Buffer
	if err := New(socket).Run(context.Background(), "watch", []string{"7"}, &out); err != nil {
		t.Fatal(err)
	}
	want := "event: state\ndata: {\"state\":\"done\"}\nid: 1\n\n"
	if out.String() != want {
		t.Fatalf("watch output = %q, want %q", out.String(), want)
	}
}

func TestWatchStopsOnCancel(t *testing.T) {
	started := make(chan struct{})
	socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: state\ndata: {\"state\":\"investigating\"}\nid: 1\n\n")
		flusher.Flush()
		close(started)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- New(socket).Run(ctx, "watch", []string{"7"}, out)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not connect")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "id: 1") {
		if time.Now().After(deadline) {
			t.Fatal("watch did not print first event")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch canceled error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop after cancel")
	}
}

func TestArityErrors(t *testing.T) {
	client := New(filepath.Join(t.TempDir(), "missing.sock"))
	for _, tc := range []struct {
		mode string
		args []string
	}{
		{"ask", nil},
		{"status", []string{"1", "2"}},
		{"approve", nil},
		{"approve", []string{"1", "a", "b"}},
		{"reject", []string{"1"}},
		{"reply", []string{"1"}},
		{"watch", nil},
		{"watch", []string{"1", "2"}},
		{"unknown", nil},
	} {
		err := client.Run(context.Background(), tc.mode, tc.args, io.Discard)
		if err == nil {
			t.Errorf("%s %v: expected error", tc.mode, tc.args)
		}
	}
}

func TestApproveFlagsValidateAndSend(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantDelete bool
		wantNote   string
		wantErr    bool
	}{
		{"defaults", []string{"7"}, false, "", false},
		{"note only", []string{"7", "looks good"}, false, "looks good", false},
		{"no backup disabled", []string{"7", "--no-db-backup", "note"}, false, "", true},
		{"delete after", []string{"7", "--delete-db-backup-after-verify"}, true, "", false},
		{"delete and note", []string{"7", "--delete-db-backup-after-verify", "note"}, true, "note", false},
		{"unknown flag", []string{"7", "--bogus"}, false, "", true},
		{"two notes", []string{"7", "a", "b"}, false, "", true},
		{"missing id", []string{}, false, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got approveRequest
			called := false
			socket := startUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if r.Method != http.MethodPost || r.URL.Path != "/tasks/7/approve" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode: %v", err)
				}
				w.WriteHeader(http.StatusOK)
			}))
			err := New(socket).Run(context.Background(), "approve", tc.args, io.Discard)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				if called {
					t.Fatal("request sent for invalid args")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Note != tc.wantNote || got.DeleteBackupAfterVerify != tc.wantDelete {
				t.Fatalf("request = %+v delete=%v note=%q", got, got.DeleteBackupAfterVerify, got.Note)
			}
		})
	}
}
