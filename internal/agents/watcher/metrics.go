// metrics.go: метрики сервера из простых read-команд и разбор их вывода.
package watcher

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// DiskMetric заполнение одной файловой системы из df.
type DiskMetric struct {
	Filesystem  string `json:"filesystem"`
	Mount       string `json:"mount"`
	UsedPercent int    `json:"used_percent"`
	UsedKB      uint64 `json:"used_kb"`
	TotalKB     uint64 `json:"total_kb"`
}

// HTTPSMetric состояние HTTPS и сертификата.
type HTTPSMetric struct {
	Port          int        `json:"port"`
	Listening     bool       `json:"listening"`
	Reachable     bool       `json:"reachable"`
	CertExpiresAt *time.Time `json:"cert_expires_at,omitempty"`
	CertDaysLeft  *float64   `json:"cert_days_left,omitempty"`
}

// BackupMetric свежесть последнего файла в каталоге бэкапов.
type BackupMetric struct {
	Dir        string     `json:"dir"`
	Checked    bool       `json:"checked"`
	LatestAt   *time.Time `json:"latest_at,omitempty"`
	AgeSeconds *float64   `json:"age_seconds,omitempty"`
}

// TargetMetrics наблюдаемые показатели сервера без мутирующих действий.
type TargetMetrics struct {
	CollectedAt          time.Time      `json:"collected_at"`
	Load1                float64        `json:"load1"`
	Load5                float64        `json:"load5"`
	Load15               float64        `json:"load15"`
	UptimeSeconds        float64        `json:"uptime_seconds"`
	MemoryTotalBytes     uint64         `json:"memory_total_bytes"`
	MemoryAvailableBytes uint64         `json:"memory_available_bytes"`
	MemoryUsedPercent    float64        `json:"memory_used_percent"`
	Disks                []DiskMetric   `json:"disks"`
	FailedUnits          []string       `json:"failed_units"`
	ListeningPorts       []int          `json:"listening_ports"`
	HTTPS                *HTTPSMetric   `json:"https,omitempty"`
	Backups              []BackupMetric `json:"backups"`
	OOMEvents            int            `json:"oom_events"`
}

func parseLoadAvg(out string) (float64, float64, float64, bool) {
	fields := strings.Fields(out)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	values := make([]float64, 3)
	for i := range 3 {
		value, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			return 0, 0, 0, false
		}
		values[i] = value
	}
	return values[0], values[1], values[2], true
}

func parseUptime(out string) (float64, bool) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

func parseMemInfo(out string) (uint64, uint64, bool) {
	var totalKB, availableKB, freeKB uint64
	var hasTotal, hasAvailable, hasFree bool
	for line := range strings.SplitSeq(out, "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		value, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "MemTotal":
			totalKB, hasTotal = value, true
		case "MemAvailable":
			availableKB, hasAvailable = value, true
		case "MemFree":
			freeKB, hasFree = value, true
		}
	}
	if !hasTotal || totalKB == 0 {
		return 0, 0, false
	}
	if !hasAvailable {
		if !hasFree {
			return uint64(totalKB) * 1024, 0, true
		}
		availableKB = freeKB
	}
	if availableKB > totalKB {
		availableKB = totalKB
	}
	return totalKB * 1024, availableKB * 1024, true
}

func memoryUsedPercent(total, available uint64) float64 {
	if total == 0 {
		return 0
	}
	if available > total {
		available = total
	}
	return float64(total-available) * 100 / float64(total)
}

func parseDiskMetrics(out string) []DiskMetric {
	var disks []DiskMetric
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] == "Filesystem" {
			continue
		}
		capacity := strings.TrimSuffix(fields[len(fields)-2], "%")
		usedPercent, err := strconv.Atoi(capacity)
		if err != nil {
			continue
		}
		totalKB, errTotal := strconv.ParseUint(fields[1], 10, 64)
		usedKB, errUsed := strconv.ParseUint(fields[2], 10, 64)
		if errTotal != nil || errUsed != nil {
			continue
		}
		disks = append(disks, DiskMetric{
			Filesystem: fields[0], Mount: fields[len(fields)-1],
			UsedPercent: usedPercent, UsedKB: usedKB, TotalKB: totalKB,
		})
	}
	return disks
}

func parseFailedUnitNames(out string) []string {
	seen := map[string]bool{}
	var names []string
	for line := range strings.SplitSeq(out, "\n") {
		for field := range strings.FieldsSeq(strings.TrimSpace(line)) {
			if unitNameRE.MatchString(field) {
				if !seen[field] {
					seen[field] = true
					names = append(names, field)
				}
				break
			}
		}
	}
	sort.Strings(names)
	return names
}

func sortedPorts(ports map[int]bool) []int {
	out := make([]int, 0, len(ports))
	for port, listening := range ports {
		if listening {
			out = append(out, port)
		}
	}
	sort.Ints(out)
	return out
}

func parseOOMCount(out string) int {
	count := 0
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && oomLineRE.MatchString(line) {
			count++
		}
	}
	return count
}
