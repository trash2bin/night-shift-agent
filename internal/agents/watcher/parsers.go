// parsers.go: разбор вывода read-команд пробы watcher и стабильные отпечатки симптомов.
package watcher

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	unitNameRE = regexp.MustCompile(`^[A-Za-z0-9@_.:-]+\.(service|socket|timer|mount|automount|path|target|slice|scope|swap|device)$`)
	oomLineRE  = regexp.MustCompile(`(?i)(out of memory|oom-kill|killed process)`)
)

// parseFailedUnits разбирает вывод `systemctl list-units --failed`.
func parseFailedUnits(out string) []Symptom {
	seen := map[string]bool{}
	var symptoms []Symptom
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		unit := ""
		for _, field := range fields {
			if unitNameRE.MatchString(field) {
				unit = field
				break
			}
		}
		if unit == "" || seen[unit] {
			continue
		}
		seen[unit] = true
		symptoms = append(symptoms, Symptom{
			Kind:        "failed-unit",
			Fingerprint: "failed-unit:" + unit,
			Detail:      "failed systemd unit " + unit,
		})
	}
	return symptoms
}

// parseListeningPorts разбирает локальные порты LISTEN из `ss -ltnH`.
func parseListeningPorts(out string) map[int]bool {
	ports := map[int]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "LISTEN" {
			continue
		}
		local := fields[3]
		idx := strings.LastIndex(local, ":")
		if idx < 0 || idx == len(local)-1 {
			continue
		}
		port, err := strconv.Atoi(local[idx+1:])
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		ports[port] = true
	}
	return ports
}

// parseDiskUsage разбирает `df -P -k` и возвращает заполненные выше порога ФС.
func parseDiskUsage(out string, threshold int) []Symptom {
	var symptoms []Symptom
	seen := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] == "Filesystem" {
			continue
		}
		capacity := strings.TrimSuffix(fields[len(fields)-2], "%")
		used, err := strconv.Atoi(capacity)
		if err != nil || used < threshold {
			continue
		}
		mount := strings.Join(fields[len(fields)-1:], " ")
		if seen[mount] {
			continue
		}
		seen[mount] = true
		symptoms = append(symptoms, Symptom{
			Kind:        "disk-usage",
			Fingerprint: "disk-usage:" + mount,
			Detail:      fmt.Sprintf("filesystem %s is %d%% full", mount, used),
		})
	}
	return symptoms
}

// parseCertExpiry находит срок сертификата в stderr `curl -v`.
func parseCertExpiry(stderr string) (time.Time, bool) {
	for line := range strings.SplitSeq(stderr, "\n") {
		lower := strings.ToLower(line)
		idx := strings.Index(lower, "expire date:")
		if idx < 0 {
			continue
		}
		raw := strings.TrimSpace(line[idx+len("expire date:"):])
		parsed, err := time.Parse("Jan _2 15:04:05 2006 MST", raw)
		if err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// parseOOM ищет строки OOM в выводе journalctl.
func parseOOM(out string) []Symptom {
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && oomLineRE.MatchString(line) {
			return []Symptom{{
				Kind:        "oom-kernel",
				Fingerprint: "oom-kernel",
				Detail:      "kernel OOM event: " + truncateText(line, 200),
			}}
		}
	}
	return nil
}

// parseBackupLatest возвращает время самого свежего файла из вывода `find -printf '%T@ %p'`.
func parseBackupLatest(out string) (time.Time, bool) {
	var latest time.Time
	found := false
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		sec, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		whole := int64(sec)
		nsec := int64((sec - float64(whole)) * 1e9)
		candidate := time.Unix(whole, nsec).UTC()
		if !found || candidate.After(latest) {
			latest = candidate
			found = true
		}
	}
	return latest, found
}

func sortSymptoms(items []Symptom) {
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Fingerprint < items[j].Fingerprint
	})
}

func truncateText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}
