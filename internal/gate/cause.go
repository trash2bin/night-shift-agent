// cause.go: короткая однострочная причина отказа и канонический фрагмент виновного атома.
package gate

import (
	"bytes"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const causeMaxRunes = 120

// normalizeCause схлопывает пробельные серии и ограничивает причину 120 рунами.
func normalizeCause(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	runes := []rune(strings.Join(fields, " "))
	if len(runes) > causeMaxRunes {
		runes = runes[:causeMaxRunes]
	}
	return strings.TrimSpace(string(runes))
}

func isPlainArg(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("_@%+=:,./-", r):
		default:
			return false
		}
	}
	return true
}

func quoteCauseArg(value string) string {
	if isPlainArg(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func nodeSource(node syntax.Node) string {
	if node == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := syntax.NewPrinter().Print(&buf, node); err != nil {
		return ""
	}
	return normalizeCause(buf.String())
}

func nodeCause(node syntax.Node, fallback string) string {
	if cause := nodeSource(node); cause != "" {
		return cause
	}
	return normalizeCause(fallback)
}

func wordSource(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := syntax.NewPrinter().Print(&buf, w); err != nil {
		return ""
	}
	return buf.String()
}

func causeForArgs(args []arg) string {
	if len(args) == 0 {
		return "command"
	}
	parts := make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a.static:
			parts = append(parts, quoteCauseArg(a.value))
		case a.raw != "":
			parts = append(parts, a.raw)
		default:
			parts = append(parts, "<dynamic>")
		}
	}
	return normalizeCause(strings.Join(parts, " "))
}

func causeForAssign(a *syntax.Assign) string {
	if a == nil {
		return "assignment"
	}
	name := ""
	if a.Name != nil {
		name = a.Name.Value
	}
	value := ""
	if a.Value != nil {
		if decoded, ok := wordValue(a.Value); ok {
			value = quoteCauseArg(decoded)
		} else {
			value = wordSource(a.Value)
		}
	} else if a.Array != nil {
		value = "(array)"
	}
	if name == "" {
		return normalizeCause(value)
	}
	if a.Append {
		return normalizeCause(name + "+=" + value)
	}
	if value == "" && a.Naked {
		return normalizeCause(name)
	}
	return normalizeCause(name + "=" + value)
}

func assignsCause(assigns []*syntax.Assign) string {
	for _, assign := range assigns {
		if cause := causeForAssign(assign); cause != "" {
			return cause
		}
	}
	return "assignment"
}

func redirectCause(r *syntax.Redirect) string {
	if r == nil {
		return "redirect"
	}
	op := r.Op.String()
	if r.Word == nil {
		return normalizeCause("redirect " + op)
	}
	target := ""
	if value, ok := wordValue(r.Word); ok {
		target = quoteCauseArg(value)
	} else {
		target = wordSource(r.Word)
	}
	return normalizeCause("redirect " + op + " " + target)
}

func finalizeResult(res Result, args []arg) Result {
	if res.Class == Read {
		res.Cause = ""
		return res
	}
	cause := normalizeCause(res.Cause)
	if cause == "" {
		cause = causeForArgs(args)
	}
	if cause == "" {
		cause = res.Rule
	}
	res.Cause = normalizeCause(cause)
	return res
}
