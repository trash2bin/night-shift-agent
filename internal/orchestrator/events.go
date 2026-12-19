// events.go: подписка на типизированные события задачи и их краткая история для живого журнала.
package orchestrator

import (
	"context"
	"sync"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

const (
	eventBuffer       = 64
	eventHistoryLimit = 2000
)

type eventHub struct {
	mu      sync.Mutex
	nextID  int64
	history []domain.TaskEvent
	subs    map[int]chan domain.TaskEvent
	closed  bool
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
	h.history = append(h.history, ev)
	if len(h.history) > eventHistoryLimit {
		h.history = append([]domain.TaskEvent(nil), h.history[len(h.history)-eventHistoryLimit:]...)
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
	return h.subscribeWith(ctx, -1, false)
}

func (h *eventHub) subscribeAfter(ctx context.Context, after int64) <-chan domain.TaskEvent {
	return h.subscribeWith(ctx, after, true)
}

func (h *eventHub) subscribeWith(ctx context.Context, after int64, replay bool) <-chan domain.TaskEvent {
	h.mu.Lock()
	var replayEvents []domain.TaskEvent
	if replay {
		for _, ev := range h.history {
			if ev.ID > after {
				replayEvents = append(replayEvents, ev)
			}
		}
	}
	ch := make(chan domain.TaskEvent, len(replayEvents)+eventBuffer)
	for _, ev := range replayEvents {
		ch <- ev
	}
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

func (h *eventHub) historyAfter(after int64) []domain.TaskEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]domain.TaskEvent, 0, len(h.history))
	for _, ev := range h.history {
		if after < 0 || ev.ID > after {
			out = append(out, ev)
		}
	}
	return out
}
