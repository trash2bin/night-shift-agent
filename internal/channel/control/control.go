// control.go: HTTP-обработчики службы задач по контракту «Статус и CLI».
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
)

const (
	defaultPingInterval = 15 * time.Second
	maxRequestBodyBytes = 1 << 20
)

// часть фасада задач, нужная HTTP-каналу; её реализует orchestrator.Service.
type Service interface {
	Create(ctx context.Context, text string) (domain.TaskID, error)
	List(ctx context.Context) ([]domain.TaskView, error)
	Get(ctx context.Context, id domain.TaskID) (domain.TaskView, error)
	Approve(ctx context.Context, id domain.TaskID, note string) error
	Reject(ctx context.Context, id domain.TaskID, reason string) error
	Reply(ctx context.Context, id domain.TaskID, text string) error
	Events(ctx context.Context, id domain.TaskID) (<-chan domain.TaskEvent, error)
	EventsAfter(ctx context.Context, id domain.TaskID, after int64) (<-chan domain.TaskEvent, error)
	EventHistory(ctx context.Context, id domain.TaskID) ([]domain.TaskEvent, error)
}

type approveOptionsService interface {
	ApproveWithOptions(ctx context.Context, id domain.TaskID, note string, opts orchestrator.ApproveOptions) error
}

// Options настраивает обработчик; интервал пульса по умолчанию — 15 секунд.
type Options struct {
	PingInterval time.Duration
}

type handler struct {
	service Service
	ping    time.Duration
}

// NewHandler собирает один mux для unix-сокета и TCP.
func NewHandler(service Service, opts Options) http.Handler {
	ping := opts.PingInterval
	if ping <= 0 {
		ping = defaultPingInterval
	}
	h := &handler{service: service, ping: ping}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks", h.createTask)
	mux.HandleFunc("GET /tasks", h.listTasks)
	mux.HandleFunc("GET /tasks/{id}", h.getTask)
	mux.HandleFunc("POST /tasks/{id}/approve", h.approveTask)
	mux.HandleFunc("POST /tasks/{id}/reject", h.rejectTask)
	mux.HandleFunc("POST /tasks/{id}/reply", h.replyTask)
	mux.HandleFunc("GET /tasks/{id}/events/history", h.eventHistory)
	mux.HandleFunc("GET /tasks/{id}/events", h.events)
	return mux
}

type createTaskRequest struct {
	Text string `json:"text"`
}

type approveRequest struct {
	Note                    string `json:"note"`
	DeleteBackupAfterVerify bool   `json:"delete_backup_after_verify,omitempty"`
}

type rejectRequest struct {
	Reason string `json:"reason"`
}

type replyRequest struct {
	Text string `json:"text"`
}

type taskIDResponse struct {
	ID string `json:"id"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func (h *handler) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "task text must not be empty")
		return
	}
	id, err := h.service.Create(r.Context(), req.Text)
	if err != nil {
		writeServiceError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, taskIDResponse{ID: string(id)})
}

func (h *handler) listTasks(w http.ResponseWriter, r *http.Request) {
	views, err := h.service.List(r.Context())
	if err != nil {
		writeServiceError(w, err, http.StatusInternalServerError)
		return
	}
	statuses := make([]domain.StatusView, 0, len(views))
	for _, view := range views {
		statuses = append(statuses, domain.StatusViewOf(view))
	}
	writeJSON(w, http.StatusOK, statuses)
}

func (h *handler) getTask(w http.ResponseWriter, r *http.Request) {
	view, err := h.service.Get(r.Context(), domain.TaskID(r.PathValue("id")))
	if err != nil {
		writeServiceError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *handler) approveTask(w http.ResponseWriter, r *http.Request) {
	var req approveRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	id := domain.TaskID(r.PathValue("id"))
	var err error
	if service, ok := h.service.(approveOptionsService); ok {
		err = service.ApproveWithOptions(r.Context(), id, req.Note, orchestrator.ApproveOptions{
			DeleteBackupAfterVerify: req.DeleteBackupAfterVerify,
		})
	} else {
		err = h.service.Approve(r.Context(), id, req.Note)
	}
	if err != nil {
		writeServiceError(w, err, http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *handler) rejectTask(w http.ResponseWriter, r *http.Request) {
	var req rejectRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.service.Reject(r.Context(), domain.TaskID(r.PathValue("id")), req.Reason); err != nil {
		writeServiceError(w, err, http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *handler) replyTask(w http.ResponseWriter, r *http.Request) {
	var req replyRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.service.Reply(r.Context(), domain.TaskID(r.PathValue("id")), req.Text); err != nil {
		writeServiceError(w, err, http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func decodeBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxRequestBodyBytes {
		return errors.New("request body is too large")
	}
	if len(data) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func writeServiceError(w http.ResponseWriter, err error, fallback int) {
	status := fallback
	if errors.Is(err, orchestrator.ErrTaskNotFound) {
		status = http.StatusNotFound
	}
	writeError(w, status, err.Error())
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encoding response failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}
