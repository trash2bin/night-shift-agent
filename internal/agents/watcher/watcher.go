// watcher.go: тикер watcher, дедупликация симптомов и запуск LLM-сессии с вердиктом.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
)

// узкая часть TaskService, нужная watcher для постановки задачи.
type TaskCreator interface {
	Create(ctx context.Context, text string) (domain.TaskID, error)
}

// зависимости и расписание наблюдателя.
type Options struct {
	Probe     *Probe
	Creator   TaskCreator
	Agent     agent.Agent
	Providers *shared.Providers
	Budget    core.Budget
	Language  string
	Limits    Limits
	StatePath string
	Cooldown  time.Duration
	Interval  time.Duration
	Now       func() time.Time
	Logger    *slog.Logger
}

// периодическая проба, запуск watcher-сессии по аномалии и cooldown по отпечатку.
type Watcher struct {
	probe     *Probe
	creator   TaskCreator
	agent     agent.Agent
	providers *shared.Providers
	budget    core.Budget
	language  string
	limits    Limits
	statePath string
	cooldown  time.Duration
	interval  time.Duration
	nowFn     func() time.Time
	logger    *slog.Logger

	mu    sync.Mutex
	state watcherState
}

// New проверяет аргументы и загружает состояние наблюдения с диска.
func New(opts Options) (*Watcher, error) {
	switch {
	case opts.Probe == nil:
		return nil, errors.New("watcher: probe is required")
	case opts.Creator == nil:
		return nil, errors.New("watcher: task creator is required")
	case opts.Agent == nil:
		return nil, errors.New("watcher: agent service is required")
	case opts.Providers == nil:
		return nil, errors.New("watcher: tool providers registry is required")
	case opts.StatePath == "":
		return nil, errors.New("watcher: state path is required")
	case opts.Budget.Model == "" || opts.Budget.Pool == "":
		return nil, errors.New("watcher: budget model and pool are required")
	case opts.Cooldown <= 0:
		return nil, errors.New("watcher: cooldown must be positive")
	case opts.Interval <= 0:
		return nil, errors.New("watcher: interval must be positive")
	}
	if _, err := NewToolbox(ToolboxOptions{
		Classifier: opts.Probe.classifier,
		Reader:     opts.Probe.reader,
		Recorder:   opts.Probe.recorder,
		Creator:    opts.Creator,
		Limits:     opts.Limits,
		Logger:     opts.Logger,
	}); err != nil {
		return nil, err
	}
	state, err := loadState(opts.StatePath)
	if err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Watcher{
		probe:     opts.Probe,
		creator:   opts.Creator,
		agent:     opts.Agent,
		providers: opts.Providers,
		budget:    opts.Budget,
		language:  opts.Language,
		limits:    opts.Limits,
		statePath: opts.StatePath,
		cooldown:  opts.Cooldown,
		interval:  opts.Interval,
		nowFn:     nowFn,
		logger:    logger,
		state:     state,
	}, nil
}

// RunOnce выполняет пробу; при новой аномалии запускает watcher-сессию и по вердикту создаёт задачу.
func (w *Watcher) RunOnce(ctx context.Context) (domain.TaskID, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	symptoms, err := w.probe.Symptoms(ctx)
	if err != nil {
		return "", false, err
	}
	now := w.nowFn().UTC()
	fresh := make([]Symptom, 0, len(symptoms))
	for _, symptom := range symptoms {
		last, seen := w.state.Fingerprints[symptom.Fingerprint]
		if seen && now.Sub(last) < w.cooldown {
			continue
		}
		fresh = append(fresh, symptom)
	}
	if len(fresh) == 0 {
		return "", false, nil
	}
	sortSymptoms(fresh)
	details := make([]string, 0, len(fresh))
	for _, symptom := range fresh {
		details = append(details, symptom.Detail)
	}
	toolbox, err := NewToolbox(ToolboxOptions{
		Classifier: w.probe.classifier,
		Reader:     w.probe.reader,
		Recorder:   w.probe.recorder,
		Creator:    w.creator,
		Limits:     w.limits,
		Logger:     w.logger,
	})
	if err != nil {
		return "", false, err
	}
	result, sessionErr := RunSession(ctx, w.agent, w.providers, toolbox, SessionConfig{
		Text:     prompts.WatcherObservation(details),
		Language: w.language,
		Budget:   w.budget,
	})
	createdID, created := toolbox.CreatedTask()
	if sessionErr != nil {
		if created {
			w.logger.Warn("watcher session failed after task creation",
				"task", string(createdID), "error", sessionErr)
			return w.finishCreated(createdID, fresh, now, core.SessionResult{})
		}
		return "", false, fmt.Errorf("watcher: session: %w", sessionErr)
	}
	if createErr := toolbox.CreateError(); createErr != nil {
		return "", false, fmt.Errorf("watcher: create task: %w", createErr)
	}
	verdict, ok := toolbox.Verdict()
	if !ok {
		return "", false, errors.New("watcher: session ended without verdict")
	}
	if verdict.OK {
		if result.Status != core.StatusSucceeded {
			return "", false, fmt.Errorf("watcher: session status %s: %s", result.Status, result.Error)
		}
		w.logger.Info("watcher false alarm dismissed",
			"symptoms", len(fresh), "turns", result.Turns, "tool_calls", result.ToolCalls,
			"cost_usd", result.CostUSD, "input_tokens", result.InputTokens,
			"output_tokens", result.OutputTokens)
		if err := w.markHandled(fresh, now); err != nil {
			return "", false, err
		}
		return "", false, nil
	}
	if !created {
		return "", false, errors.New("watcher: problem verdict without created task")
	}
	if result.Status != core.StatusSucceeded {
		w.logger.Warn("watcher session ended after task creation",
			"task", string(createdID), "status", result.Status, "error", result.Error)
	}
	return w.finishCreated(createdID, fresh, now, result)
}

func (w *Watcher) finishCreated(
	id domain.TaskID,
	fresh []Symptom,
	now time.Time,
	result core.SessionResult,
) (domain.TaskID, bool, error) {
	if err := w.markHandled(fresh, now); err != nil {
		return id, true, err
	}
	w.logger.Info("watcher task created", "task", string(id), "symptoms", len(fresh),
		"turns", result.Turns, "tool_calls", result.ToolCalls,
		"cost_usd", result.CostUSD, "input_tokens", result.InputTokens,
		"output_tokens", result.OutputTokens)
	return id, true, nil
}

func (w *Watcher) markHandled(fresh []Symptom, now time.Time) error {
	for _, symptom := range fresh {
		w.state.Fingerprints[symptom.Fingerprint] = now
	}
	return saveState(w.statePath, w.state)
}

// Run запускает немедленную пробу и периодические тики до отмены контекста.
func (w *Watcher) Run(ctx context.Context) error {
	if _, _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
		w.logger.Error("watcher probe failed", "error", err)
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
				w.logger.Error("watcher probe failed", "error", err)
			}
		}
	}
}

// Fingerprints возвращает копию сохранённых отпечатков (для диагностики и тестов).
func (w *Watcher) Fingerprints() map[string]time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[string]time.Time, len(w.state.Fingerprints))
	maps.Copy(out, w.state.Fingerprints)
	return out
}

// StateSnapshot возвращает отсортированный список отпечатков (для логов и тестов).
func (w *Watcher) StateSnapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	keys := make([]string, 0, len(w.state.Fingerprints))
	for key := range w.state.Fingerprints {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
