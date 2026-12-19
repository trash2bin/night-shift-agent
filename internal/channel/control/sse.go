// sse.go: поток событий задачи в формате text/event-stream с пульсом и закрытием на завершении.
package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

type eventHistoryItem struct {
	ID int64 `json:"id"`
	domain.TaskEvent
}

type eventHistoryResponse struct {
	Events []eventHistoryItem `json:"events"`
}

func (h *handler) eventHistory(w http.ResponseWriter, r *http.Request) {
	events, err := h.service.EventHistory(r.Context(), domain.TaskID(r.PathValue("id")))
	if err != nil {
		writeServiceError(w, err, http.StatusInternalServerError)
		return
	}
	items := make([]eventHistoryItem, 0, len(events))
	for _, ev := range events {
		items = append(items, eventHistoryItem{ID: ev.ID, TaskEvent: ev})
	}
	writeJSON(w, http.StatusOK, eventHistoryResponse{Events: items})
}

func parseEventCursor(r *http.Request) (int64, bool, error) {
	if raw := strings.TrimSpace(r.URL.Query().Get("after")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return 0, true, fmt.Errorf("invalid after cursor %q", raw)
		}
		return value, true, nil
	}
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err == nil && value >= 0 {
			return value, true, nil
		}
	}
	return 0, false, nil
}

func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	id := domain.TaskID(r.PathValue("id"))
	after, fromCursor, cursorErr := parseEventCursor(r)
	if cursorErr != nil {
		writeError(w, http.StatusBadRequest, cursorErr.Error())
		return
	}
	var (
		ch  <-chan domain.TaskEvent
		err error
	)
	if fromCursor {
		ch, err = h.service.EventsAfter(r.Context(), id, after)
	} else {
		ch, err = h.service.Events(r.Context(), id)
	}
	if err != nil {
		writeServiceError(w, err, http.StatusInternalServerError)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ping := time.NewTicker(h.ping)
	defer ping.Stop()
	for {
		select {
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := writeEvent(w, ev); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func writeEvent(w io.Writer, ev domain.TaskEvent) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\nid: %d\n\n", ev.Event, data, ev.ID)
	return err
}
