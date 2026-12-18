// providers.go: провайдеры тулов по адресу сессии и придерживающая обёртка старта.
package shared

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/trash2bin/agentygo/core"
	"github.com/trash2bin/agentygo/tools"
)

// зарегистрированный фронт ядра для ops и verify.
const FrontID = "agent"

// единственный владелец сессий ядра.
const UserID = "duty"

// объявленный таймаут провайдерных тулов.
const ProviderToolTimeoutMillis = 3_600_000

// Providers адресует провайдеры тулов по id сессии и диалога.
type Providers struct {
	mu             sync.RWMutex
	bySession      map[string]core.ToolProvider
	byConversation map[string]core.ToolProvider
}

// NewProviders создаёт пустой реестр провайдеров.
func NewProviders() *Providers {
	return &Providers{
		bySession:      make(map[string]core.ToolProvider),
		byConversation: make(map[string]core.ToolProvider),
	}
}

// Register запоминает провайдер по id сессии и id диалога.
func (p *Providers) Register(ref core.SessionRef, provider core.ToolProvider) {
	if provider == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref.SessionID != "" {
		p.bySession[ref.SessionID] = provider
	}
	if ref.ConversationID != "" {
		p.byConversation[ref.ConversationID] = provider
	}
}

// Lookup находит провайдер по id сессии, затем по id диалога.
func (p *Providers) Lookup(ref core.SessionRef) core.ToolProvider {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if ref.SessionID != "" {
		if provider := p.bySession[ref.SessionID]; provider != nil {
			return provider
		}
	}
	if ref.ConversationID != "" {
		return p.byConversation[ref.ConversationID]
	}
	return nil
}

// Unregister удаляет провайдера сессии и диалога при завершении задачи.
func (p *Providers) Unregister(ref core.SessionRef) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref.SessionID != "" {
		delete(p.bySession, ref.SessionID)
	}
	if ref.ConversationID != "" {
		delete(p.byConversation, ref.ConversationID)
	}
}

// Factory подходит для agent.Dependencies.Tools.
func (p *Providers) Factory(ref core.SessionRef) tools.ToolProvider {
	return p.Lookup(ref)
}

// GatedProvider отдаёт тулы провайдера, но не исполняет вызов до закрытия ready
// и отказывает при аварийном завершении старта.
type GatedProvider struct {
	inner tools.ToolProvider
	ready <-chan struct{}
	abort <-chan struct{}
}

// NewGatedProvider оборачивает провайдер до готовности старта сессии.
func NewGatedProvider(inner tools.ToolProvider, ready, abort <-chan struct{}) *GatedProvider {
	return &GatedProvider{inner: inner, ready: ready, abort: abort}
}

func (g *GatedProvider) Discover(ctx context.Context, sources []string) ([]core.ToolDef, error) {
	return g.inner.Discover(ctx, sources)
}

func (g *GatedProvider) Execute(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	select {
	case <-g.ready:
	case <-g.abort:
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.inner.Execute(ctx, name, arguments)
}
