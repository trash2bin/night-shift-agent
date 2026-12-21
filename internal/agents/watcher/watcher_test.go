// watcher_test.go: тесты пробы, разбора, watcher-сессии, вердикта, cooldown/рестарта и гейта.
package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trash2bin/agentygo/agent"
	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"
	"github.com/trash2bin/agentygo/meter"
	"github.com/trash2bin/agentygo/store/filestore"
	"github.com/trash2bin/agentygo/tools"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type gateClassifier struct{}

func (gateClassifier) Classify(command string) gate.Result { return gate.Classify(command) }

type fakeReader struct {
	mu        sync.Mutex
	entries   []target.ScriptedEntry
	calls     []string
	fallback  func(command string) target.Result
	callError error
}

func (f *fakeReader) Read(ctx context.Context, cmd target.Command) (target.Result, error) {
	if err := ctx.Err(); err != nil {
		return target.Result{}, err
	}
	command := ""
	if len(cmd.Argv) == 3 && cmd.Argv[0] == "/bin/bash" && cmd.Argv[1] == "-c" {
		command = cmd.Argv[2]
	} else {
		command = target.CommandLine(cmd.Argv)
	}
	f.mu.Lock()
	f.calls = append(f.calls, command)
	entries := append([]target.ScriptedEntry(nil), f.entries...)
	fallback := f.fallback
	callError := f.callError
	f.mu.Unlock()
	for _, entry := range entries {
		key := target.CommandLine(entry.Argv)
		if len(entry.Argv) == 3 && entry.Argv[0] == "/bin/bash" && entry.Argv[1] == "-c" {
			key = entry.Argv[2]
		}
		if key == command {
			return entry.Result, entry.Err
		}
	}
	if fallback != nil {
		return fallback(command), nil
	}
	if callError != nil {
		return target.Result{}, callError
	}
	return healthyResult(command), nil
}

func (f *fakeReader) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func healthyResult(command string) target.Result {
	switch {
	case strings.HasPrefix(command, "systemctl list-units"):
		return target.Result{}
	case strings.HasPrefix(command, "ss -ltnH"):
		return target.Result{Stdout: []byte("LISTEN 0 128 127.0.0.1:22 0.0.0.0:*\n")}
	case strings.HasPrefix(command, "df -P -k"):
		return target.Result{Stdout: []byte("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000 1000 99000 1% /\n")}
	case strings.HasPrefix(command, "journalctl"):
		return target.Result{}
	default:
		return target.Result{}
	}
}

type fakeCreator struct {
	mu    sync.Mutex
	texts []string
	err   error
}

func (c *fakeCreator) Create(_ context.Context, text string) (domain.TaskID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return "", c.err
	}
	c.texts = append(c.texts, text)
	return domain.TaskID(strconv.Itoa(len(c.texts))), nil
}

func (c *fakeCreator) Texts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

type fakeAgent struct {
	mu       sync.Mutex
	requests []core.StartRequest
	starts   int
	run      func(context.Context, core.StartRequest) (core.SessionResult, error)
	startErr error
}

func (a *fakeAgent) RegisterFront(string) error { return nil }

func (a *fakeAgent) Start(ctx context.Context, req core.StartRequest) (core.Session, error) {
	a.mu.Lock()
	a.starts++
	a.requests = append(a.requests, req)
	run := a.run
	startErr := a.startErr
	id := a.starts
	a.mu.Unlock()
	if startErr != nil {
		return core.Session{}, startErr
	}
	events := make(chan core.Event, 4)
	go func() {
		defer close(events)
		result := core.SessionResult{Status: core.StatusSucceeded, Turns: 1, ToolCalls: 1}
		if run != nil {
			got, err := run(ctx, req)
			if err != nil {
				events <- core.Event{
					Kind:  core.EventFailed,
					Error: err.Error(),
					Result: &core.SessionResult{
						Status: core.StatusFailed, Error: err.Error(),
					},
				}
				return
			}
			result = got
		}
		events <- core.Event{Kind: core.EventCompleted, Result: &result}
	}()
	return core.Session{
		ID: fmt.Sprintf("watcher-%d", id), ConversationID: fmt.Sprintf("watcher-conv-%d", id),
		Events: events,
	}, nil
}

func (a *fakeAgent) Attach(context.Context, string, string) (core.Session, error) {
	return core.Session{}, nil
}
func (a *fakeAgent) Reply(context.Context, string, string, core.Reply) error { return nil }
func (a *fakeAgent) Stop(context.Context, string, string) error              { return nil }
func (a *fakeAgent) State(context.Context, string, string) (core.SessionState, error) {
	return core.SessionState{}, nil
}
func (a *fakeAgent) Active(string, string) bool { return false }

var _ agent.Agent = (*fakeAgent)(nil)

func (a *fakeAgent) startCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.starts
}

func (a *fakeAgent) lastRequest() core.StartRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.requests) == 0 {
		return core.StartRequest{}
	}
	return a.requests[len(a.requests)-1]
}

func testBudget() core.Budget {
	return core.Budget{
		Model: "test/model", Pool: "smart", MaxTurns: 8, MaxToolCalls: 12,
		MaxDurationMillis: int64(time.Minute / time.Millisecond),
	}
}

func verdictRun(ok bool, summary, task string) func(context.Context, core.StartRequest) (core.SessionResult, error) {
	return func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		payload := map[string]any{"ok": ok, "summary": summary}
		if task != "" {
			payload["task"] = task
		}
		raw, _ := json.Marshal(payload)
		if _, err := req.Tools.Execute(context.Background(), "submit_verdict", raw); err != nil {
			return core.SessionResult{}, err
		}
		return core.SessionResult{Status: core.StatusSucceeded, Turns: 2, ToolCalls: 2}, nil
	}
}

func testRecorder(t *testing.T) (*journal.Recorder, *journal.Writer) {
	t.Helper()
	dir := t.TempDir()
	writer, err := journal.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	recorder, err := journal.NewRecorder(writer, outputs)
	if err != nil {
		t.Fatal(err)
	}
	return recorder, writer
}

func testProbe(t *testing.T, reader target.Reader, now time.Time) *Probe {
	t.Helper()
	recorder, _ := testRecorder(t)
	probe, err := NewProbe(ProbeOptions{
		Reader:          reader,
		Classifier:      gateClassifier{},
		Recorder:        recorder,
		Timeout:         time.Second,
		OutputCap:       4096,
		Now:             func() time.Time { return now },
		HTTPSPort:       443,
		DiskUsedPercent: 90,
		CertMinDays:     14,
		BackupMaxAge:    48 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return probe
}

func testWatcher(
	t *testing.T,
	probe *Probe,
	creator TaskCreator,
	fake *fakeAgent,
	statePath string,
	now func() time.Time,
) *Watcher {
	t.Helper()
	w, err := New(Options{
		Probe: probe, Creator: creator, Agent: fake,
		Providers: shared.NewProviders(), Budget: testBudget(), Language: "ru",
		Limits: Limits{
			ReadOutputCap: 4096, CommandTimeout: time.Second,
			CommandTimeoutMax: 5 * time.Second,
		},
		StatePath: statePath, Cooldown: 10 * time.Minute, Interval: time.Minute, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestProbeCommandsAreReadByGate(t *testing.T) {
	commands := []string{
		failedUnitsCommand,
		listenPortsCommand,
		diskUsageCommand,
		oomCommand,
		"curl -skv --max-time 5 https://127.0.0.1:443/",
		target.CommandLine([]string{"find", "/var/backups", "-maxdepth", "2", "-type", "f", "-printf", "%T@ %p\\n"}),
	}
	for _, command := range commands {
		result := gate.Classify(command)
		if result.Class != gate.Read {
			t.Errorf("probe command %q class = %s rule=%s cause=%s, want read",
				command, result.Class, result.Rule, result.Cause)
		}
	}
}

func TestProbeNormalNoSymptomsNoTaskAndNoLLM(t *testing.T) {
	reader := &fakeReader{}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	probe := testProbe(t, reader, now)
	creator := &fakeCreator{}
	agent := &fakeAgent{}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w := testWatcher(t, probe, creator, agent, statePath, func() time.Time { return now })
	id, created, err := w.RunOnce(context.Background())
	if err != nil || created || id != "" {
		t.Fatalf("RunOnce = %q %v %v, want no task", id, created, err)
	}
	if len(creator.Texts()) != 0 {
		t.Fatalf("creator called on healthy server: %v", creator.Texts())
	}
	if agent.startCount() != 0 {
		t.Fatalf("model started on healthy server: %d", agent.startCount())
	}
	if len(reader.Calls()) == 0 {
		t.Fatal("probe did not perform read commands")
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file created without symptoms: %v", err)
	}
}

func TestProbeProblemVerdictCreatesOneTaskAndDeduplicates(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	probe := testProbe(t, reader, now)
	creator := &fakeCreator{}
	agent := &fakeAgent{run: verdictRun(false, "web.service is failed", "Check and fix failed unit web.service")}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	clock := now
	w := testWatcher(t, probe, creator, agent, statePath, func() time.Time { return clock })
	id, created, err := w.RunOnce(context.Background())
	if err != nil || !created || id == "" {
		t.Fatalf("RunOnce = %q %v %v, want created task", id, created, err)
	}
	texts := creator.Texts()
	if len(texts) != 1 || !strings.Contains(texts[0], "web.service") {
		t.Fatalf("creator texts = %v", texts)
	}
	if agent.startCount() != 1 {
		t.Fatalf("model starts = %d, want 1", agent.startCount())
	}
	req := agent.lastRequest()
	if !strings.Contains(req.SystemPrompt, "background watcher agent") {
		t.Fatalf("watcher system prompt = %q", req.SystemPrompt)
	}
	if !req.Ephemeral || req.Options == nil || !req.Options.DisableAskUser {
		t.Fatalf("watcher request flags = ephemeral:%v options:%+v", req.Ephemeral, req.Options)
	}
	if req.Budget == nil || req.Budget.MaxTurns != 8 || req.Budget.MaxToolCalls != 12 {
		t.Fatalf("watcher budget = %+v", req.Budget)
	}
	if info, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("state mode = %o, want 600", info.Mode().Perm())
	}
	// Повторный тик в пределах cooldown не создаёт новую задачу и не зовёт модель.
	if id, created, err := w.RunOnce(context.Background()); err != nil || created || id != "" {
		t.Fatalf("second RunOnce = %q %v %v, want dedup", id, created, err)
	}
	if len(creator.Texts()) != 1 || agent.startCount() != 1 {
		t.Fatalf("repeat created duplicate work: texts=%v starts=%d", creator.Texts(), agent.startCount())
	}
	// После истечения cooldown симптом снова создаёт задачу.
	clock = now.Add(11 * time.Minute)
	if _, created, err := w.RunOnce(context.Background()); err != nil || !created {
		t.Fatalf("after cooldown created=%v err=%v", created, err)
	}
	if len(creator.Texts()) != 2 || agent.startCount() != 2 {
		t.Fatalf("after cooldown texts = %v starts=%d", creator.Texts(), agent.startCount())
	}
}

func TestWatcherFalseAlarmNoTaskAndCooldown(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	probe := testProbe(t, reader, now)
	creator := &fakeCreator{}
	agent := &fakeAgent{run: verdictRun(true, "service is intentionally stopped", "")}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w := testWatcher(t, probe, creator, agent, statePath, func() time.Time { return now })
	id, created, err := w.RunOnce(context.Background())
	if err != nil || created || id != "" {
		t.Fatalf("false alarm RunOnce = %q %v %v, want no task", id, created, err)
	}
	if len(creator.Texts()) != 0 || agent.startCount() != 1 {
		t.Fatalf("false alarm texts=%v starts=%d", creator.Texts(), agent.startCount())
	}
	if keys := w.StateSnapshot(); len(keys) != 1 || keys[0] != "failed-unit:web.service" {
		t.Fatalf("false alarm fingerprints = %v", keys)
	}
	if _, created, err := w.RunOnce(context.Background()); err != nil || created || agent.startCount() != 1 {
		t.Fatalf("false alarm cooldown created=%v starts=%d err=%v", created, agent.startCount(), err)
	}
}

func TestWatcherToolsAreOnlyReadOnlyBashAndVerdict(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	probe := testProbe(t, reader, now)
	creator := &fakeCreator{}
	agent := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		defs, err := req.Tools.Discover(context.Background(), nil)
		if err != nil {
			return core.SessionResult{}, err
		}
		names := make([]string, 0, len(defs))
		for _, def := range defs {
			names = append(names, def.Name)
		}
		if len(names) != 2 || names[0] != "bash" || names[1] != "submit_verdict" {
			return core.SessionResult{}, fmt.Errorf("unexpected tools: %v", names)
		}
		if _, err := req.Tools.Execute(context.Background(), "bash", json.RawMessage(`{"command":"rm -rf /tmp/x"}`)); err == nil {
			return core.SessionResult{}, errors.New("mutating bash was not refused")
		}
		raw, _ := json.Marshal(map[string]any{
			"ok": false, "summary": "failed unit", "task": "Fix failed unit web.service",
		})
		if _, err := req.Tools.Execute(context.Background(), "submit_verdict", raw); err != nil {
			return core.SessionResult{}, err
		}
		return core.SessionResult{Status: core.StatusSucceeded, Turns: 2, ToolCalls: 2}, nil
	}}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w := testWatcher(t, probe, creator, agent, statePath, func() time.Time { return now })
	if _, created, err := w.RunOnce(context.Background()); err != nil || !created {
		t.Fatalf("RunOnce created=%v err=%v", created, err)
	}
}

func TestWatcherStateSurvivesRestart(t *testing.T) {
	failed := target.Result{Stdout: []byte("● db.service loaded failed failed DB\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	creator := &fakeCreator{}
	agent := &fakeAgent{run: verdictRun(false, "db.service is failed", "Fix failed unit db.service")}
	first := testWatcher(t, testProbe(t, reader, now), creator, agent, statePath, func() time.Time { return now })
	if _, created, err := first.RunOnce(context.Background()); err != nil || !created {
		t.Fatalf("first RunOnce created=%v err=%v", created, err)
	}
	restarted := testWatcher(t, testProbe(t, reader, now), creator, &fakeAgent{}, statePath, func() time.Time { return now })
	if keys := restarted.StateSnapshot(); len(keys) != 1 || keys[0] != "failed-unit:db.service" {
		t.Fatalf("restored fingerprints = %v", keys)
	}
	if id, created, err := restarted.RunOnce(context.Background()); err != nil || created || id != "" {
		t.Fatalf("restarted RunOnce = %q %v %v, want dedup from disk", id, created, err)
	}
	if len(creator.Texts()) != 1 {
		t.Fatalf("restart created duplicate task: %v", creator.Texts())
	}
}

func TestProbeParsersAndThresholds(t *testing.T) {
	failed := parseFailedUnits("● web.service loaded failed failed Web\n* api.timer loaded failed failed Timer\nweb.service loaded failed failed Web\n")
	if len(failed) != 2 || failed[0].Fingerprint != "failed-unit:web.service" || failed[1].Fingerprint != "failed-unit:api.timer" {
		t.Fatalf("failed units = %+v", failed)
	}
	ports := parseListeningPorts("LISTEN 0 128 0.0.0.0:443 0.0.0.0:*\nLISTEN 0 128 [::]:80 [::]:*\n")
	if !ports[443] || !ports[80] {
		t.Fatalf("ports = %v", ports)
	}
	disk := parseDiskUsage("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100 95 5 95% /\n/dev/sdb1 100 2 98 2% /data\n", 90)
	if len(disk) != 1 || disk[0].Fingerprint != "disk-usage:/" {
		t.Fatalf("disk = %+v", disk)
	}
	if expiry, ok := parseCertExpiry("*  expire date: Dec 21 12:00:00 2026 GMT\n"); !ok || expiry.Year() != 2026 {
		t.Fatalf("cert expiry = %v ok=%v", expiry, ok)
	}
	oom := parseOOM("some line\nOut of memory: Killed process 123 (python3)\n")
	if len(oom) != 1 || oom[0].Fingerprint != "oom-kernel" {
		t.Fatalf("oom = %+v", oom)
	}
	latest, ok := parseBackupLatest("1700000000.5 /var/backups/a.dump\n1800000000.25 /var/backups/b.dump\n")
	if !ok || latest.Unix() != 1800000000 {
		t.Fatalf("backup latest = %v ok=%v", latest, ok)
	}
}

func TestProbeHTTPSAndBackupSymptoms(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	stale := now.Add(-72 * time.Hour)
	backupOut := strconv.FormatFloat(float64(stale.UnixNano())/1e9, 'f', 6, 64) + " /var/backups/a.dump\n"
	reader := &fakeReader{fallback: func(command string) target.Result {
		switch {
		case strings.HasPrefix(command, "ss -ltnH"):
			return target.Result{Stdout: []byte("LISTEN 0 128 0.0.0.0:443 0.0.0.0:*\n")}
		case strings.HasPrefix(command, "curl -skv"):
			return target.Result{Stderr: []byte("*  expire date: Dec 25 12:00:00 2026 GMT\n")}
		case strings.HasPrefix(command, "find /var/backups"):
			return target.Result{Stdout: []byte(backupOut)}
		default:
			return healthyResult(command)
		}
	}}
	recorder, _ := testRecorder(t)
	probe, err := NewProbe(ProbeOptions{
		Reader: reader, Classifier: gateClassifier{}, Recorder: recorder,
		Timeout: time.Second, OutputCap: 4096, Now: func() time.Time { return now },
		HTTPSPort: 443, DiskUsedPercent: 90, CertMinDays: 14,
		BackupMaxAge: 48 * time.Hour, BackupDirs: []string{"/var/backups"},
	})
	if err != nil {
		t.Fatal(err)
	}
	symptoms, err := probe.Symptoms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, symptom := range symptoms {
		found[symptom.Fingerprint] = true
	}
	if !found["https-cert:443"] || !found["backup-stale:/var/backups"] {
		t.Fatalf("symptoms = %+v", symptoms)
	}
}

func TestWatcherCreatorErrorDoesNotUpdateState(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	creator := &fakeCreator{err: errors.New("boom")}
	agent := &fakeAgent{run: func(_ context.Context, req core.StartRequest) (core.SessionResult, error) {
		raw, _ := json.Marshal(map[string]any{
			"ok": false, "summary": "failed unit", "task": "Fix failed unit web.service",
		})
		if _, err := req.Tools.Execute(context.Background(), "submit_verdict", raw); err == nil {
			return core.SessionResult{}, errors.New("creator error was not propagated")
		}
		return core.SessionResult{Status: core.StatusSucceeded}, nil
	}}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w := testWatcher(t, testProbe(t, reader, now), creator, agent, statePath, func() time.Time { return now })
	if _, created, err := w.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("RunOnce error=%v created=%v", err, created)
	}
	if keys := w.StateSnapshot(); len(keys) != 0 {
		t.Fatalf("state updated despite creator error: %v", keys)
	}
}

func TestWatcherStartErrorDoesNotUpdateState(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	agent := &fakeAgent{startErr: errors.New("llm down")}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w := testWatcher(t, testProbe(t, reader, now), &fakeCreator{}, agent, statePath, func() time.Time { return now })
	if _, created, err := w.RunOnce(context.Background()); err == nil || created {
		t.Fatalf("RunOnce error=%v created=%v", err, created)
	}
	if keys := w.StateSnapshot(); len(keys) != 0 {
		t.Fatalf("state updated despite start error: %v", keys)
	}
}

func TestWatcherRunsEphemeralCoreSessionWithOwnPrompt(t *testing.T) {
	failed := target.Result{Stdout: []byte("● web.service loaded failed failed Web\n")}
	reader := &fakeReader{entries: []target.ScriptedEntry{{Argv: []string{"/bin/bash", "-c", failedUnitsCommand}, Result: failed}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	model := &corellm.ScriptedClient{Responses: []corellm.Response{
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{
			Kind: "tool_call",
			ToolCall: &core.ToolCall{
				ID: "call-1", Name: "submit_verdict",
				Arguments: json.RawMessage(`{"ok":false,"summary":"web.service is failed","task":"Check and fix failed unit web.service"}`),
			},
		}}}},
		{Message: core.Message{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: "done"}}}},
	}}
	engineStore, err := filestore.Open(filestore.Config{Root: t.TempDir(), DefaultBudget: testBudget()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agent.NewService(agent.Dependencies{
		LLM:           model,
		Tools:         func(core.SessionRef) tools.ToolProvider { return nil },
		Sessions:      engineStore,
		Plans:         engineStore,
		SessionSink:   engineStore,
		UsageSink:     engineStore,
		Conversations: engineStore,
		Index:         engineStore,
		Guard:         agent.NilGuard{},
		Meter:         meter.Noop{},
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Loop: core.LoopConfig{
			ExtraTurns: 2, MaxToolParallelism: 2, ToolRatePerSecond: 50,
			ToolRateBurst: 10, ParkingTTLMillis: 60000,
			WrapUpPrompt: "stop and summarize",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterFront(shared.FrontID); err != nil {
		t.Fatal(err)
	}
	creator := &fakeCreator{}
	statePath := filepath.Join(t.TempDir(), "watcher-state.json")
	w, err := New(Options{
		Probe: testProbe(t, reader, now), Creator: creator, Agent: svc,
		Providers: shared.NewProviders(), Budget: testBudget(), Language: "ru",
		Limits: Limits{
			ReadOutputCap: 4096, CommandTimeout: time.Second,
			CommandTimeoutMax: 5 * time.Second,
		},
		StatePath: statePath, Cooldown: 10 * time.Minute, Interval: time.Minute,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	id, created, err := w.RunOnce(context.Background())
	if err != nil || !created || id == "" {
		t.Fatalf("RunOnce = %q %v %v, want created task", id, created, err)
	}
	if len(creator.Texts()) != 1 || !strings.Contains(creator.Texts()[0], "web.service") {
		t.Fatalf("creator texts = %v", creator.Texts())
	}
	if len(model.Requests) == 0 {
		t.Fatal("model was not called")
	}
	req := model.Requests[0]
	if !strings.Contains(req.SystemPrompt, "background watcher agent") {
		t.Fatalf("system prompt = %q", req.SystemPrompt)
	}
	offered := map[string]bool{}
	for _, def := range req.Tools {
		offered[def.Name] = true
		if def.Control {
			t.Fatalf("watcher tool %q must not be control", def.Name)
		}
	}
	if len(offered) != 2 || !offered["bash"] || !offered["submit_verdict"] {
		t.Fatalf("watcher tools = %v", offered)
	}
}
