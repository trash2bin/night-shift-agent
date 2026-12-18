// events.go: подписка на типизированные события задачи для watch и SSE.
package orchestrator

import (
	"context"
	"sync"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

const eventBuffer = 64

type eventHub struct {
	mu     sync.Mutex
	nextID int64
	subs   map[int]chan domain.TaskEvent
	closed bool
}

func newEventHub() *eventHub {
	return &eventHub{subs: make(map[int]chan domain.TaskEvent)}
}

func (h *eventHub) publish(ev domain.TaskEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.nextID++
	ev.ID = h.nextID
	if ev.TS.IsZero() {
		ev.TS = time.Now().UTC()
	}
	terminal := ev.Event == domain.EventState &&
		(ev.State == domain.StateDone || ev.State == domain.StateFailed)
	for id, ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
		if terminal {
			close(ch)
			delete(h.subs, id)
		}
	}
	if terminal {
		h.closed = true
	}
}

func (h *eventHub) subscribe(ctx context.Context) <-chan domain.TaskEvent {
	ch := make(chan domain.TaskEvent, eventBuffer)
	h.mu.Lock()
	if h.closed {
		close(ch)
		h.mu.Unlock()
		return ch
	}
	id := len(h.subs) + 1
	for h.subs[id] != nil {
		id++
	}
	h.subs[id] = ch
	h.mu.Unlock()
	go func() {
		<-ctx.Done()
		h.mu.Lock()
		if existing, ok := h.subs[id]; ok {
			close(existing)
			delete(h.subs, id)
		}
		h.mu.Unlock()
	}()
	return ch
}
