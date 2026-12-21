// probe.go: read-only проба watcher через общий гейт и target.Reader без мутирующих вызовов.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/agents/shared"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// технический task для журнала фоновых проб watcher (до создания задачи).
const ProbeTaskID domain.TaskID = "0"

const (
	failedUnitsCommand = "systemctl list-units --failed --no-legend --plain --no-pager"
	listenPortsCommand = "ss -ltnH"
	diskUsageCommand   = "df -P -k"
)

const oomCommand = "journalctl -k --no-pager -n 200"

// обнаруженная пробой аномалия с устойчивым отпечатком для дедупликации.
type Symptom struct {
	Kind        string
	Fingerprint string
	Detail      string
}

// гейт команд, общий с ops/verify.
type Classifier interface {
	Classify(command string) gate.Result
}

// зависимости и пороги детерминированной пробы.
type ProbeOptions struct {
	Reader          target.Reader
	Classifier      Classifier
	Recorder        *journal.Recorder
	Logger          *slog.Logger
	Timeout         time.Duration
	OutputCap       int
	Now             func() time.Time
	HTTPSPort       int
	ExpectedPorts   []int
	DiskUsedPercent int
	CertMinDays     int
	BackupMaxAge    time.Duration
	BackupDirs      []string
}

// Probe выполняет фиксированный набор read-команд и возвращает симптомы.
type Probe struct {
	reader          target.Reader
	classifier      Classifier
	recorder        *journal.Recorder
	logger          *slog.Logger
	timeout         time.Duration
	outputCap       int
	nowFn           func() time.Time
	httpsPort       int
	expectedPorts   []int
	diskUsedPercent int
	certMinDays     int
	backupMaxAge    time.Duration
	backupDirs      []string
}

// NewProbe проверяет зависимости и пороги пробы.
func NewProbe(opts ProbeOptions) (*Probe, error) {
	switch {
	case opts.Reader == nil:
		return nil, errors.New("watcher probe: target reader is required")
	case opts.Classifier == nil:
		return nil, errors.New("watcher probe: classifier is required")
	case opts.Recorder == nil:
		return nil, errors.New("watcher probe: journal recorder is required")
	case opts.Timeout <= 0:
		return nil, errors.New("watcher probe: timeout must be positive")
	case opts.OutputCap <= 0:
		return nil, errors.New("watcher probe: output cap must be positive")
	case opts.HTTPSPort < 1 || opts.HTTPSPort > 65535:
		return nil, errors.New("watcher probe: https port must be between 1 and 65535")
	case opts.DiskUsedPercent < 1 || opts.DiskUsedPercent > 100:
		return nil, errors.New("watcher probe: disk used percent must be between 1 and 100")
	case opts.CertMinDays < 0:
		return nil, errors.New("watcher probe: cert min days must not be negative")
	case opts.BackupMaxAge <= 0:
		return nil, errors.New("watcher probe: backup max age must be positive")
	}
	for _, port := range opts.ExpectedPorts {
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("watcher probe: expected port %d is invalid", port)
		}
	}
	for _, dir := range opts.BackupDirs {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir ||
			strings.ContainsAny(dir, "\x00\r") || strings.Contains(dir, "\n") {
			return nil, fmt.Errorf("watcher probe: backup dir %q must be a clean absolute path", dir)
		}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Probe{
		reader:          opts.Reader,
		classifier:      opts.Classifier,
		recorder:        opts.Recorder,
		logger:          logger,
		timeout:         opts.Timeout,
		outputCap:       opts.OutputCap,
		nowFn:           nowFn,
		httpsPort:       opts.HTTPSPort,
		expectedPorts:   append([]int(nil), opts.ExpectedPorts...),
		diskUsedPercent: opts.DiskUsedPercent,
		certMinDays:     opts.CertMinDays,
		backupMaxAge:    opts.BackupMaxAge,
		backupDirs:      append([]string(nil), opts.BackupDirs...),
	}, nil
}

// Symptoms выполняет все read-пробы и возвращает найденные симптомы.
func (p *Probe) Symptoms(ctx context.Context) ([]Symptom, error) {
	var symptoms []Symptom
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if res, ok, err := p.read(ctx, failedUnitsCommand); err != nil {
		return nil, err
	} else if ok && res.ExitCode == 0 {
		symptoms = append(symptoms, parseFailedUnits(string(res.Stdout))...)
	}

	ports := map[int]bool{}
	if res, ok, err := p.read(ctx, listenPortsCommand); err != nil {
		return nil, err
	} else if ok && res.ExitCode == 0 {
		ports = parseListeningPorts(string(res.Stdout))
	}
	for _, port := range p.expectedPorts {
		if !ports[port] {
			symptoms = append(symptoms, Symptom{
				Kind:        "port-missing",
				Fingerprint: fmt.Sprintf("port-missing:%d", port),
				Detail:      fmt.Sprintf("no TCP listener on expected port %d", port),
			})
		}
	}

	if res, ok, err := p.read(ctx, diskUsageCommand); err != nil {
		return nil, err
	} else if ok && res.ExitCode == 0 {
		symptoms = append(symptoms, parseDiskUsage(string(res.Stdout), p.diskUsedPercent)...)
	}

	if res, ok, err := p.read(ctx, oomCommand); err != nil {
		return nil, err
	} else if ok && res.ExitCode == 0 {
		symptoms = append(symptoms, parseOOM(string(res.Stdout))...)
	}

	if ports[p.httpsPort] {
		httpsSymptoms, err := p.checkHTTPS(ctx)
		if err != nil {
			return nil, err
		}
		symptoms = append(symptoms, httpsSymptoms...)
	}
	backupSymptoms, err := p.checkBackups(ctx)
	if err != nil {
		return nil, err
	}
	symptoms = append(symptoms, backupSymptoms...)
	sortSymptoms(symptoms)
	return symptoms, nil
}

func (p *Probe) checkHTTPS(ctx context.Context) ([]Symptom, error) {
	command := fmt.Sprintf("curl -skv --max-time 5 https://127.0.0.1:%d/", p.httpsPort)
	res, ok, err := p.read(ctx, command)
	if err != nil || !ok {
		return nil, err
	}
	detail := strings.TrimSpace(string(res.Stderr))
	if res.ExitCode != 0 || res.TimedOut {
		return []Symptom{{
			Kind:        "https-down",
			Fingerprint: fmt.Sprintf("https-down:%d", p.httpsPort),
			Detail:      fmt.Sprintf("HTTPS on port %d failed: %s", p.httpsPort, truncateText(detail, 200)),
		}}, nil
	}
	if expiry, found := parseCertExpiry(detail); found {
		days := p.nowFn().UTC().Sub(expiry).Hours() / 24
		remaining := -days
		if remaining < float64(p.certMinDays) {
			return []Symptom{{
				Kind:        "https-cert-expiring",
				Fingerprint: fmt.Sprintf("https-cert:%d", p.httpsPort),
				Detail: fmt.Sprintf("HTTPS certificate on port %d expires at %s (%.1f days left)",
					p.httpsPort, expiry.UTC().Format(time.RFC3339), remaining),
			}}, nil
		}
	}
	return nil, nil
}

func (p *Probe) checkBackups(ctx context.Context) ([]Symptom, error) {
	var symptoms []Symptom
	now := p.nowFn().UTC()
	for _, dir := range p.backupDirs {
		command := target.CommandLine([]string{"find", dir, "-maxdepth", "2", "-type", "f", "-printf", "%T@ %p\\n"})
		res, ok, err := p.read(ctx, command)
		if err != nil {
			return nil, err
		}
		if !ok || res.ExitCode != 0 {
			continue
		}
		latest, found := parseBackupLatest(string(res.Stdout))
		if !found {
			symptoms = append(symptoms, Symptom{
				Kind:        "backup-missing",
				Fingerprint: "backup-missing:" + dir,
				Detail:      "no backup files found in " + dir,
			})
			continue
		}
		age := now.Sub(latest)
		if age > p.backupMaxAge {
			symptoms = append(symptoms, Symptom{
				Kind:        "backup-stale",
				Fingerprint: "backup-stale:" + dir,
				Detail: fmt.Sprintf("latest backup in %s is older than %s (age %s)",
					dir, p.backupMaxAge, age.Round(time.Minute)),
			})
		}
	}
	return symptoms, nil
}

func (p *Probe) read(ctx context.Context, command string) (target.Result, bool, error) {
	if result := p.classifier.Classify(command); result.Class != gate.Read {
		p.logger.Warn("watcher probe command refused by gate",
			"command", command, "class", result.Class, "rule", result.Rule)
		return target.Result{}, false, nil
	}
	res, err := shared.ReadCommand(ctx, shared.ReadOptions{
		TaskID:    ProbeTaskID,
		Actor:     journal.ActorWatcher,
		Command:   command,
		Timeout:   p.timeout,
		OutputCap: p.outputCap,
		Reader:    p.reader,
		Recorder:  p.recorder,
		Logger:    p.logger,
	})
	if err != nil {
		return res, false, err
	}
	return res, true, nil
}
