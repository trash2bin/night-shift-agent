// parsers.go: разбор вывода простых read-команд метрик сервера.
package watcher

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	unitNameRE = regexp.MustCompile(`^[A-Za-z0-9@_.:-]+\.(service|socket|timer|mount|automount|path|target|slice|scope|swap|device)$`)
	oomLineRE  = regexp.MustCompile(`(?i)(out of memory|oom-kill|killed process)`)
)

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
