// gate.go: единый формат отказов гейта для ops- и verify-инструментов.
package shared

import (
	"errors"

	"github.com/trash2bin/night-shift-agent/internal/gate"
)

// GateRefusal возвращает модельному отказу прежний машинный префикс и причину классификатора.
func GateRefusal(result gate.Result) error {
	if result.Class == gate.Forbidden {
		if result.Cause == "" {
			return errors.New("command is forbidden by rule " + result.Rule)
		}
		return errors.New("command is forbidden by rule " + result.Rule + ": " + result.Cause)
	}
	if result.Rule == "" {
		return errors.New("command requires a plan")
	}
	if result.Cause == "" {
		return errors.New("command requires a plan: " + result.Rule)
	}
	return errors.New("command requires a plan: " + result.Rule + ": " + result.Cause)
}

// GateRefusalNote собирает короткую заметку source: code с правилом, причиной и командой.
func GateRefusalNote(kind string, result gate.Result, command string) string {
	prefix := "gate required a plan for " + kind
	if result.Class == gate.Forbidden {
		prefix = "gate refused " + kind
	}
	detail := result.Rule
	if result.Cause != "" {
		detail += ": " + result.Cause
	}
	return prefix + " (" + detail + "): " + TruncateRunes(command, 200)
}
