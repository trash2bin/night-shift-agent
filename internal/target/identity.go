// identity.go: предусловия целостности цели записи write_path и write_identity.
package target

import (
	_ "embed"
	"strconv"
	"strings"
)

// writeIdentityScript печатает missing или present:<type>:<dev>:<ino>:<nlink> по stat -L.
//
//go:embed scripts/write_identity.sh
var writeIdentityScript string

// Значения write_identity: отсутствие цели или составной отпечаток существующей.
const (
	WriteIdentityMissing = "missing"
	writeIdentityPrefix  = "present:"
)

// разобранный отпечаток существующей цели записи.
type WriteIdentity struct {
	Missing bool
	Type    string
	Dev     string
	Ino     string
	Nlink   uint64
}

// ParseWriteIdentity разбирает значение write_identity; ошибка формата — fail-closed.
func ParseWriteIdentity(value string) (WriteIdentity, bool) {
	if value == WriteIdentityMissing {
		return WriteIdentity{Missing: true}, true
	}
	rest, ok := strings.CutPrefix(value, writeIdentityPrefix)
	if !ok {
		return WriteIdentity{}, false
	}
	fields := strings.SplitN(rest, ":", 4)
	if len(fields) != 4 {
		return WriteIdentity{}, false
	}
	kind := NormalizeStatType(fields[0])
	if kind == "" || fields[1] == "" || fields[2] == "" || fields[3] == "" {
		return WriteIdentity{}, false
	}
	if !isDecimal(fields[1]) || !isDecimal(fields[2]) || !isDecimal(fields[3]) {
		return WriteIdentity{}, false
	}
	nlink, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return WriteIdentity{}, false
	}
	return WriteIdentity{Type: kind, Dev: fields[1], Ino: fields[2], Nlink: nlink}, true
}

// String возвращает каноническую запись отпечатка.
func (w WriteIdentity) String() string {
	if w.Missing {
		return WriteIdentityMissing
	}
	return writeIdentityPrefix + w.Type + ":" + w.Dev + ":" + w.Ino + ":" +
		strconv.FormatUint(w.Nlink, 10)
}

// MultiLink сообщает, что существующая не-каталожная цель имеет несколько ссылок (hardlink-алиас).
func (w WriteIdentity) MultiLink() bool {
	return !w.Missing && w.Type != "directory" && w.Nlink > 1
}

func isDecimal(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return value != ""
}
