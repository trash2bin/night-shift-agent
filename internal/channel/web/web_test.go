// web_test.go: рендер списка и карточки, формы решений и монтирование API.
package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	nextID   int
	calls    []string
	lastText string
	lastNote string
}

func newFakeService(views ...domain.TaskView) *fakeService {
	svc := &fakeService{tasks: make(map[domain.TaskID]domain.TaskView)}
	for _, view := range views {
		id := domain.TaskID(view.ID)
		svc.tasks[id] = view
		if n, err := strconv.Atoi(view.ID); err == nil && n > svc.nextID {
			svc.nextID = n
		}
	}
	return svc
}

func (s *fakeService) Create(_ context.Context, text string) (domain.TaskID, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("task text must not be empty")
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
	s.calls = append(s.calls, "approve:"+string(id)+":"+note)
	view, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	if view.State != string(domain.StateAwaitingApproval) || view.Decision != nil {
		return errors.New("task is not awaiting approval")
	}
	if view.Plan == nil {
		return errors.New("task has no current plan")
	}
	s.lastNote = note
	view.Decision = &domain.Decision{
		PlanID: view.Plan.ID, PlanHash: view.Plan.PlanHash,
		Decision: domain.DecisionApprove, Note: note,
	}
	view.State = string(domain.StateInvestigating)
	view.Message = "Investigating: task " + string(id) + " is in progress"
	s.tasks[id] = view
	return nil
}

func (s *fakeService) Reject(_ context.Context, id domain.TaskID, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "reject:"+string(id)+":"+reason)
	if strings.TrimSpace(reason) == "" {
		return errors.New("reject reason must not be empty")
	}
	view, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	if view.State != string(domain.StateAwaitingApproval) || view.Decision != nil {
		return errors.New("task is not awaiting approval")
	}
	view.Decision = &domain.Decision{
		PlanID: view.Plan.ID, PlanHash: view.Plan.PlanHash,
		Decision: domain.DecisionReject, Note: reason,
	}
	view.State = string(domain.StateInvestigating)
	s.tasks[id] = view
	return nil
}

func (s *fakeService) Reply(_ context.Context, id domain.TaskID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "reply:"+string(id)+":"+text)
	if strings.TrimSpace(text) == "" {
		return errors.New("reply text must not be empty")
	}
	view, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", orchestrator.ErrTaskNotFound, id)
	}
	switch domain.State(view.State) {
	case domain.StateAwaitingReply:
		view.State = string(domain.StateInvestigating)
		view.AwaitText = ""
		view.Message = "Investigating: task " + string(id) + " is in progress"
		s.tasks[id] = view
		return nil
	case domain.StateAwaitingApproval:
		return nil
	default:
		return fmt.Errorf("task %s is not waiting for a reply (state %s)", id, view.State)
	}
}

func samplePlanView() domain.TaskView {
	return domain.TaskView{
		ID:          "7",
		Text:        "The website is not opening",
		State:       string(domain.StateAwaitingApproval),
		Message:     "Plan ready: 7-1 Fix nginx config",
		UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		VerifyRound: 1,
		PlansCount:  1,
		Plan: &domain.Plan{
			ID:       "7-1",
			Task:     "7",
			Summary:  "Fix nginx config",
			Risk:     domain.RiskHigh,
			PlanHash: "abc123",
			Actions: []domain.Action{
				{
					Index: 1, Kind: domain.ActionKindCommand,
					Command: &domain.CommandAction{Argv: []string{"systemctl", "restart", "nginx"}, Stdin: "yes"},
					Reason:  "restart after config", Repeat: 2,
					Preview: domain.Preview{
						Rollback: "restart manually",
						RiskTags: []string{"service_restart"},
						Preconditions: []domain.Precondition{
							{Kind: "unit", Target: "nginx.service", Expected: "active", OK: true},
						},
					},
				},
				{
					Index: 2, Kind: domain.ActionKindFileWrite,
					File: &domain.FileAction{
						Path:    "/etc/nginx/nginx.conf",
						Content: "worker_processes auto;",
					},
					Reason: "fix config", Repeat: 1,
					Preview: domain.Preview{
						Diff:         "--- a/etc/nginx/nginx.conf\n+++ b/etc/nginx/nginx.conf\n@@ -1 +1 @@\n-worker_processes 1;\n+worker_processes auto;\n",
						NewFile:      false,
						SizeBefore:   128,
						SHA256Before: "deadbeef",
						Backup:       "/var/lib/agent/backups/7-1-2",
						Rollback:     "restore backup",
						RiskTags:     []string{"config_change"},
						Preconditions: []domain.Precondition{
							{Kind: "file", Target: "/etc/nginx/nginx.conf", Expected: "regular", OK: true},
						},
						ModelClaimsMismatch: []string{"size_before: model said 64, code computed 128"},
					},
				},
			},
		},
	}
}

func getBody(t *testing.T, handler http.Handler, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	return resp.Code, resp.Body.String()
}

func postForm(t *testing.T, handler http.Handler, path string, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	return resp
}

func TestListRendersStatusFields(t *testing.T) {
	planView := samplePlanView()
	reply := domain.TaskView{
		ID: "8", State: string(domain.StateAwaitingReply),
		Message: "Question: restart nginx now?", AwaitText: "restart nginx now?",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	handler := NewHandler(newFakeService(planView, reply), nil)
	status, body := getBody(t, handler, "/")
	if status != http.StatusOK {
		t.Fatalf("list status = %d", status)
	}
	for _, want := range []string{
		`<title>Tasks</title>`,
		`href="/ui/tasks/7"`, `>7<`, `awaiting_approval`, `Fix nginx config`,
		`high`,
		`awaiting_reply`, `Question: restart nginx now?`,
		`form method="post" action="/ui/tasks"`, `name="text" required`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list missing %q", want)
		}
	}
	if strings.Contains(body, "updated_at") && strings.Contains(body, "2026-01-02T03:04:05Z") == false {
		t.Fatal("list should render updated_at")
	}
}

func TestCardRendersPlanPreviewAndDecision(t *testing.T) {
	view := samplePlanView()
	view.Decision = &domain.Decision{
		PlanID: "7-1", PlanHash: "abc123", Decision: domain.DecisionApprove, Note: "go ahead",
	}
	handler := NewHandler(newFakeService(view), nil)
	status, body := getBody(t, handler, "/ui/tasks/7")
	if status != http.StatusOK {
		t.Fatalf("card status = %d", status)
	}
	text := html.UnescapeString(body)
	for _, want := range []string{
		`Task 7`, `awaiting_approval`, `Plan ready: 7-1 Fix nginx config`,
		`Fix nginx config`, `abc123`, `high`,
		`systemctl restart nginx`, `yes`, `/etc/nginx/nginx.conf`,
		`restart after config`, `service_restart`, `unit`, `nginx.service`, `unit`,
		`--- a/etc/nginx/nginx.conf`, `+worker_processes auto;`,
		`/var/lib/agent/backups/7-1-2`, `restore backup`, `config_change`,
		`>new_file<`, `>size_before<`, `>sha256_before<`, `>backup<`, `>rollback<`,
		`>risk_tags<`, `>preconditions<`, `>repeat<`,
		`model_claims_mismatch`, `size_before: model said 64, code computed 128`,
		`<h2 class="panel-title" data-i18n="decision.title">Decision</h2>`, `approve`, `go ahead`,
		`id="event-log"`, `static/app.js`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("card missing %q\n%s", want, body)
		}
	}
	if strings.Contains(body, `action="/ui/tasks/7/approve"`) {
		t.Fatal("card with recorded decision must not render approve form")
	}
}

func TestCardRendersScriptActionBody(t *testing.T) {
	view := samplePlanView()
	content := "set -eu\necho first\necho '<not-a-tag>'\necho last\n"
	view.Plan.Actions = []domain.Action{{
		Index: 1, Kind: domain.ActionKindScript,
		Script: &domain.ScriptAction{Interpreter: "bash", Content: content},
		Reason: "inspect host", Repeat: 1,
		Preview: domain.Preview{
			Rollback: "no automatic rollback: script actions are not reversed; propose a new plan",
			RiskTags: []string{"target_script"},
		},
	}}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	text := html.UnescapeString(body)
	if !strings.Contains(text, content) {
		t.Fatalf("script content is not rendered in full:\n%s", text)
	}
	for _, want := range []string{
		`data-i18n="action.script"`, `data-i18n="action.interpreter"`,
		`<code>bash</code>`, `target_script`, `data-i18n="risk.target_script"`,
		`<pre class="script-code">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("script card missing %q", want)
		}
	}
	if strings.Contains(body, "<not-a-tag>") {
		t.Fatal("script content must be HTML-escaped")
	}
	if strings.Index(body, "script-code") > strings.Index(body, "action-details") {
		t.Fatal("script content must be in the main action body, before technical details")
	}
}

func TestCardRendersExecutableWriteTagAndFullStdin(t *testing.T) {
	view := samplePlanView()
	stdin := "server {\n  listen 8080;\n  server_name example.test;\n}\nsecond line stays\n"
	view.Plan.Actions = []domain.Action{
		{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"install", "-m", "755", "/tmp/data", "/tmp/tool"}},
			Reason:  "install tool", Repeat: 1,
			Preview: domain.Preview{
				Rollback:     "remove created file /tmp/tool",
				RiskTags:     []string{"new_file", "executable_write"},
				WritePaths:   []string{"/tmp/tool"},
				ResolvedArgv: []string{"/usr/bin/install", "-m", "755", "/tmp/data", "/tmp/tool"},
				Preconditions: []domain.Precondition{
					{Kind: "writable", Target: "/tmp/tool", Expected: "writable", OK: true},
				},
			},
		},
		{
			Index: 2, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"tee", "/tmp/config"}, Stdin: stdin},
			Reason:  "write config", Repeat: 1,
			Preview: domain.Preview{
				Rollback: "no automatic rollback: command actions are not reversed; propose a new plan",
				RiskTags: []string{"new_file"},
			},
		},
	}
	handler := NewHandler(newFakeService(view), nil)
	status, body := getBody(t, handler, "/ui/tasks/7")
	if status != http.StatusOK {
		t.Fatalf("card status = %d", status)
	}
	text := html.UnescapeString(body)
	for _, want := range []string{
		`data-i18n="risk.executable_write"`,
		`data-i18n-title="risk.executable_write"`,
		`executable_write`,
		`install -m 755 /tmp/data /tmp/tool`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing %q", want)
		}
	}
	if !strings.Contains(text, "server {\n  listen 8080;\n  server_name example.test;\n}\nsecond line stays") {
		t.Fatalf("stdin was truncated or lost:\n%s", text)
	}
	if !strings.Contains(body, `<pre class="stdin">`) {
		t.Fatal("stdin must be rendered in full pre block")
	}

	status, script := getBody(t, handler, "/static/i18n.js")
	if status != http.StatusOK {
		t.Fatalf("i18n status = %d", status)
	}
	for _, want := range []string{
		`"risk.executable_write": "writes an executable file"`,
		`"risk.executable_write": "запись исполняемого файла"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("i18n missing %q", want)
		}
	}
}

func TestCardRendersDecisionForms(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`action="/ui/tasks/7/approve"`, `name="note"`,
		`action="/ui/tasks/7/reject"`, `name="reason" required`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing %q", want)
		}
	}
}

func TestCardDecisionHidesForms(t *testing.T) {
	view := samplePlanView()
	view.Decision = &domain.Decision{
		PlanID: "7-1", PlanHash: "abc123", Decision: domain.DecisionReject, Note: "not safe",
	}
	view.State = string(domain.StateInvestigating)
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	if strings.Contains(body, `action="/ui/tasks/7/reject"`) ||
		strings.Contains(body, `action="/ui/tasks/7/approve"`) {
		t.Fatal("decided task must not show decision forms")
	}
	for _, want := range []string{`reject`, `not safe`, `decision`} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing decision %q", want)
		}
	}
}

func TestCardQuestionReplyForm(t *testing.T) {
	view := domain.TaskView{
		ID: "8", State: string(domain.StateAwaitingReply),
		Message: "Question: restart nginx now?", AwaitText: "restart nginx now?",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/8")
	for _, want := range []string{
		`restart nginx now?`, `action="/ui/tasks/8/reply"`, `name="text" required`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing %q", want)
		}
	}
}

func TestCardVerdictHistoryAndRounds(t *testing.T) {
	checksFailed := []domain.Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}}
	checksPassed := []domain.Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}}
	rejected := domain.Verdict{Round: 1, OK: false, Checks: checksFailed, Remarks: "nginx still stopped"}
	accepted := domain.Verdict{Round: 2, OK: true, Checks: checksPassed}
	view := domain.TaskView{
		ID: "9", State: string(domain.StateInvestigating),
		Message:     "Investigating: task 9 is in progress",
		UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
		VerifyRound: 1, Verdict: &rejected, VerdictHistory: []domain.Verdict{rejected},
	}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/9")
	for _, want := range []string{
		`investigating`, `Round 1`, `failed`, `nginx active`, `active`,
		`data-pass="false"`, `data-i18n="verify.checkFailed">Failed</span>`, `nginx still stopped`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rejected card missing %q", want)
		}
	}

	done := view
	done.ID, done.State = "10", string(domain.StateDone)
	done.Message = "Done: verify passed (1 checks)"
	done.VerifyRound = 2
	done.Verdict = &accepted
	done.VerdictHistory = []domain.Verdict{rejected, accepted}
	handler = NewHandler(newFakeService(done), nil)
	_, body = getBody(t, handler, "/ui/tasks/10")
	for _, want := range []string{
		`done`, `Round 1`, `failed`, `Round 2`, `passed`,
		`nginx still stopped`, `data-pass="true"`, `data-i18n="verify.checkPassed">Passed</span>`, `Passed checks: 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("done card missing %q", want)
		}
	}

	legacy := view
	legacy.ID = "11"
	legacy.VerdictHistory = nil
	handler = NewHandler(newFakeService(legacy), nil)
	_, body = getBody(t, handler, "/ui/tasks/11")
	if !strings.Contains(body, "Round 1") || !strings.Contains(body, "nginx still stopped") {
		t.Fatal("card must fall back to the last verdict without history")
	}
}

func TestFormatCostUsesRegistryCurrency(t *testing.T) {
	for _, tc := range []struct {
		cost     float64
		currency string
		want     string
	}{
		{0.0123, "RUB", "0.0123\u00a0₽"},
		{0.0123, "usd", "$0.0123"},
		{0.0123, "EUR", "€0.0123"},
		{0.0123, "", "0.0123"},
		{0.0123, "KZT", "0.0123 KZT"},
	} {
		if got := formatCost(tc.cost, tc.currency); got != tc.want {
			t.Errorf("formatCost(%v, %q) = %q, want %q", tc.cost, tc.currency, got, tc.want)
		}
	}
}

func TestLiveTracePageAndRailLink(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	status, body := getBody(t, handler, "/ui/tasks/7/live")
	if status != http.StatusOK {
		t.Fatalf("live page status = %d", status)
	}
	for _, want := range []string{
		`id="live-page"`, `data-task-id="7"`, `id="trace-log"`,
		`id="trace-follow"`, `data-trace-filter="model"`,
		`class="workflow-panel"`, `src="/static/trace.js"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("live page missing %q", want)
		}
	}
	_, card := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`href="/ui/tasks/7/live"`, `id="usage"`, `id="usage" data-currency="" hidden`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("task card missing live hook %q", want)
		}
	}
}

func TestCardShowsPersistedUsage(t *testing.T) {
	view := samplePlanView()
	view.Usage = &domain.Usage{
		InputTokens: 101, OutputTokens: 202, Cost: 0.0123, Currency: "RUB", Turns: 4, ToolCalls: 5,
	}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`data-usage="input">101<`,
		`data-usage="output">202<`,
		"data-usage=\"cost\">0.0123\u00a0₽<",
		`data-usage="turns">4<`,
		`data-usage="tools">5<`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing persisted usage %q", want)
		}
	}
}

func TestCardShowsTaskTextWorkflowAndActionCards(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`The website is not opening`,
		`data-stage="investigate" data-status="done"`,
		`data-stage="approval" data-status="current"`,
		`Review plan 7-1 and approve or reject it below`,
		`Nothing changes on the server until you approve`,
		`<ol class="action-list">`,
		`<li class="action-card" data-index="1">`,
		`<pre class="command-code">systemctl restart nginx</pre>`,
		`<p class="action-reason">restart after config</p>`,
		`class="precond-item" data-ok="true"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing %q", want)
		}
	}
}

func TestListGroupsTasksByAttention(t *testing.T) {
	views := []domain.TaskView{
		{ID: "1", Text: "Old done task", State: string(domain.StateDone), Message: "Done: verify passed (1 checks)", UpdatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{ID: "2", Text: "Site down", State: string(domain.StateAwaitingApproval), Message: "Plan ready: 2-1 Restart nginx", UpdatedAt: time.Date(2026, 1, 2, 3, 4, 10, 0, time.UTC)},
		{ID: "3", Text: "Check logs", State: string(domain.StateInvestigating), Message: "Investigating: task 3 is in progress", UpdatedAt: time.Date(2026, 1, 2, 3, 4, 12, 0, time.UTC)},
	}
	handler := NewHandler(newFakeService(views...), nil)
	_, body := getBody(t, handler, "/")
	for _, want := range []string{
		`id="task-list"`, `data-group="attention"`, `data-group="active"`, `data-group="closed"`,
		`Needs your attention`, `In progress`, `Finished`,
		`Site down`, `Check logs`, `Old done task`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list missing %q", want)
		}
	}
	attention := strings.Index(body, `data-group="attention"`)
	active := strings.Index(body, `data-group="active"`)
	closed := strings.Index(body, `data-group="closed"`)
	if !(attention >= 0 && attention < active && active < closed) {
		t.Fatalf("groups out of order: attention=%d active=%d closed=%d", attention, active, closed)
	}
}

func TestFormsCallServiceAndRedirect(t *testing.T) {
	svc := newFakeService(samplePlanView())
	handler := NewHandler(svc, nil)

	resp := postForm(t, handler, "/ui/tasks/7/approve", url.Values{"note": {"go ahead"}})
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/ui/tasks/7" {
		t.Fatalf("approve = %d location %q", resp.Code, resp.Header().Get("Location"))
	}
	if svc.lastNote != "go ahead" {
		t.Fatalf("approved note = %q", svc.lastNote)
	}
	if got := svc.calls[len(svc.calls)-1]; got != "approve:7:go ahead" {
		t.Fatalf("service call = %q", got)
	}

	replySvc := newFakeService(domain.TaskView{
		ID: "8", State: string(domain.StateAwaitingReply), Message: "Question: ok?",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	})
	replyHandler := NewHandler(replySvc, nil)
	resp = postForm(t, replyHandler, "/ui/tasks/8/reply", url.Values{"text": {"yes"}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("reply status = %d body=%s", resp.Code, resp.Body.String())
	}
	if got := replySvc.calls[len(replySvc.calls)-1]; got != "reply:8:yes" {
		t.Fatalf("reply call = %q", got)
	}
}

func TestRejectWithoutReasonDoesNotMutate(t *testing.T) {
	svc := newFakeService(samplePlanView())
	handler := NewHandler(svc, nil)
	resp := postForm(t, handler, "/ui/tasks/7/reject", url.Values{"reason": {"   "}})
	if resp.Code != http.StatusConflict {
		t.Fatalf("empty reject status = %d", resp.Code)
	}
	if !strings.Contains(resp.Body.String(), "reject reason must not be empty") {
		t.Fatalf("empty reject body missing error: %s", resp.Body.String())
	}
	view, err := svc.Get(context.Background(), "7")
	if err != nil {
		t.Fatal(err)
	}
	if view.State != string(domain.StateAwaitingApproval) || view.Decision != nil {
		t.Fatalf("state mutated on empty reject: %+v", view)
	}
	_, page := getBody(t, handler, "/ui/tasks/7")
	if !strings.Contains(page, `name="reason" required`) {
		t.Fatal("reject form must require a reason")
	}

	resp = postForm(t, handler, "/ui/tasks/7/reject", url.Values{"reason": {"too risky"}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("reject status = %d body=%s", resp.Code, resp.Body.String())
	}
	view, _ = svc.Get(context.Background(), "7")
	if view.Decision == nil || view.Decision.Decision != domain.DecisionReject ||
		view.Decision.Note != "too risky" {
		t.Fatalf("reject decision = %+v", view.Decision)
	}
}

func TestCreateTaskRedirectsAndValidates(t *testing.T) {
	svc := newFakeService()
	handler := NewHandler(svc, nil)
	resp := postForm(t, handler, "/ui/tasks", url.Values{"text": {"fix nginx"}})
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/ui/tasks/1" {
		t.Fatalf("create = %d location %q", resp.Code, resp.Header().Get("Location"))
	}
	if svc.lastText != "fix nginx" {
		t.Fatalf("created text = %q", svc.lastText)
	}
	resp = postForm(t, handler, "/ui/tasks", url.Values{"text": {"  "}})
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "task text must not be empty") {
		t.Fatalf("empty create = %d body=%s", resp.Code, resp.Body.String())
	}
}

func TestUnknownTaskIsNotFound(t *testing.T) {
	handler := NewHandler(newFakeService(), nil)
	if status, _ := getBody(t, handler, "/ui/tasks/999"); status != http.StatusNotFound {
		t.Fatalf("unknown card status = %d", status)
	}
	resp := postForm(t, handler, "/ui/tasks/999/approve", url.Values{"note": {"x"}})
	if resp.Code != http.StatusNotFound {
		t.Fatalf("unknown approve status = %d", resp.Code)
	}
}

func TestStaticAndAPIMount(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"api":%q}`, r.URL.Path)
	})
	handler := NewHandler(newFakeService(samplePlanView()), api)

	status, body := getBody(t, handler, "/tasks")
	if status != http.StatusOK || body != `{"api":"/tasks"}` {
		t.Fatalf("api /tasks = %d %q", status, body)
	}
	status, body = getBody(t, handler, "/tasks/7/events")
	if status != http.StatusOK || body != `{"api":"/tasks/7/events"}` {
		t.Fatalf("api subpath = %d %q", status, body)
	}
	status, body = getBody(t, handler, "/static/app.js")
	if status != http.StatusOK || !strings.Contains(body, "EventSource") ||
		!strings.Contains(body, "exit_code") || !strings.Contains(body, "budget") ||
		!strings.Contains(body, `fetch("/tasks/"`) || !strings.Contains(body, `"Accept": "application/json"`) {
		t.Fatalf("app.js = %d missing stream fields", status)
	}
	status, _ = getBody(t, handler, "/static/app.css")
	if status != http.StatusOK {
		t.Fatalf("app.css status = %d", status)
	}
}

func TestThemeBootToggleAndLocalAssets(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	for _, path := range []string{"/", "/ui/tasks/7"} {
		status, body := getBody(t, handler, path)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d", path, status)
		}
		for _, want := range []string{
			`<meta name="color-scheme" content="light dark">`,
			`rel="icon"`, `/static/favicon.svg`,
			`id="theme-toggle"`, `aria-label=`, `aria-pressed=`,
			`night-shift-theme`, `localStorage`,
			`/static/tokens.css`, `/static/app.css`, `/static/i18n.js`, `/static/theme.js`,
			`/static/list.js`, `/static/app.js`, `id="lang-toggle"`, `night-shift-lang`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		for _, forbidden := range []string{"http://", "https://", "//fonts.", "@import"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s must not reference external resource %q", path, forbidden)
			}
		}
	}

	status, tokens := getBody(t, handler, "/static/tokens.css")
	if status != http.StatusOK || !strings.Contains(tokens, "color-scheme: light dark") ||
		!strings.Contains(tokens, "light-dark(") || !strings.Contains(tokens, `data-theme="dark"`) ||
		strings.Contains(tokens, "http://") || strings.Contains(tokens, "https://") {
		t.Fatalf("tokens.css = %d, missing local dual-theme tokens", status)
	}
	status, themeJS := getBody(t, handler, "/static/theme.js")
	if status != http.StatusOK || !strings.Contains(themeJS, "night-shift-theme") ||
		!strings.Contains(themeJS, "localStorage") ||
		!strings.Contains(themeJS, "prefers-color-scheme") ||
		!strings.Contains(themeJS, "theme-toggle") {
		t.Fatalf("theme.js = %d, missing theme toggle logic", status)
	}
	for _, name := range []string{"tokens.css", "app.css", "i18n.js", "theme.js", "list.js", "app.js", "favicon.svg"} {
		if status, _ := getBody(t, handler, "/static/"+name); status != http.StatusOK {
			t.Errorf("/static/%s status = %d", name, status)
		}
	}
}

func TestWebHooksForLiveUpdates(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	_, list := getBody(t, handler, "/")
	for _, want := range []string{`id="task-list"`, `id="refresh-list"`} {
		if !strings.Contains(list, want) {
			t.Errorf("list missing %q", want)
		}
	}
	_, card := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`id="task-card"`, `data-task-id="7"`, `data-state="awaiting_approval"`,
		`id="task-state"`, `id="task-message"`, `id="event-log"`,
		`id="usage"`, `id="limits"`, `id="stream-status"`,
		`class="event-empty"`,
		`method="post" action="/ui/tasks/7/approve"`,
		`method="post" action="/ui/tasks/7/reject"`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("card missing hook %q", want)
		}
	}
	status, listJS := getBody(t, handler, "/static/list.js")
	if status != http.StatusOK || !strings.Contains(listJS, `"task-list"`) ||
		!strings.Contains(listJS, `"refresh-list"`) {
		t.Fatalf("list.js = %d, missing list refresh hooks", status)
	}
	status, traceJS := getBody(t, handler, "/static/trace.js")
	if status != http.StatusOK {
		t.Fatalf("trace.js status = %d", status)
	}
	for _, want := range []string{
		`events/history`, `trace-log`, `trace-follow`, `EventSource`, `after=`, `model`,
		`stdout`, `stderr`, `data-trace-filter`,
	} {
		if !strings.Contains(traceJS, want) {
			t.Errorf("trace.js missing %q", want)
		}
	}
	_, appJS := getBody(t, handler, "/static/app.js")
	for _, want := range []string{
		`/tasks/`, `EventSource`, `exit_code`, `budget`, `input_tokens`, `output_tokens`,
		`formatCost`, `currency`, `turns`, `tool_calls`, `warning_code`, `/ui/tasks/`, `polling`,
		`.event-empty`, `events/history`,
	} {
		if !strings.Contains(appJS, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
}

func TestCardStylesDoNotInheritPreWrap(t *testing.T) {
	handler := NewHandler(newFakeService(samplePlanView()), nil)
	status, css := getBody(t, handler, "/static/app.css")
	if status != http.StatusOK {
		t.Fatalf("app.css status = %d", status)
	}
	// A blanket pre-wrap on definition values renders template indentation inside
	// nested lists and tables as blank lines, so it must stay on leaf text classes.
	for block := range strings.SplitSeq(css, "}") {
		selector, body, ok := strings.Cut(block, "{")
		if !ok || !strings.Contains(body, "white-space: pre-wrap") {
			continue
		}
		if strings.Contains(selector, "dd") || strings.Contains(selector, ".stat") {
			t.Errorf("pre-wrap on %q would inherit into nested markup", strings.TrimSpace(selector))
		}
	}
	if !strings.Contains(css, ".prewrap") {
		t.Error("app.css missing .prewrap utility for multi-line text values")
	}
}

func TestSQLAffectedRowsMetaLineFitsLongLocalizedLabel(t *testing.T) {
	handler := NewHandler(newFakeService(sqlPlanView("7")), nil)
	_, card := getBody(t, handler, "/ui/tasks/7")
	want := `<div class="meta-line"><span class="field-label" data-i18n="action.affectedRows">rows_affected</span> <span class="num" data-rows-affected="5">5</span></div>`
	if !strings.Contains(card, want) {
		t.Fatalf("sql preview meta-line changed, want %q", want)
	}
	_, i18nJS := getBody(t, handler, "/static/i18n.js")
	if !strings.Contains(i18nJS, `"action.affectedRows": "затрагивается строк"`) {
		t.Fatal("i18n.js missing ru label for action.affectedRows")
	}

	status, css := getBody(t, handler, "/static/app.css")
	if status != http.StatusOK {
		t.Fatalf("app.css status = %d", status)
	}
	// A fixed narrow label column lets long localized labels (ru) overflow onto the value,
	// while a content-sized column with the 4.75rem floor keeps values aligned.
	const track = "grid-template-columns: minmax(4.75rem, max-content) minmax(0, 1fr)"
	var selectors string
	for block := range strings.SplitSeq(css, "}") {
		selector, body, ok := strings.Cut(block, "{")
		if ok && strings.Contains(body, track) {
			selectors += selector
		}
	}
	for _, want := range []string{".meta-line", ".meta-row", ".kv-row"} {
		if !strings.Contains(selectors, want) {
			t.Errorf("app.css %q rule does not cover %s label column", track, want)
		}
	}
}

func TestCardEscapesModelText(t *testing.T) {
	view := samplePlanView()
	view.Plan.Summary = `<script>alert(1)</script>`
	view.Plan.Actions[0].Reason = `"><img src=x onerror=alert(1)>`
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	if strings.Contains(body, "<script>alert(1)</script>") ||
		strings.Contains(body, `<img src=x onerror=alert(1)>`) {
		t.Fatal("card rendered unescaped model text")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("escaped summary missing")
	}
}

func TestCardSensitiveReadWarningAndLocale(t *testing.T) {
	view := samplePlanView()
	view.Plan.Actions = []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"cat", ".env"}},
		Reason:  "inspect environment", Repeat: 1,
		Preview: domain.Preview{
			Rollback:       "no automatic rollback: command actions are not reversed; propose a new plan",
			RiskTags:       []string{"secret_read"},
			SensitiveReads: []string{".env"},
			ResolvedArgv:   []string{"/usr/bin/cat", ".env"},
		},
	}}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	for _, want := range []string{
		`data-i18n="risk.secret_read"`,
		`class="warning sensitive-read-warning"`,
		`data-sensitive-reads=".env"`,
		`<code>.env</code>`,
		`data-i18n="action.sensitiveReadWarning"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing sensitive read marker %q\n%s", want, body)
		}
	}
	if strings.Index(body, "sensitive-read-warning") > strings.Index(body, `action="/ui/tasks/7/approve"`) {
		t.Fatal("sensitive read warning must be shown before the approve button")
	}
	if strings.Contains(body, "SECRET") {
		t.Fatal("sensitive read content leaked to card")
	}
	_, script := getBody(t, handler, "/static/i18n.js")
	for _, want := range []string{
		`"risk.secret_read": "reads a sensitive file"`,
		`"risk.secret_read": "чтение чувствительного файла"`,
		`"action.sensitiveReadWarning": "This action reads a sensitive file. Its content is not shown here."`,
		`"action.sensitiveReadWarning": "Это действие читает чувствительный файл. Его содержимое здесь не показывается."`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("i18n missing %q", want)
		}
	}
}

func TestCardRendersCommandBackupsRollbackAndSensitiveRedaction(t *testing.T) {
	t.Run("command backups and diff", func(t *testing.T) {
		view := samplePlanView()
		targetPath := "/etc/nginx/conf.d/site.conf"
		backupPath := "/var/lib/agent/backups/7/1/1/1/original"
		view.Plan.Actions = []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"sudo", "-n", "tee", targetPath}, Stdin: "listen 8080;\n"},
			Reason:  "update config", Repeat: 1,
			Preview: domain.Preview{
				Diff:     "--- a/etc/nginx/conf.d/site.conf\n+++ b/etc/nginx/conf.d/site.conf\n@@ -1 +1 @@\n-listen 80;\n+listen 8080;\n",
				Rollback: "no automatic rollback: command actions are not reversed; propose a new plan\nrestore " + targetPath + " from backup " + backupPath,
				Backups: []domain.BackupPreview{{
					Target: targetPath, Backup: backupPath, SizeBefore: 11, SHA256Before: "abc",
				}},
				RiskTags: []string{"config_write", "file_overwrite"},
			},
		}}
		handler := NewHandler(newFakeService(view), nil)
		_, body := getBody(t, handler, "/ui/tasks/7")
		text := html.UnescapeString(body)
		for _, want := range []string{
			`data-i18n="action.backup"`, `class="meta-line backup-list"`,
			`data-backup-target="/etc/nginx/conf.d/site.conf"`,
			`/var/lib/agent/backups/7/1/1/1/original`,
			`-listen 80;`, `+listen 8080;`, `restore /etc/nginx/conf.d/site.conf from backup /var/lib/agent/backups/7/1/1/1/original`,
			`data-i18n="action.rollback"`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("card missing %q\n%s", want, body)
			}
		}
		if strings.Index(body, backupPath) > strings.Index(body, `action="/ui/tasks/7/approve"`) {
			t.Fatal("backup path must be rendered before approve button")
		}
		_, script := getBody(t, handler, "/static/i18n.js")
		for _, want := range []string{
			`"action.backup": "backup"`, `"action.backup": "бэкап"`,
			`"action.rollback": "rollback"`, `"action.rollback": "откат"`,
		} {
			if !strings.Contains(script, want) {
				t.Fatalf("i18n missing %q", want)
			}
		}
	})

	t.Run("sensitive command backup hides old secret", func(t *testing.T) {
		view := samplePlanView()
		targetPath := "/tmp/.env"
		backupPath := "/var/lib/agent/backups/7/1/1/1/original"
		view.Plan.Actions = []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"sudo", "-n", "tee", targetPath}, Stdin: "TOKEN=new\n"},
			Reason:  "update env", Repeat: 1,
			Preview: domain.Preview{
				Diff:           "--- a/tmp/.env\n+++ b/tmp/.env\n@@ -0,0 +1 @@\n+TOKEN=new\n",
				Rollback:       "diff unavailable without executing the command\nrestore " + targetPath + " from backup " + backupPath,
				Backups:        []domain.BackupPreview{{Target: targetPath, Backup: backupPath, SizeBefore: 15, SHA256Before: "def"}},
				RiskTags:       []string{"secret_read", "file_overwrite"},
				SensitiveReads: []string{targetPath},
			},
		}}
		handler := NewHandler(newFakeService(view), nil)
		_, body := getBody(t, handler, "/ui/tasks/7")
		text := html.UnescapeString(body)
		for _, want := range []string{
			backupPath, `data-i18n="risk.secret_read"`, `class="warning sensitive-read-warning"`,
			`data-i18n="action.sensitiveReadWarning"`, `+TOKEN=new`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("sensitive card missing %q", want)
			}
		}
		if strings.Contains(body, "old-secret") || strings.Contains(body, "TOKEN=old") {
			t.Fatal("old secret leaked into card")
		}
		if strings.Index(body, backupPath) > strings.Index(body, `action="/ui/tasks/7/approve"`) {
			t.Fatal("sensitive backup path must be before approve button")
		}
	})
}

func TestCardVerdictOutcomesAndLegacyRendering(t *testing.T) {
	cases := []struct {
		name         string
		failed       domain.FailureReason
		outcome      domain.VerdictOutcome
		wantOutcome  string
		wantBadgeKey string
	}{
		{"unachievable", domain.FailureUnachievable, domain.VerdictOutcomeUnachievable, "unachievable", "verify.unachievable"},
		{"refused", domain.FailureRefused, domain.VerdictOutcomeRefused, "refused", "verify.refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := domain.Verdict{
				Round: 1, OK: false, Outcome: tc.outcome, Remarks: "facts",
				Checks: []domain.Check{{Name: "fact", Expected: "ok", Actual: "no", Pass: false}},
			}
			view := domain.TaskView{
				ID: "12", State: string(domain.StateFailed), Failed: string(tc.failed),
				FailedFrom:  string(domain.StateVerifying),
				Message:     "Failed: " + string(tc.failed),
				UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
				VerifyRound: 1, Verdict: &verdict, VerdictHistory: []domain.Verdict{verdict},
			}
			handler := NewHandler(newFakeService(view), nil)
			_, body := getBody(t, handler, "/ui/tasks/12")
			for _, want := range []string{
				`data-outcome="` + tc.wantOutcome + `"`,
				`data-i18n="` + tc.wantBadgeKey + `"`,
				`Failed: ` + string(tc.failed),
				string(tc.failed),
			} {
				if !strings.Contains(body, want) {
					t.Errorf("card missing %q\n%s", want, body)
				}
			}
			if strings.Contains(body, `data-i18n="outcome.failed"`) {
				t.Fatal("terminal outcome rendered as ordinary failed")
			}
		})
	}

	legacy := domain.Verdict{Round: 1, OK: false, Remarks: "ordinary failure"}
	view := domain.TaskView{
		ID: "13", State: string(domain.StateInvestigating),
		Message:     "Investigating: task 13 is in progress",
		UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		VerifyRound: 1, Verdict: &legacy, VerdictHistory: []domain.Verdict{legacy},
	}
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/13")
	for _, want := range []string{`data-outcome="failed"`, `data-i18n="verify.failed"`, `Round 1`} {
		if !strings.Contains(body, want) {
			t.Errorf("legacy card missing %q\n%s", want, body)
		}
	}
}

func TestListAndLiveShowTerminalOutcomes(t *testing.T) {
	unachievable := domain.Verdict{Round: 1, OK: false, Outcome: domain.VerdictOutcomeUnachievable, Remarks: "facts"}
	views := []domain.TaskView{
		{
			ID: "21", Text: "impossible", State: string(domain.StateFailed),
			Failed: string(domain.FailureUnachievable), Message: "Failed: unachievable",
			UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
			VerifyRound: 1, Verdict: &unachievable, VerdictHistory: []domain.Verdict{unachievable},
		},
		{
			ID: "22", Text: "refused", State: string(domain.StateFailed),
			Failed: string(domain.FailureRefused), Message: "Failed: refused",
			UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 7, 0, time.UTC),
			VerifyRound: 1,
			Verdict:     &domain.Verdict{Round: 1, OK: false, Outcome: domain.VerdictOutcomeRefused, Remarks: "no"},
		},
	}
	handler := NewHandler(newFakeService(views...), nil)
	_, list := getBody(t, handler, "/")
	for _, want := range []string{
		`data-i18n="verify.unachievable"`, `data-i18n="verify.refused"`,
		`data-outcome="unachievable"`, `data-outcome="refused"`,
		`<code>unachievable</code>`, `<code>refused</code>`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("list missing %q\n%s", want, list)
		}
	}
	for _, tc := range []struct {
		id      string
		outcome string
		label   string
	}{
		{"21", "unachievable", "Failed: unachievable"},
		{"22", "refused", "Failed: refused"},
	} {
		_, live := getBody(t, handler, "/ui/tasks/"+tc.id+"/live")
		for _, want := range []string{
			`id="trace-outcome"`, `data-outcome="` + tc.outcome + `"`,
			`data-i18n="verify.` + tc.outcome + `"`, tc.label,
		} {
			if !strings.Contains(live, want) {
				t.Errorf("live %s missing %q\n%s", tc.id, want, live)
			}
		}
	}
	_, script := getBody(t, handler, "/static/i18n.js")
	for _, want := range []string{
		`"verify.unachievable": "! Unachievable"`,
		`"verify.unachievable": "! Невыполнимо"`,
		`"verify.refused": "× Refused"`,
		`"verify.refused": "× Отказ модели"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("i18n missing %q", want)
		}
	}
	_, appJS := getBody(t, handler, "/static/app.js")
	if !strings.Contains(appJS, "verdict.outcome") || !strings.Contains(appJS, "outcome=") {
		t.Fatal("app.js does not render verify outcome")
	}
	_, traceJS := getBody(t, handler, "/static/trace.js")
	if !strings.Contains(traceJS, "verdict.outcome") || !strings.Contains(traceJS, `data-outcome`) {
		t.Fatal("trace.js does not render verify outcome")
	}
	for _, want := range []string{
		`"trace-outcome"`, `function updateOutcome`, `view.failed`,
		`existing.setAttribute("data-outcome", outcome)`, `updateOutcome(view)`,
	} {
		if !strings.Contains(traceJS, want) {
			t.Errorf("trace.js does not update live outcome badge on sync: missing %q", want)
		}
	}
}

type webApproveOptionsFake struct {
	*fakeService
	lastOpts orchestrator.ApproveOptions
	calls    int
}

func (s *webApproveOptionsFake) ApproveWithOptions(ctx context.Context, id domain.TaskID, note string, opts orchestrator.ApproveOptions) error {
	s.mu.Lock()
	s.lastOpts = opts
	s.calls++
	s.mu.Unlock()
	return s.fakeService.Approve(ctx, id, note)
}

func sqlPlanView(id string) domain.TaskView {
	return domain.TaskView{
		ID: id, State: string(domain.StateAwaitingApproval), Message: "Plan ready: " + id + "-1 delete test users",
		UpdatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), PlansCount: 1,
		Plan: &domain.Plan{
			ID: id + "-1", Task: domain.TaskID(id), Summary: "delete test users", Risk: domain.RiskHigh,
			PlanHash: strings.Repeat("a", 64),
			Actions: []domain.Action{{
				Index: 1, Kind: domain.ActionKindSQLExec, Reason: "delete test users", Repeat: 1,
				SQL: &domain.SQLAction{Database: "app", SQL: "DELETE FROM users WHERE is_test = true"},
				Preview: domain.Preview{
					Backup:              "/var/lib/agent/backups/7/db/7-1/app/localhost-5432.dump",
					Rollback:            "restore database app manually from backup; sequences are not rolled back; cascade deletes affect public.ledger_entries",
					RiskTags:            []string{"data_write"},
					ModelClaimsMismatch: []string{},
					SQL: &domain.SQLPreview{
						Database: "app", Statement: "delete", RowsAffected: 5,
						UndoLog:     "/var/lib/agent/backups/7/db/7-1/app/undo-1.jsonl",
						UndoPending: "/var/lib/agent/backups/7/db/7-1/app/undo-1.jsonl.pending",
						Tables: []domain.SQLTablePreview{
							{Table: "public.users", Kind: "target", PrimaryKey: []string{"id"}, RowsAffected: 2,
								PKs: []map[string]any{{"id": "1"}, {"id": "2"}}, Fingerprint: "fpusers",
								Examples: []map[string]any{{"id": "1", "name": "alice"}}},
							{Table: "public.ledger_entries", Kind: "cascade", PrimaryKey: []string{"id"}, RowsAffected: 3,
								PKs: []map[string]any{{"id": "10"}}, Fingerprint: "fpledger",
								Examples: []map[string]any{{"id": "10", "user_id": "1"}}},
						},
					},
				},
			}},
		},
	}
}

func TestWebSQLPlanCardShowsDataPreviewAndMandatoryBackup(t *testing.T) {
	fake := &webApproveOptionsFake{fakeService: newFakeService(sqlPlanView("7"))}
	server := httptest.NewServer(NewHandler(fake, nil))
	defer server.Close()
	body := fetch(t, server.URL+"/ui/tasks/7")
	for _, want := range []string{
		"DELETE FROM users WHERE is_test = true", "app", "public.users", "public.ledger_entries",
		"data_write", "fpusers", "alice", "2", "5", "undo-1.jsonl", "sequences are not rolled back",
		"name=\"delete_backup_after_verify\"",
		"data-i18n=\"action.backupRequired\"", "data-i18n=\"action.backupDeleteAfterVerify\"",
		"/var/lib/agent/backups/7/db/7-1/app/localhost-5432.dump",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card missing %q", want)
		}
	}
	if strings.Contains(body, `name="create_backup"`) || strings.Contains(body, "no-db-backup") {
		t.Fatal("card must not offer disabling the mandatory database backup")
	}
	// delete checkbox is unchecked by default
	if strings.Contains(body, `name="delete_backup_after_verify" value="true" checked`) {
		t.Fatal("delete after verify checkbox must be unchecked by default")
	}
}

func TestWebApproveFormBackupValues(t *testing.T) {
	cases := []struct {
		name       string
		form       url.Values
		wantDelete bool
	}{
		{"default form", url.Values{"note": {"ok"}}, false},
		{"delete checked", url.Values{"note": {"ok"}, "delete_backup_after_verify": {"false", "true"}}, true},
		{"legacy create_backup ignored", url.Values{"note": {"ok"}, "create_backup": {"false"}, "delete_backup_after_verify": {"false"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &webApproveOptionsFake{fakeService: newFakeService(sqlPlanView("7"))}
			server := httptest.NewServer(NewHandler(fake, nil))
			defer server.Close()
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := client.PostForm(server.URL+"/ui/tasks/7/approve", tc.form)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			fake.mu.Lock()
			opts := fake.lastOpts
			calls := fake.calls
			fake.mu.Unlock()
			if calls != 1 {
				t.Fatalf("ApproveWithOptions calls = %d", calls)
			}
			if opts.DeleteBackupAfterVerify != tc.wantDelete {
				t.Fatalf("opts = %+v", opts)
			}
		})
	}
	// non-SQL plan ignores flags and does not render backup options
	view := domain.TaskView{
		ID: "9", State: string(domain.StateAwaitingApproval), Message: "Plan ready", UpdatedAt: time.Now(), PlansCount: 1,
		Plan: &domain.Plan{ID: "9-1", Task: "9", Summary: "cmd", Risk: domain.RiskLow, PlanHash: "h",
			Actions: []domain.Action{{Index: 1, Kind: domain.ActionKindCommand, Command: &domain.CommandAction{Argv: []string{"ls"}}, Repeat: 1}}},
	}
	fake := &webApproveOptionsFake{fakeService: newFakeService(view)}
	server := httptest.NewServer(NewHandler(fake, nil))
	defer server.Close()
	body := fetch(t, server.URL+"/ui/tasks/9")
	if strings.Contains(body, `name="delete_backup_after_verify"`) || strings.Contains(body, `name="create_backup"`) {
		t.Fatal("non-SQL plan shows database backup options")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(server.URL+"/ui/tasks/9/approve", url.Values{"note": {"x"}, "delete_backup_after_verify": {"true"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	fake.mu.Lock()
	opts := fake.lastOpts
	fake.mu.Unlock()
	if opts.DeleteBackupAfterVerify {
		t.Fatalf("non-SQL plan passed backup opts: %+v", opts)
	}
}

func fetch(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCardShowsFullLongPlanSummary(t *testing.T) {
	view := samplePlanView()
	summary := strings.Repeat("s", 496)
	view.Plan.Summary = summary
	view.Message = "Plan ready: 7-1 " + summary
	handler := NewHandler(newFakeService(view), nil)
	_, body := getBody(t, handler, "/ui/tasks/7")
	if !strings.Contains(body, summary) {
		t.Fatal("card truncated a 496-rune plan summary")
	}
}
