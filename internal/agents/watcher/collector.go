// collector.go: пассивный сбор метрик сервера простыми read-командами через гейт и target.Reader.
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

// технический task для журнала фоновых действий watcher и сбора метрик.
const BackgroundTaskID domain.TaskID = "0"

const (
	failedUnitsCommand = "systemctl list-units --failed --no-legend --plain --no-pager"
	listenPortsCommand = "ss -ltnH"
	diskUsageCommand   = "df -P -k"
	oomCommand         = "journalctl -k --no-pager -n 200"
	loadAvgCommand     = "cat /proc/loadavg"
	uptimeCommand      = "cat /proc/uptime"
	memInfoCommand     = "cat /proc/meminfo"
)

// гейт команд, общий с ops/verify.
type Classifier interface {
	Classify(command string) gate.Result
}

// MetricsOptions зависимости сбора простых метрик сервера.
type MetricsOptions struct {
	Reader     target.Reader
	Classifier Classifier
	Recorder   *journal.Recorder
	Logger     *slog.Logger
	Timeout    time.Duration
	OutputCap  int
	Now        func() time.Time
	HTTPSPort  int
	BackupDirs []string
}

// MetricsCollector собирает базовые метрики сервера без порогов и симптомов.
type MetricsCollector struct {
	reader     target.Reader
	classifier Classifier
	recorder   *journal.Recorder
	logger     *slog.Logger
	timeout    time.Duration
	outputCap  int
	nowFn      func() time.Time
	httpsPort  int
	backupDirs []string
}

// NewMetricsCollector проверяет зависимости сбора метрик.
func NewMetricsCollector(opts MetricsOptions) (*MetricsCollector, error) {
	switch {
	case opts.Reader == nil:
		return nil, errors.New("metrics collector: target reader is required")
	case opts.Classifier == nil:
		return nil, errors.New("metrics collector: classifier is required")
	case opts.Recorder == nil:
		return nil, errors.New("metrics collector: journal recorder is required")
	case opts.Timeout <= 0:
		return nil, errors.New("metrics collector: timeout must be positive")
	case opts.OutputCap <= 0:
		return nil, errors.New("metrics collector: output cap must be positive")
	case opts.HTTPSPort < 1 || opts.HTTPSPort > 65535:
		return nil, errors.New("metrics collector: https port must be between 1 and 65535")
	}
	for _, dir := range opts.BackupDirs {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir ||
			strings.ContainsAny(dir, "\x00\r") || strings.Contains(dir, "\n") {
			return nil, fmt.Errorf("metrics collector: backup dir %q must be a clean absolute path", dir)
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
	return &MetricsCollector{
		reader: opts.Reader, classifier: opts.Classifier, recorder: opts.Recorder,
		logger: logger, timeout: opts.Timeout, outputCap: opts.OutputCap, nowFn: nowFn,
		httpsPort: opts.HTTPSPort, backupDirs: append([]string(nil), opts.BackupDirs...),
	}, nil
}

// Collect выполняет простые read-команды и возвращает метрики сервера.
func (c *MetricsCollector) Collect(ctx context.Context) (TargetMetrics, error) {
	if err := ctx.Err(); err != nil {
		return TargetMetrics{}, err
	}
	metrics := TargetMetrics{
		CollectedAt:    c.nowFn().UTC(),
		Disks:          []DiskMetric{},
		FailedUnits:    []string{},
		ListeningPorts: []int{},
		Backups:        []BackupMetric{},
	}
	if res, ok, err := c.read(ctx, loadAvgCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		if l1, l5, l15, parsed := parseLoadAvg(string(res.Stdout)); parsed {
			metrics.Load1, metrics.Load5, metrics.Load15 = l1, l5, l15
		}
	}
	if res, ok, err := c.read(ctx, uptimeCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		if uptime, parsed := parseUptime(string(res.Stdout)); parsed {
			metrics.UptimeSeconds = uptime
		}
	}
	if res, ok, err := c.read(ctx, memInfoCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		if total, available, parsed := parseMemInfo(string(res.Stdout)); parsed {
			metrics.MemoryTotalBytes = total
			metrics.MemoryAvailableBytes = available
			metrics.MemoryUsedPercent = memoryUsedPercent(total, available)
		}
	}
	if res, ok, err := c.read(ctx, failedUnitsCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		metrics.FailedUnits = parseFailedUnitNames(string(res.Stdout))
	}
	ports := map[int]bool{}
	if res, ok, err := c.read(ctx, listenPortsCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		ports = parseListeningPorts(string(res.Stdout))
	}
	metrics.ListeningPorts = sortedPorts(ports)
	if res, ok, err := c.read(ctx, diskUsageCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		metrics.Disks = parseDiskMetrics(string(res.Stdout))
	}
	if res, ok, err := c.read(ctx, oomCommand); err != nil {
		return TargetMetrics{}, err
	} else if ok && res.ExitCode == 0 {
		metrics.OOMEvents = parseOOMCount(string(res.Stdout))
	}
	httpsMetric := HTTPSMetric{Port: c.httpsPort, Listening: ports[c.httpsPort]}
	if httpsMetric.Listening {
		got, err := c.observeHTTPS(ctx)
		if err != nil {
			return TargetMetrics{}, err
		}
		httpsMetric = got
	}
	metrics.HTTPS = &httpsMetric
	backups, err := c.observeBackups(ctx)
	if err != nil {
		return TargetMetrics{}, err
	}
	metrics.Backups = backups
	return metrics, nil
}

func (c *MetricsCollector) observeHTTPS(ctx context.Context) (HTTPSMetric, error) {
	metric := HTTPSMetric{Port: c.httpsPort, Listening: true}
	command := fmt.Sprintf("curl -skv --max-time 5 https://127.0.0.1:%d/", c.httpsPort)
	res, ok, err := c.read(ctx, command)
	if err != nil || !ok {
		return metric, err
	}
	if res.ExitCode != 0 || res.TimedOut {
		return metric, nil
	}
	metric.Reachable = true
	if expiry, found := parseCertExpiry(strings.TrimSpace(string(res.Stderr))); found {
		metric.CertExpiresAt = &expiry
		remaining := expiry.Sub(c.nowFn().UTC()).Hours() / 24
		metric.CertDaysLeft = &remaining
	}
	return metric, nil
}

func (c *MetricsCollector) observeBackups(ctx context.Context) ([]BackupMetric, error) {
	metrics := make([]BackupMetric, 0, len(c.backupDirs))
	now := c.nowFn().UTC()
	for _, dir := range c.backupDirs {
		metric := BackupMetric{Dir: dir}
		command := target.CommandLine([]string{"find", dir, "-maxdepth", "2", "-type", "f", "-printf", "%T@ %p\\n"})
		res, ok, err := c.read(ctx, command)
		if err != nil {
			return nil, err
		}
		if !ok || res.ExitCode != 0 {
			metrics = append(metrics, metric)
			continue
		}
		metric.Checked = true
		if latest, found := parseBackupLatest(string(res.Stdout)); found {
			age := now.Sub(latest)
			ageSeconds := age.Seconds()
			metric.LatestAt = &latest
			metric.AgeSeconds = &ageSeconds
		}
		metrics = append(metrics, metric)
	}
	return metrics, nil
}

func (c *MetricsCollector) read(ctx context.Context, command string) (target.Result, bool, error) {
	if result := c.classifier.Classify(command); result.Class != gate.Read {
		c.logger.Warn("metrics collection command refused by gate",
			"command", command, "class", result.Class, "rule", result.Rule)
		return target.Result{}, false, nil
	}
	res, err := shared.ReadCommand(ctx, shared.ReadOptions{
		TaskID:    BackgroundTaskID,
		Actor:     journal.ActorSystem,
		Command:   command,
		Timeout:   c.timeout,
		OutputCap: c.outputCap,
		Reader:    c.reader,
		Recorder:  c.recorder,
		Logger:    c.logger,
	})
	if err != nil {
		return res, false, err
	}
	return res, true, nil
}
