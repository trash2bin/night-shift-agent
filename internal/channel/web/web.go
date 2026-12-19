// web.go: HTML-обработчики списка задач, карточки, форм решений и статики.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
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
	service  Service
	listTmpl *template.Template
	taskTmpl *template.Template
	staticFS http.Handler
}

type listRow struct {
	Status    domain.StatusView
	UpdatedAt time.Time
}

type listPage struct {
	Title string
	Tasks []listRow
	Error string
}

type cardPage struct {
	Title  string
	View   domain.TaskView
	Rounds []domain.Verdict
	Error  string
}

// NewHandler собирает веб-маршруты и монтирует переданный HTTP/JSON API под /tasks.
func NewHandler(service Service, api http.Handler) http.Handler {
	if service == nil {
		panic("web: task service is required")
	}
	funcs := template.FuncMap{"join": strings.Join}
	listTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/list.html"))
	taskTmpl := template.Must(template.New("layout").Funcs(funcs).ParseFS(
		assets, "templates/layout.html", "templates/task.html"))
	staticRoot, err := fs.Sub(assets, "static")
	if err != nil {
		panic(fmt.Sprintf("web: static assets: %v", err))
	}
	h := &handler{
		service:  service,
		listTmpl: listTmpl,
		taskTmpl: taskTmpl,
		staticFS: http.StripPrefix("/static/", http.FileServer(http.FS(staticRoot))),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.list)
	mux.HandleFunc("POST /ui/tasks", h.create)
	mux.HandleFunc("GET /ui/tasks/{id}", h.card)
	mux.HandleFunc("POST /ui/tasks/{id}/approve", h.approve)
	mux.HandleFunc("POST /ui/tasks/{id}/reject", h.reject)
	mux.HandleFunc("POST /ui/tasks/{id}/reply", h.reply)
	mux.Handle("GET /static/", h.staticFS)
	if api != nil {
		mux.Handle("/tasks", api)
		mux.Handle("/tasks/", api)
	}
	return mux
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	views, err := h.service.List(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page := listPage{Title: "Tasks", Tasks: make([]listRow, 0, len(views))}
	for _, view := range views {
		page.Tasks = append(page.Tasks, listRow{
			Status:    domain.StatusViewOf(view),
			UpdatedAt: view.UpdatedAt,
		})
	}
	h.renderList(w, http.StatusOK, page)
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
	page := listPage{Title: "Tasks", Error: cause.Error()}
	for _, view := range views {
		page.Tasks = append(page.Tasks, listRow{
			Status:    domain.StatusViewOf(view),
			UpdatedAt: view.UpdatedAt,
		})
	}
	h.renderList(w, status, page)
}

func (h *handler) card(w http.ResponseWriter, r *http.Request) {
	view, err := h.service.Get(r.Context(), domain.TaskID(r.PathValue("id")))
	if err != nil {
		http.Error(w, err.Error(), statusForError(err, http.StatusNotFound))
		return
	}
	h.renderCard(w, http.StatusOK, cardPage{
		Title:  "Task " + view.ID,
		View:   view,
		Rounds: verdictRounds(view),
	})
}

func (h *handler) renderCard(w http.ResponseWriter, status int, page cardPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.taskTmpl.Execute(w, page); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *handler) approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(id domain.TaskID) error {
		return h.service.Approve(r.Context(), id, r.FormValue("note"))
	})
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
	h.renderCard(w, status, cardPage{
		Title:  "Task " + view.ID,
		View:   view,
		Rounds: verdictRounds(view),
		Error:  cause.Error(),
	})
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
