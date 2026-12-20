// control_test.go: проверка HTTP/JSON-контракта, SSE и одинаковых проверок на двух слушателях.
package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
)

type fakeService struct {
	mu       sync.Mutex
	tasks    map[domain.TaskID]domain.TaskView
	decided  map[domain.TaskID]bool
	events   map[domain.TaskID]chan domain.TaskEvent
	history  map[domain.TaskID][]domain.TaskEvent
	nextID   int
	nextEv   int64
	lastText string
}

func newFakeService() *fakeService {
	return &fakeService{
		tasks:   make(map[domain.TaskID]domain.TaskView),
		decided: make(map[domain.TaskID]bool),
		events:  make(map[domain.TaskID]chan domain.TaskEvent),
		history: make(map[domain.TaskID][]domain.TaskEvent),
	}
}

func (s *fakeService) addTask(id domain.TaskID, state domain.State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[id] = domain.TaskView{
		ID:        string(id),
		State:     string(state),
		Message:   "Investigating: task " + string(id) + " is in progress",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Plan: &domain.Plan{
			ID:       domain.PlanID(id, 1),
			Task:     id,
			Summary:  "Fix nginx",
			Risk:     domain.RiskHigh,
			PlanHash: "hash-" + string(id),
		},
	}
}

func (s *fakeService) Create(_ context.Context, text string) (domain.TaskID, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("task text must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	id := domain.TaskID(strconv.Itoa(s.nextID))
	s.lastText = text
	s.tasks[id] = domain.TaskView{
		ID:        string(id),
		State:     string(domain.StateInvestigating),
		Message:   "Investigating: task " + string(id) + " is in progress",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	return id, nil
}

func (s *fakeService) List(context.Context) ([]domain.TaskView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]domain.TaskView, 0, len(s.tasks))
	for _, view := range s.tasks {
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool {
		a, _ := strconv.Atoi(views[i].ID)
		b, _ := strconv.Atoi(views[j].ID)
		return a < b
	})
	return views, nil
}

func (s *fakeService) Get(_ context.Context, id domain.TaskID) (domain.TaskView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.tasks[id]
	if !ok {
		return domain.TaskView{}, fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	return view, nil
}

func (s *fakeService) Approve(_ context.Context, id domain.TaskID, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDecisionLocked(id); err != nil {
		return err
	}
	view := s.tasks[id]
	view.State = string(domain.StateInvestigating)
	view.Message = "Investigating: task " + string(id) + " is in progress"
	if note != "" {
		view.Message += " (" + note + ")"
	}
	s.tasks[id] = view
	s.decided[id] = true
	return nil
}

func (s *fakeService) Reject(_ context.Context, id domain.TaskID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("reject reason must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDecisionLocked(id); err != nil {
		return err
	}
	view := s.tasks[id]
	view.State = string(domain.StateInvestigating)
	view.Message = "Investigating: task " + string(id) + " is in progress"
	s.tasks[id] = view
	s.decided[id] = true
	return nil
}

func (s *fakeService) checkDecisionLocked(id domain.TaskID) error {
	view, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	if s.decided[id] {
		return fmt.Errorf("decision for plan %s is already recorded", view.Plan.ID)
	}
	if view.State != string(domain.StateAwaitingApproval) {
		return fmt.Errorf("task %s is not awaiting approval (state %s)", id, view.State)
	}
	return nil
}

func (s *fakeService) Reply(_ context.Context, id domain.TaskID, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("reply text must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	switch domain.State(view.State) {
	case domain.StateAwaitingApproval:
		view.Message = "Plan ready: " + view.Plan.ID + " " + view.Plan.Summary
		s.tasks[id] = view
		return nil
	case domain.StateAwaitingReply:
		view.State = string(domain.StateInvestigating)
		view.Message = "Investigating: task " + string(id) + " is in progress"
		s.tasks[id] = view
		return nil
	default:
		return fmt.Errorf("task %s is not awaiting a reply (state %s)", id, view.State)
	}
}

func (s *fakeService) Events(_ context.Context, id domain.TaskID) (<-chan domain.TaskEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[id]; !ok {
		return nil, fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	ch := s.events[id]
	if ch == nil {
		ch = make(chan domain.TaskEvent, 8)
		s.events[id] = ch
	}
	return ch, nil
}

func (s *fakeService) EventsAfter(ctx context.Context, id domain.TaskID, _ int64) (<-chan domain.TaskEvent, error) {
	return s.Events(ctx, id)
}

func (s *fakeService) EventHistory(_ context.Context, id domain.TaskID) ([]domain.TaskEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[id]; !ok {
		return nil, fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	return append([]domain.TaskEvent(nil), s.history[id]...), nil
}

func (s *fakeService) sendEvent(id domain.TaskID, ev domain.TaskEvent) {
	s.mu.Lock()
	ch := s.events[id]
	if ch == nil {
		ch = make(chan domain.TaskEvent, 8)
		s.events[id] = ch
	}
	s.nextEv++
	ev.ID = s.nextEv
	ev.Task = id
	s.history[id] = append(s.history[id], ev)
	s.mu.Unlock()
	ch <- ev
}

func (s *fakeService) closeEvents(id domain.TaskID) {
	s.mu.Lock()
	ch := s.events[id]
	delete(s.events, id)
	s.mu.Unlock()
	close(ch)
}

func doRequest(t *testing.T, client *http.Client, method, url string, body any) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func decodeJSON(t *testing.T, resp *http.Response, dst any) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatal(err)
	}
}

func TestCreateGetAndListContract(t *testing.T) {
	svc := newFakeService()
	srv := httptest.NewServer(NewHandler(svc, Options{}))
	defer srv.Close()

	resp := doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks", map[string]string{"text": "fix nginx"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create status = %d", resp.StatusCode)
	}
	var created taskIDResponse
	decodeJSON(t, resp, &created)
	if created.ID != "1" || svc.lastText != "fix nginx" {
		t.Fatalf("create response = %+v, text = %q", created, svc.lastText)
	}

	svc.addTask("2", domain.StateAwaitingApproval)
	svc.decided["2"] = false

	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(raw), "updated_at") {
		t.Fatalf("list leaked updated_at: %s", raw)
	}
	var statuses []domain.StatusView
	if err := json.Unmarshal(raw, &statuses); err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 || statuses[0].ID != "1" || statuses[1].ID != "2" {
		t.Fatalf("list order = %+v", statuses)
	}
	if statuses[1].PlanID != "2-1" || statuses[1].PlanHash != "hash-2" || statuses[1].Risk != "high" {
		t.Fatalf("status plan fields = %+v", statuses[1])
	}
	if statuses[1].State != string(domain.StateAwaitingApproval) || statuses[1].Message == "" {
		t.Fatalf("status fields = %+v", statuses[1])
	}

	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d", resp.StatusCode)
	}
	var view domain.TaskView
	decodeJSON(t, resp, &view)
	if view.ID != "2" || view.UpdatedAt.IsZero() || view.Plan == nil || view.Plan.ID != "2-1" {
		t.Fatalf("get view = %+v", view)
	}
}

func TestDecisionValidationAndErrors(t *testing.T) {
	svc := newFakeService()
	svc.addTask("7", domain.StateAwaitingApproval)
	svc.addTask("8", domain.StateInvestigating)
	srv := httptest.NewServer(NewHandler(svc, Options{}))
	defer srv.Close()

	resp := doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks/7/approve", map[string]string{"note": "go"})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve status = %d", resp.StatusCode)
	}
	resp = doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks/7/approve", map[string]string{})
	var errBody errorResponse
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errBody.Error, "already recorded") {
		t.Fatalf("second approve = %d %q", resp.StatusCode, errBody.Error)
	}

	resp = doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks/8/reject", map[string]string{"reason": "no"})
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errBody.Error, "not awaiting approval") {
		t.Fatalf("reject non-waiting = %d %q", resp.StatusCode, errBody.Error)
	}

	resp = doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks/7/reject", map[string]string{"reason": "   "})
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusConflict || errBody.Error != "reject reason must not be empty" {
		t.Fatalf("empty reject = %d %q", resp.StatusCode, errBody.Error)
	}

	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/999", nil)
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(errBody.Error, "task not found") {
		t.Fatalf("unknown task = %d %q", resp.StatusCode, errBody.Error)
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/tasks", strings.NewReader(`{"text":"x","extra":true}`))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusBadRequest || errBody.Error == "" {
		t.Fatalf("unknown field = %d %q", resp.StatusCode, errBody.Error)
	}

	resp = doRequest(t, srv.Client(), http.MethodPost, srv.URL+"/tasks", map[string]string{"text": "  "})
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty task text = %d", resp.StatusCode)
	}
}

func TestEventHistoryEndpoint(t *testing.T) {
	svc := newFakeService()
	svc.addTask("7", domain.StateInvestigating)
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.sendEvent("7", domain.TaskEvent{TS: ts, Event: domain.EventState, State: domain.StateInvestigating})
	svc.sendEvent("7", domain.TaskEvent{TS: ts, Event: domain.EventModel, Phase: "thinking", Detail: "checking nginx"})
	srv := httptest.NewServer(NewHandler(svc, Options{}))
	defer srv.Close()

	resp := doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/7/events/history", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history status = %d", resp.StatusCode)
	}
	var body struct {
		Events []struct {
			ID     int64  `json:"id"`
			Event  string `json:"event"`
			Detail string `json:"detail"`
		} `json:"events"`
	}
	decodeJSON(t, resp, &body)
	if len(body.Events) != 2 || body.Events[0].ID != 1 || body.Events[1].ID != 2 ||
		body.Events[1].Event != domain.EventModel || body.Events[1].Detail != "checking nginx" {
		t.Fatalf("history body = %+v", body)
	}

	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/7/events?after=bad", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d", resp.StatusCode)
	}
	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/999/events/history", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown history status = %d", resp.StatusCode)
	}
}

func TestEventsStreamContract(t *testing.T) {
	svc := newFakeService()
	svc.addTask("7", domain.StateInvestigating)
	srv := httptest.NewServer(NewHandler(svc, Options{PingInterval: 10 * time.Millisecond}))
	defer srv.Close()

	resp := doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/7/events", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	go func() {
		svc.sendEvent("7", domain.TaskEvent{TS: ts, Event: domain.EventTool, Tool: "bash", Phase: "started", Status: "running"})
		svc.sendEvent("7", domain.TaskEvent{TS: ts, Event: domain.EventState, State: domain.StateDone})
		svc.closeEvents("7")
	}()
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	wantEvent := "event: state\n"
	wantData := `data: {"ts":"2026-01-02T03:04:05Z","task":"7","event":"state","state":"done"}` + "\n"
	id1 := strings.Index(text, "id: 1\n")
	id2 := strings.Index(text, "id: 2\n")
	if id1 < 0 || id2 < 0 || id1 >= id2 {
		t.Fatalf("stream ids are not monotonic in:\n%s", text)
	}
	for _, part := range []string{wantEvent, wantData} {
		if !strings.Contains(text, part) {
			t.Fatalf("stream missing %q in:\n%s", part, text)
		}
	}
	if strings.Contains(text, `"id":`) {
		t.Fatalf("event data must not contain id: %s", text)
	}

	svc2 := newFakeService()
	svc2.addTask("9", domain.StateInvestigating)
	srv2 := httptest.NewServer(NewHandler(svc2, Options{PingInterval: 10 * time.Millisecond}))
	defer srv2.Close()
	req, _ := http.NewRequest(http.MethodGet, srv2.URL+"/tasks/9/events", nil)
	ctx, cancel := context.WithCancel(context.Background())
	req = req.WithContext(ctx)
	resp, err = srv2.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(resp.Body)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("no SSE ping received")
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == ": ping\n" {
			break
		}
	}
	cancel()
	_ = resp.Body.Close()

	resp = doRequest(t, srv.Client(), http.MethodGet, srv.URL+"/tasks/999/events", nil)
	var errBody errorResponse
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("events unknown task = %d %q", resp.StatusCode, errBody.Error)
	}
}

func unixHTTPClient(socket string) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	return &http.Client{Transport: transport}
}

func TestSameChecksOverUnixAndTCP(t *testing.T) {
	svc := newFakeService()
	svc.addTask("1", domain.StateAwaitingApproval)
	svc.addTask("2", domain.StateAwaitingApproval)
	svc.addTask("3", domain.StateInvestigating)
	handler := NewHandler(svc, Options{})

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
	unixClient := unixHTTPClient(socket)
	unixURL := "http://unix"

	// Одобрение через сокет и через TCP идёт в одну службу и проверяет одно решение.
	resp := doRequest(t, unixClient, http.MethodPost, unixURL+"/tasks/1/approve", map[string]string{"note": "socket"})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unix approve status = %d", resp.StatusCode)
	}
	resp = doRequest(t, tcpServer.Client(), http.MethodPost, tcpServer.URL+"/tasks/1/approve", map[string]string{})
	var errBody errorResponse
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errBody.Error, "already recorded") {
		t.Fatalf("tcp repeated approve = %d %q", resp.StatusCode, errBody.Error)
	}

	resp = doRequest(t, tcpServer.Client(), http.MethodPost, tcpServer.URL+"/tasks/2/reject", map[string]string{"reason": "tcp"})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tcp reject status = %d", resp.StatusCode)
	}
	resp = doRequest(t, unixClient, http.MethodPost, unixURL+"/tasks/2/reject", map[string]string{"reason": "socket"})
	decodeJSON(t, resp, &errBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errBody.Error, "already recorded") {
		t.Fatalf("unix repeated reject = %d %q", resp.StatusCode, errBody.Error)
	}

	// Невалидное решение даёт одинаковый 409 на обоих слушателях.
	resp = doRequest(t, tcpServer.Client(), http.MethodPost, tcpServer.URL+"/tasks/3/approve", map[string]string{})
	var tcpErr errorResponse
	decodeJSON(t, resp, &tcpErr)
	resp = doRequest(t, unixClient, http.MethodPost, unixURL+"/tasks/3/approve", map[string]string{})
	var unixErr errorResponse
	decodeJSON(t, resp, &unixErr)
	if tcpErr.Error == "" || tcpErr.Error != unixErr.Error {
		t.Fatalf("different rejection errors: tcp=%q unix=%q", tcpErr.Error, unixErr.Error)
	}
	if resp.StatusCode != http.StatusConflict || strings.Contains(unixErr.Error, "already recorded") {
		t.Fatalf("invalid approval = %d %q", resp.StatusCode, unixErr.Error)
	}

	// Список и карточка одинаковы на обоих слушателях.
	for _, target := range []struct {
		client *http.Client
		url    string
	}{
		{tcpServer.Client(), tcpServer.URL},
		{unixClient, unixURL},
	} {
		resp = doRequest(t, target.client, http.MethodGet, target.url+"/tasks", nil)
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"id":"1"`) {
			t.Fatalf("list on %s = %d %s", target.url, resp.StatusCode, raw)
		}
	}
}

type approveOptionsFake struct {
	*fakeService
	lastOpts orchestrator.ApproveOptions
	withOpts bool
}

func (s *approveOptionsFake) ApproveWithOptions(ctx context.Context, id domain.TaskID, note string, opts orchestrator.ApproveOptions) error {
	s.mu.Lock()
	s.lastOpts = opts
	s.withOpts = true
	s.mu.Unlock()
	return s.fakeService.Approve(ctx, id, note)
}

func TestApproveAPIRejectsBackupDisableAndAcceptsDeleteAfter(t *testing.T) {
	fake := &approveOptionsFake{fakeService: newFakeService()}
	handler := NewHandler(fake, Options{})
	for _, tc := range []struct {
		name       string
		body       string
		wantDelete bool
	}{
		{"defaults", `{"note":"ok"}`, false},
		{"delete after", `{"note":"ok","delete_backup_after_verify":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake.mu.Lock()
			delete(fake.decided, "7")
			fake.mu.Unlock()
			fake.addTask("7", domain.StateAwaitingApproval)
			fake.tasks["7"] = domain.TaskView{ID: "7", State: string(domain.StateAwaitingApproval), Message: "Plan ready",
				Plan: &domain.Plan{ID: "7-1", Task: "7", PlanHash: "h"}}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/tasks/7/approve", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			fake.mu.Lock()
			opts := fake.lastOpts
			usedOpts := fake.withOpts
			fake.mu.Unlock()
			if !usedOpts {
				t.Fatal("ApproveWithOptions was not used")
			}
			if opts.DeleteBackupAfterVerify != tc.wantDelete {
				t.Fatalf("opts = %+v", opts)
			}
		})
	}
	// create_backup is no longer part of the API and must be rejected
	for _, body := range []string{
		`{"note":"ok","create_backup":false}`,
		`{"note":"ok","create_backup":true}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/tasks/7/approve", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d, want 400", body, rec.Code)
		}
	}
	// unknown field rejected strictly
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tasks/7/approve", strings.NewReader(`{"note":"x","bogus":true}`))
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", rec.Code)
	}
}
