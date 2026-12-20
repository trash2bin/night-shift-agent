// toolbox.go: зависимости и общие пределы набора verify-тулов одной задачи.
package verify

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	agentstore "github.com/trash2bin/agentygo/store"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/db"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/memory"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

const (
	// ProviderToolTimeoutMillis объявленный таймаут провайдерных verify-тулов.
	ProviderToolTimeoutMillis = shared.ProviderToolTimeoutMillis
	readOpsDefaultLimit       = 50
	readOpsMaxLimit           = 200
	readOpsTextMaxBytes       = 4096
)

// классифицирует команды целевого сервера для verify-тулов.
type Classifier interface {
	Classify(command string) gate.Result
}

// прикладные пределы, нужные verify-тулам (значения из конфига).
type Limits struct {
	ScriptMaxLines    int
	ReadOutputCap     int
	ScriptOutputCap   int
	CommandTimeout    time.Duration
	CommandTimeoutMax time.Duration
	DBQueryMaxRows    int
}

// зависимости набора verify-тулов одной задачи.
type Options struct {
	TaskID            domain.TaskID
	Host              string
	Coordinator       TaskCoordinator
	OpsConversationID string
	Classifier        Classifier
	Reader            target.Reader
	Journal           *journal.Writer
	Outputs           *journal.Outputs
	SessionStore      agentstore.SessionStore
	Sandbox           sandbox.Runner
	Memory            memory.Memory
	DBReader          db.Reader
	DBConfig          db.Config
	Limits            Limits
	Logger            *slog.Logger
}

// набор verify-тулов и их зависимости.
type Toolbox struct {
	taskID       domain.TaskID
	host         string
	coordinator  TaskCoordinator
	opsConvID    string
	classifier   Classifier
	reader       target.Reader
	recorder     *journal.Recorder
	sessionStore agentstore.SessionStore
	sandbox      sandbox.Runner
	memory       memory.Memory
	dbReader     db.Reader
	dbConfig     db.Config
	outputs      *journal.Outputs
	journal      *journal.Writer
	limits       Limits
	logger       *slog.Logger

	verdictMu sync.Mutex
	verdict   *domain.Verdict
}

// NewToolbox проверяет зависимости и собирает набор verify-тулов.
func NewToolbox(opts Options) (*Toolbox, error) {
	switch {
	case opts.TaskID == "":
		return nil, errors.New("verify toolbox: task id is required")
	case strings.TrimSpace(opts.Host) == "":
		return nil, errors.New("verify toolbox: target host is required")
	case opts.Coordinator == nil:
		return nil, errors.New("verify toolbox: task coordinator is required")
	case opts.Classifier == nil:
		return nil, errors.New("verify toolbox: classifier is required")
	case opts.Reader == nil:
		return nil, errors.New("verify toolbox: target reader is required")
	case opts.Journal == nil || opts.Outputs == nil:
		return nil, errors.New("verify toolbox: journal writer and outputs are required")
	case opts.SessionStore == nil:
		return nil, errors.New("verify toolbox: session store is required")
	case opts.Sandbox == nil:
		return nil, errors.New("verify toolbox: sandbox runner is required")
	case strings.TrimSpace(opts.OpsConversationID) == "":
		return nil, errors.New("verify toolbox: ops conversation id is required")
	case opts.Memory == nil:
		return nil, errors.New("verify toolbox: memory is required")
	}
	if err := validateLimits(opts.Limits); err != nil {
		return nil, err
	}
	recorder, err := journal.NewRecorder(opts.Journal, opts.Outputs)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Toolbox{
		taskID: opts.TaskID, host: opts.Host, coordinator: opts.Coordinator,
		opsConvID: opts.OpsConversationID, classifier: opts.Classifier, reader: opts.Reader,
		recorder: recorder, sessionStore: opts.SessionStore, sandbox: opts.Sandbox,
		memory: opts.Memory, dbReader: opts.DBReader, dbConfig: opts.DBConfig,
		outputs: opts.Outputs, journal: opts.Journal, limits: opts.Limits, logger: logger,
	}, nil
}

func validateLimits(lim Limits) error {
	if lim.ScriptMaxLines == 0 || lim.ScriptMaxLines < -1 {
		return errors.New("verify toolbox: script_max_lines must be -1 or positive")
	}
	if lim.ReadOutputCap <= 0 || lim.ScriptOutputCap <= 0 {
		return errors.New("verify toolbox: output caps must be positive")
	}
	if lim.CommandTimeout <= 0 || lim.CommandTimeoutMax <= 0 {
		return errors.New("verify toolbox: command timeouts must be positive")
	}
	if lim.CommandTimeout > lim.CommandTimeoutMax {
		return errors.New("verify toolbox: command timeout exceeds maximum")
	}
	return nil
}

func (t *Toolbox) noteCode(text string) {
	if t.memory == nil || strings.TrimSpace(text) == "" {
		return
	}
	err := t.memory.Add(memory.Note{
		Source: memory.SourceCode, Scope: memory.ScopeServer, Host: t.host,
		Task: t.taskID, Text: text,
	})
	if err != nil {
		t.logger.Warn("write code memory note failed", "task", string(t.taskID), "error", err)
	}
}

func (t *Toolbox) resolveTimeout(timeoutMS *int) (time.Duration, error) {
	return shared.ResolveTimeout(timeoutMS, t.limits.CommandTimeout, t.limits.CommandTimeoutMax)
}

func (t *Toolbox) readGuard(timeout time.Duration) shared.ReadGuard {
	return shared.ReadGuard{
		TaskID: t.taskID, Actor: journal.ActorVerify,
		Classifier: shared.AsReadClassifier(t.classifier),
		Reader:     t.reader, Recorder: t.recorder, Timeout: timeout, OutputCap: t.limits.ReadOutputCap,
	}
}
