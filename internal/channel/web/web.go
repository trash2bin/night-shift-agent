// web.go: HTML-обработчики списка задач, карточки, форм решений и статики.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
)

const maxFormBodyBytes = 1 << 20

//go:embed templates/*.html static/*
var assets embed.FS

// часть фасада задач, нужная веб-каналу; её реализует orchestrator.Service.
type Service interface {
	Create(ctx context.Context, text string) (domain.TaskID, error)
	List(ctx context.Context) ([]domain.TaskView, error)
	Get(ctx context.Context, id domain.TaskID) (domain.TaskView, error)
	Approve(ctx context.Context, id domain.TaskID, note string) error
	Reject(ctx context.Context, id domain.TaskID, reason string) error
	Reply(ctx context.Context, id domain.TaskID, text string) error
}

type handler struct {
	service   Service
	admin     Admin
	listTmpl  *template.Template
	taskTmpl  *template.Template
	liveTmpl  *template.Template
	adminTmpl *template.Template
	staticFS  http.Handler
}

type listPage struct {
	Title     string
	Attention []domain.TaskView
	Active    []domain.TaskView
	Closed    []domain.TaskView
	Total     int
	Error     string
}

type stageView struct {
	Key   string
	Label string
	State string
}

type cardPage struct {
	Title        string
	View         domain.TaskView
	Rounds       []domain.Verdict
	Stages       []stageView
	CurrentStage stageView
	NextStep     string
	NextTone     string
	NextKind     string
	Error        string
	HasSQLPlan   bool
}

// NewHandler собирает веб-маршруты и монтирует переданный HTTP/JSON API под /tasks.
func NewHandler(service Service, api http.Handler, admins ...Admin) http.Handler {
	if service == nil {
		panic("web: task service is required")
	}
	var admin Admin
	if len(admins) > 0 {
		admin = admins[0]
	}
	funcs := template.FuncMap{
		"join":        strings.Join,
		"timeDisplay": timeDisplay,
		"formatCost":  formatCost,
		"shortHash": func(value string) string {
			if len(value) > 12 {
				return value[:12] + "…"
			}
			return value
		},
		"toJSON": func(value any) string {
			data, err := json.Marshal(value)
			if err != nil {
				return ""
			}
			return string(data)
		},
	}
	listTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/list.html"))
	taskTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/task.html"))
	liveTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/live.html"))
	adminTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/admin.html"))
	staticRoot, err := fs.Sub(assets, "static")
	if err != nil {
		panic(fmt.Sprintf("web: static assets: %v", err))
	}
	h := &handler{
		service:   service,
		admin:     admin,
		listTmpl:  listTmpl,
		taskTmpl:  taskTmpl,
		liveTmpl:  liveTmpl,
		adminTmpl: adminTmpl,
		staticFS:  http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot))),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.list)
	mux.HandleFunc("POST /ui/tasks", h.create)
	mux.HandleFunc("GET /ui/tasks/{id}", h.card)
	mux.HandleFunc("GET /ui/tasks/{id}/live", h.live)
	mux.HandleFunc("POST /ui/tasks/{id}/approve", h.approve)
	mux.HandleFunc("POST /ui/tasks/{id}/reject", h.reject)
	mux.HandleFunc("POST /ui/tasks/{id}/reply", h.reply)
	mux.Handle("GET /static/", h.staticFS)
	if api != nil {
		mux.Handle("/tasks", api)
		mux.Handle("/tasks/", api)
	}
	if admin != nil {
		mux.HandleFunc("GET /admin", h.adminPage)
		mux.HandleFunc("GET /api/admin/state", h.adminState)
		mux.HandleFunc("GET /api/admin/chats/{id}", h.adminChat)
		mux.HandleFunc("GET /api/admin/watcher/runs/{id}", h.adminWatcherRunDetail)
		mux.HandleFunc("POST /api/admin/metrics/collect", h.adminMetricsCollect)
		mux.HandleFunc("POST /api/admin/watcher/paused", h.adminPaused)
		mux.HandleFunc("POST /api/admin/watcher/cooldown/reset", h.adminResetCooldown)
		mux.HandleFunc("POST /api/admin/watcher/interval", h.adminWatcherInterval)
		mux.HandleFunc("POST /api/admin/watcher/run", h.adminWatcherRun)
		mux.HandleFunc("POST /api/admin/notes/delete", h.adminNotesDelete)
		mux.HandleFunc("POST /api/admin/gate/check", h.adminGateCheck)
		mux.HandleFunc("POST /api/admin/gate/reload", h.adminGateReload)
	}
	return mux
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	views, err := h.service.List(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.renderList(w, http.StatusOK, buildListPage(views, ""))
}

func buildListPage(views []domain.TaskView, cause string) listPage {
	// Сначала то, что ждёт человека, затем активное, затем завершённое.
	sorted := append([]domain.TaskView(nil), views...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].UpdatedAt.Equal(sorted[j].UpdatedAt) {
			return sorted[i].UpdatedAt.After(sorted[j].UpdatedAt)
		}
		return sorted[i].ID > sorted[j].ID
	})
	page := listPage{Title: "Tasks", Total: len(sorted), Error: cause}
	for _, view := range sorted {
		switch domain.State(view.State) {
		case domain.StateAwaitingApproval, domain.StateAwaitingReply:
			page.Attention = append(page.Attention, view)
		case domain.StateDone, domain.StateFailed:
			page.Closed = append(page.Closed, view)
		default:
			page.Active = append(page.Active, view)
		}
	}
	return page
}

func (h *handler) renderList(w http.ResponseWriter, status int, page listPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.listTmpl.Execute(w, page); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	if err := limitForm(w, r); err != nil {
		h.writeListError(w, r, http.StatusBadRequest, err)
		return
	}
	id, err := h.service.Create(r.Context(), r.FormValue("text"))
	if err != nil {
		h.writeListError(w, r, http.StatusBadRequest, err)
		return
	}
	http.Redirect(w, r, taskPath(id), http.StatusSeeOther)
}

func (h *handler) writeListError(w http.ResponseWriter, r *http.Request, status int, cause error) {
	views, err := h.service.List(r.Context())
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	h.renderList(w, status, buildListPage(views, cause.Error()))
}

func (h *handler) card(w http.ResponseWriter, r *http.Request) {
	view, err := h.service.Get(r.Context(), domain.TaskID(r.PathValue("id")))
	if err != nil {
		http.Error(w, err.Error(), statusForError(err, http.StatusNotFound))
		return
	}
	h.renderCard(w, http.StatusOK, buildCardPage(view, ""))
}

func buildCardPage(view domain.TaskView, cause string) cardPage {
	next, tone, kind := nextStepFor(view)
	stages := stagesFor(view)
	page := cardPage{
		Title:        "Task " + view.ID,
		View:         view,
		Rounds:       verdictRounds(view),
		Stages:       stages,
		CurrentStage: activeStage(stages),
		NextStep:     next,
		NextTone:     tone,
		NextKind:     kind,
		Error:        cause,
		HasSQLPlan:   planHasSQL(view.Plan),
	}
	return page
}

func planHasSQL(plan *domain.Plan) bool {
	if plan == nil {
		return false
	}
	for _, action := range plan.Actions {
		if action.Kind == domain.ActionKindSQLExec {
			return true
		}
	}
	return false
}

func activeStage(stages []stageView) stageView {
	for _, stage := range stages {
		if stage.State == "current" || stage.State == "failed" || stage.State == "rejected" {
			return stage
		}
	}
	for i := range slices.Backward(stages) {
		if stages[i].State == "done" {
			return stages[i]
		}
	}
	if len(stages) > 0 {
		return stages[0]
	}
	return stageView{}
}

func stagesFor(view domain.TaskView) []stageView {
	stages := []stageView{
		{Key: "investigate", Label: "Investigate"},
		{Key: "approval", Label: "Plan approval"},
		{Key: "execute", Label: "Execute"},
		{Key: "verify", Label: "Verify"},
		{Key: "done", Label: "Done"},
	}
	state := domain.State(view.State)
	approved := view.Decision != nil && view.Decision.Decision == domain.DecisionApprove
	rejected := view.Decision != nil && view.Decision.Decision == domain.DecisionReject
	for i := range stages {
		stages[i].State = "upcoming"
	}
	set := func(from, to int, status string) {
		for i := from; i <= to && i < len(stages); i++ {
			stages[i].State = status
		}
	}
	switch state {
	case domain.StateAwaitingApproval:
		set(0, 0, "done")
		set(1, 1, "current")
	case domain.StateAwaitingReply:
		if approved {
			set(0, 1, "done")
			set(2, 2, "current")
		} else {
			set(0, 0, "current")
		}
	case domain.StateExecuting:
		set(0, 1, "done")
		set(2, 2, "current")
	case domain.StateVerifying:
		set(0, 2, "done")
		set(3, 3, "current")
	case domain.StateDone:
		set(0, 4, "done")
	case domain.StateFailed:
		failed := failedStage(view)
		if failed > 0 {
			set(0, failed-1, "done")
		}
		if failed >= 0 && failed < len(stages) {
			stages[failed].State = "failed"
		}
	default: // investigating
		switch {
		case rejected:
			set(0, 0, "current")
			set(1, 1, "rejected")
		case approved:
			set(0, 1, "done")
			set(2, 2, "current")
		default:
			set(0, 0, "current")
		}
	}
	return stages
}

func failedStage(view domain.TaskView) int {
	switch domain.State(view.FailedFrom) {
	case domain.StateAwaitingApproval:
		return 1
	case domain.StateExecuting:
		return 2
	case domain.StateVerifying:
		return 3
	case domain.StateInvestigating, domain.StateAwaitingReply:
		return 0
	}
	if view.Verdict != nil {
		return 3
	}
	if view.Decision != nil && view.Decision.Decision == domain.DecisionApprove {
		return 2
	}
	return 0
}

func nextStepFor(view domain.TaskView) (string, string, string) {
	state := domain.State(view.State)
	approved := view.Decision != nil && view.Decision.Decision == domain.DecisionApprove
	switch state {
	case domain.StateAwaitingApproval:
		return "Review " + planLabel(view) + " and approve or reject it below. Nothing changes on the server until you approve.", "attention", "awaiting_approval"
	case domain.StateAwaitingReply:
		return "The agent needs your answer before it can continue.", "attention", "awaiting_reply"
	case domain.StateExecuting:
		return "The agent is executing the approved plan. Follow live activity in the side panel.", "active", "executing"
	case domain.StateVerifying:
		return "The verify agent is checking the result independently.", "active", "verifying"
	case domain.StateDone:
		return "Task complete and verified. The final result is shown below.", "success", "done"
	case domain.StateFailed:
		return "Task failed. " + view.Message + " No further actions will run.", "failed", "failed"
	default:
		if approved {
			return "The approved plan is in progress. Only actions you approved can be executed.", "active", "approved"
		}
		return "The agent is investigating. It only reads the server until you approve a plan.", "active", "investigating"
	}
}

func planLabel(view domain.TaskView) string {
	if view.Plan == nil {
		return "the proposed plan"
	}
	return "plan " + view.Plan.ID
}

func (h *handler) live(w http.ResponseWriter, r *http.Request) {
	view, err := h.service.Get(r.Context(), domain.TaskID(r.PathValue("id")))
	if err != nil {
		http.Error(w, err.Error(), statusForError(err, http.StatusNotFound))
		return
	}
	page := buildCardPage(view, "")
	page.Title = "Task " + view.ID + " live"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := h.liveTmpl.Execute(w, page); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *handler) renderCard(w http.ResponseWriter, status int, page cardPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.taskTmpl.Execute(w, page); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type approveOptionsService interface {
	ApproveWithOptions(ctx context.Context, id domain.TaskID, note string, opts orchestrator.ApproveOptions) error
}

func (h *handler) approve(w http.ResponseWriter, r *http.Request) {
	id := domain.TaskID(r.PathValue("id"))
	if err := limitForm(w, r); err != nil {
		h.writeCardError(w, r, id, http.StatusBadRequest, err)
		return
	}
	opts := orchestrator.ApproveOptions{}
	if h.serviceHasSQL(r.Context(), id) {
		if value, _ := formBoolAny(r, "delete_backup_after_verify"); value {
			opts.DeleteBackupAfterVerify = true
		}
	}
	var err error
	if service, ok := h.service.(approveOptionsService); ok {
		err = service.ApproveWithOptions(r.Context(), id, r.FormValue("note"), opts)
	} else {
		err = h.service.Approve(r.Context(), id, r.FormValue("note"))
	}
	if err != nil {
		h.writeCardError(w, r, id, statusForError(err, http.StatusConflict), err)
		return
	}
	http.Redirect(w, r, taskPath(id), http.StatusSeeOther)
}

func (h *handler) serviceHasSQL(ctx context.Context, id domain.TaskID) bool {
	view, err := h.service.Get(ctx, id)
	return err == nil && planHasSQL(view.Plan)
}

func formBoolAny(r *http.Request, name string) (bool, bool) {
	values := r.Form[name]
	if len(values) == 0 {
		return false, false
	}
	for _, value := range values {
		if value == "true" || value == "on" || value == "1" {
			return true, true
		}
	}
	return false, true
}

func (h *handler) reject(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(id domain.TaskID) error {
		return h.service.Reject(r.Context(), id, r.FormValue("reason"))
	})
}

func (h *handler) reply(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(id domain.TaskID) error {
		return h.service.Reply(r.Context(), id, r.FormValue("text"))
	})
}

func (h *handler) decide(w http.ResponseWriter, r *http.Request, action func(domain.TaskID) error) {
	id := domain.TaskID(r.PathValue("id"))
	if err := limitForm(w, r); err != nil {
		h.writeCardError(w, r, id, http.StatusBadRequest, err)
		return
	}
	if err := action(id); err != nil {
		h.writeCardError(w, r, id, statusForError(err, http.StatusConflict), err)
		return
	}
	http.Redirect(w, r, taskPath(id), http.StatusSeeOther)
}

func (h *handler) writeCardError(w http.ResponseWriter, r *http.Request, id domain.TaskID, status int, cause error) {
	view, err := h.service.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), statusForError(err, http.StatusNotFound))
		return
	}
	h.renderCard(w, status, buildCardPage(view, cause.Error()))
}

func limitForm(w http.ResponseWriter, r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		return err
	}
	return nil
}

func statusForError(err error, fallback int) int {
	if errors.Is(err, orchestrator.ErrTaskNotFound) {
		return http.StatusNotFound
	}
	return fallback
}

func taskPath(id domain.TaskID) string {
	return "/ui/tasks/" + url.PathEscape(string(id))
}

func verdictRounds(view domain.TaskView) []domain.Verdict {
	if len(view.VerdictHistory) > 0 {
		return append([]domain.Verdict(nil), view.VerdictHistory...)
	}
	if view.Verdict != nil {
		return []domain.Verdict{*view.Verdict}
	}
	return nil
}

// timeDisplay форматирует время в UTC без секунд IANA-зоны; используется в шаблонах.
func timeDisplay(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

// formatCost печатает стоимость в валюте реестра ядра без пересчёта курсов.
func formatCost(cost float64, currency string) string {
	code := strings.ToUpper(strings.TrimSpace(currency))
	switch code {
	case "RUB":
		return fmt.Sprintf("%.4f\u00a0₽", cost)
	case "USD":
		return fmt.Sprintf("$%.4f", cost)
	case "EUR":
		return fmt.Sprintf("€%.4f", cost)
	case "":
		return fmt.Sprintf("%.4f", cost)
	default:
		return fmt.Sprintf("%.4f %s", cost, code)
	}
}
