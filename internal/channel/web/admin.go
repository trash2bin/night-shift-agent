// admin.go: HTTP-обработчики технической админки /admin и JSON API /api/admin/*.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/orchestrator"
)

// Admin узкий интерфейс админ-сервиса, который реализует orchestrator.AdminService.
type Admin interface {
	State(ctx context.Context) (orchestrator.AdminState, error)
	CollectMetricsNow(ctx context.Context) (orchestrator.AdminObservation, error)
	SetWatcherPaused(ctx context.Context, paused bool) error
	ResetCooldown(ctx context.Context) error
	WatcherRun(ctx context.Context, id string) (orchestrator.AdminWatcherRunDetail, error)
	CheckGate(ctx context.Context, command string) (orchestrator.AdminGateCheck, error)
	ReloadGate(ctx context.Context) (orchestrator.AdminGateState, error)
	Chat(ctx context.Context, id string) (orchestrator.AdminChat, error)
	SetWatcherInterval(ctx context.Context, interval string) error
	RunWatcherNow(ctx context.Context) (orchestrator.AdminWatcherRunResult, error)
	DeleteNote(ctx context.Context, ref orchestrator.AdminNoteRef) error
}

type adminPage struct {
	Title string
}

func (h *handler) adminPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.adminTmpl.Execute(w, adminPage{Title: "Admin"}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *handler) adminState(w http.ResponseWriter, r *http.Request) {
	state, err := h.admin.State(r.Context())
	if err != nil {
		writeAdminError(w, http.StatusInternalServerError, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, state)
}

func (h *handler) adminChat(w http.ResponseWriter, r *http.Request) {
	chat, err := h.admin.Chat(r.Context(), r.PathValue("id"))
	if err != nil {
		writeAdminError(w, http.StatusNotFound, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, chat)
}

func (h *handler) adminWatcherRunDetail(w http.ResponseWriter, r *http.Request) {
	detail, err := h.admin.WatcherRun(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, orchestrator.ErrWatcherRunNotFound) {
			status = http.StatusNotFound
		}
		writeAdminError(w, status, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, detail)
}

func (h *handler) adminMetricsCollect(w http.ResponseWriter, r *http.Request) {
	observation, err := h.admin.CollectMetricsNow(r.Context())
	if err != nil {
		writeAdminError(w, http.StatusBadGateway, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, observation)
}

type adminPausedRequest struct {
	Paused bool `json:"paused"`
}

func (h *handler) adminPaused(w http.ResponseWriter, r *http.Request) {
	var req adminPausedRequest
	if err := decodeAdminJSON(w, r, &req); err != nil {
		writeAdminError(w, http.StatusBadRequest, err)
		return
	}
	if err := h.admin.SetWatcherPaused(r.Context(), req.Paused); err != nil {
		writeAdminError(w, http.StatusConflict, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "paused": req.Paused})
}

func (h *handler) adminResetCooldown(w http.ResponseWriter, r *http.Request) {
	if err := h.admin.ResetCooldown(r.Context()); err != nil {
		writeAdminError(w, http.StatusConflict, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type adminGateCheckRequest struct {
	Command string `json:"command"`
}

func (h *handler) adminGateCheck(w http.ResponseWriter, r *http.Request) {
	var req adminGateCheckRequest
	if err := decodeAdminJSON(w, r, &req); err != nil {
		writeAdminError(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.admin.CheckGate(r.Context(), req.Command)
	if err != nil {
		writeAdminError(w, http.StatusConflict, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, result)
}

func (h *handler) adminGateReload(w http.ResponseWriter, r *http.Request) {
	state, err := h.admin.ReloadGate(r.Context())
	if err != nil {
		writeAdminError(w, http.StatusConflict, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, state)
}

type adminIntervalRequest struct {
	Interval string `json:"interval"`
}

func (h *handler) adminWatcherInterval(w http.ResponseWriter, r *http.Request) {
	var req adminIntervalRequest
	if err := decodeAdminJSON(w, r, &req); err != nil {
		writeAdminError(w, http.StatusBadRequest, err)
		return
	}
	if err := h.admin.SetWatcherInterval(r.Context(), strings.TrimSpace(req.Interval)); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, orchestrator.ErrInvalidWatcherInterval) {
			status = http.StatusBadRequest
		}
		writeAdminError(w, status, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) adminWatcherRun(w http.ResponseWriter, r *http.Request) {
	result, err := h.admin.RunWatcherNow(r.Context())
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, orchestrator.ErrWatcherDisabled) {
			status = http.StatusConflict
		}
		writeAdminError(w, status, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, result)
}

func (h *handler) adminNotesDelete(w http.ResponseWriter, r *http.Request) {
	var ref orchestrator.AdminNoteRef
	if err := decodeAdminJSON(w, r, &ref); err != nil {
		writeAdminError(w, http.StatusBadRequest, err)
		return
	}
	if err := h.admin.DeleteNote(r.Context(), ref); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, orchestrator.ErrNoteNotFound) {
			status = http.StatusNotFound
		}
		writeAdminError(w, status, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeAdminJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing data after JSON body")
		}
		return err
	}
	return nil
}

func writeAdminJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeAdminError(w http.ResponseWriter, status int, err error) {
	writeAdminJSON(w, status, map[string]string{"error": err.Error()})
}
