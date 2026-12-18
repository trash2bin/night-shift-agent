// lock.go: замок окна изменения на адрес сервера: один владелец-задача от первого действия до проверки.
package executor

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// Сообщение второй задаче, ожидающей замок окна изменения.
const WaitMessage = "Waiting for another plan to finish"

type keyState struct {
	held    bool
	holder  domain.TaskID
	changed chan struct{}
}

// Мьютекс на ключ (адрес сервера) с владельцем-задачей и ожиданием по контексту.
type ChangeLock struct {
	mu   sync.Mutex
	keys map[string]*keyState
}

// Создаёт пустой замок окна изменения.
func NewChangeLock() *ChangeLock {
	return &ChangeLock{keys: make(map[string]*keyState)}
}

// Приобретает замок для задачи; повторный вход того же владельца не блокирует.
// Ожидание прерывается по контексту (таймаут ожидания задаёт вызывающий).
func (l *ChangeLock) Acquire(ctx context.Context, key string, owner domain.TaskID) error {
	if key == "" || owner == "" {
		return errors.New("change lock: key and owner are required")
	}
	for {
		l.mu.Lock()
		state := l.keys[key]
		if state == nil {
			state = &keyState{changed: make(chan struct{})}
			l.keys[key] = state
		}
		if state.held && state.holder == owner {
			l.mu.Unlock()
			return nil
		}
		// Истёкший контекст не даёт захватить свободный замок: иначе задача исполнила бы
		// действие уже после своего таймаута.
		if err := ctx.Err(); err != nil {
			l.mu.Unlock()
			return err
		}
		if !state.held {
			state.held = true
			state.holder = owner
			l.notify(state)
			l.mu.Unlock()
			return nil
		}
		wait := state.changed
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
}

// Отпускает замок, если он принадлежит указанной задаче.
func (l *ChangeLock) Release(key string, owner domain.TaskID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.keys[key]
	if state == nil || !state.held {
		return fmt.Errorf("change lock %s: not held", key)
	}
	if state.holder != owner {
		return fmt.Errorf("change lock %s: held by task %s, not %s", key, state.holder, owner)
	}
	state.held = false
	state.holder = ""
	l.notify(state)
	return nil
}

// Возвращает текущего владельца замка, если он занят.
func (l *ChangeLock) Holder(key string) (domain.TaskID, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.keys[key]
	if state == nil || !state.held {
		return "", false
	}
	return state.holder, true
}

func (l *ChangeLock) notify(state *keyState) {
	close(state.changed)
	state.changed = make(chan struct{})
}
