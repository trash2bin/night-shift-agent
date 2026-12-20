// words.go: разбор слов AST в аргументы и декодирование ANSI-C строк.
package gate

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

type arg struct {
	value           string
	raw             string
	static          bool
	substitution    bool
	optionExpansion bool
}

func argsFromWords(words []*syntax.Word) []arg {
	args := make([]arg, len(words))
	for i, word := range words {
		value, ok := wordValue(word)
		args[i] = arg{value: value, static: ok}
		if !ok {
			args[i].raw = wordSource(word)
			args[i].substitution = onlyCommandSubstitution(word)
			args[i].optionExpansion = wordCanExpandToOption(word)
		}
	}
	return args
}

// wordCanExpandToOption сообщает, что параметр с default/alternate значением может
// раскрыться в строку с ведущим '-' или несколькими словами (например, ${X:--R .}).
func wordCanExpandToOption(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.ParamExp:
			if p.Exp == nil {
				continue
			}
			if p.Exp.Word == nil {
				return true
			}
			value, ok := wordValue(p.Exp.Word)
			if !ok {
				return true
			}
			value = strings.TrimSpace(value)
			if strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t") {
				return true
			}
		case *syntax.DblQuoted:
			if wordCanExpandToOption(&syntax.Word{Parts: p.Parts}) {
				return true
			}
		}
	}
	return false
}

func onlyCommandSubstitution(w *syntax.Word) bool {
	found := false
	for _, part := range w.Parts {
		ok, has := checkSubstPart(part)
		if !ok {
			return false
		}
		found = found || has
	}
	return found
}

func checkSubstPart(part syntax.WordPart) (ok, found bool) {
	switch p := part.(type) {
	case *syntax.Lit, *syntax.SglQuoted:
		return true, false
	case *syntax.CmdSubst:
		return true, true
	case *syntax.DblQuoted:
		if p.Dollar {
			return false, false
		}
		for _, inner := range p.Parts {
			partOK, partFound := checkSubstPart(inner)
			if !partOK {
				return false, false
			}
			found = found || partFound
		}
		return true, found
	default:
		return false, false
	}
}

func staticArgs(values ...string) []arg {
	args := make([]arg, len(values))
	for i, value := range values {
		args[i] = arg{value: value, raw: value, static: true}
	}
	return args
}

func wordValue(w *syntax.Word) (string, bool) {
	if w == nil {
		return "", true
	}
	var b strings.Builder
	for _, part := range w.Parts {
		if !appendWordPart(&b, part) {
			return "", false
		}
	}
	return b.String(), true
}

func appendWordPart(b *strings.Builder, part syntax.WordPart) bool {
	switch p := part.(type) {
	case *syntax.Lit:
		b.WriteString(decodeShellLit(p.Value))
	case *syntax.SglQuoted:
		return appendSglQuoted(b, p)
	case *syntax.DblQuoted:
		return appendDblQuoted(b, p)
	default:
		return false
	}
	return true
}

func appendSglQuoted(b *strings.Builder, p *syntax.SglQuoted) bool {
	if !p.Dollar {
		b.WriteString(p.Value)
		return true
	}
	decoded, ok := decodeAnsiC(p.Value)
	if !ok {
		return false
	}
	b.WriteString(decoded)
	return true
}

func appendDblQuoted(b *strings.Builder, p *syntax.DblQuoted) bool {
	if p.Dollar {
		return false
	}
	for _, part := range p.Parts {
		lit, ok := part.(*syntax.Lit)
		if !ok {
			return false
		}
		b.WriteString(decodeDblQuotedLit(lit.Value))
	}
	return true
}

func decodeShellLit(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			continue
		}
		if i+1 >= len(raw) {
			b.WriteByte('\\')
			continue
		}
		i++
		if raw[i] != '\n' {
			b.WriteByte(raw[i])
		}
	}
	return b.String()
}

func decodeDblQuotedLit(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			b.WriteByte(raw[i])
			continue
		}
		next := raw[i+1]
		switch next {
		case '$', '`', '"', '\\', '\n':
			i++
			if next != '\n' {
				b.WriteByte(next)
			}
		default:
			b.WriteByte('\\')
		}
	}
	return b.String()
}

func decodeAnsiC(raw string) (string, bool) {
	var b strings.Builder
	for len(raw) > 0 {
		r, size := utf8.DecodeRuneInString(raw)
		if r != '\\' {
			b.WriteString(raw[:size])
			raw = raw[size:]
			continue
		}
		decoded, rest, ok := decodeAnsiEscape(raw[1:])
		if !ok {
			return "", false
		}
		b.WriteString(decoded)
		raw = rest
	}
	return b.String(), true
}

func decodeAnsiEscape(raw string) (decoded, rest string, ok bool) {
	if raw == "" {
		return "", "", false
	}
	esc := raw[0]
	rest = raw[1:]
	switch esc {
	case 'a':
		return "\a", rest, true
	case 'b':
		return "\b", rest, true
	case 'e', 'E':
		return string([]byte{0x1b}), rest, true
	case 'f':
		return "\f", rest, true
	case 'n':
		return "\n", rest, true
	case 'r':
		return "\r", rest, true
	case 't':
		return "\t", rest, true
	case 'v':
		return "\v", rest, true
	case '\\', '\'', '"', '?':
		return string(esc), rest, true
	case 'x':
		return decodeHexByte(rest)
	case 'u':
		return decodeUnicodeRune(rest, 4)
	case 'U':
		return decodeUnicodeRune(rest, 8)
	case '0', '1', '2', '3', '4', '5', '6', '7':
		return decodeOctalByte(esc, rest)
	default:
		return "", "", false
	}
}

func decodeHexByte(raw string) (string, string, bool) {
	value, rest, ok := takeHex(raw, 1, 2)
	if !ok {
		return "", raw, false
	}
	return string([]byte{byte(value)}), rest, true
}

func decodeUnicodeRune(raw string, width int) (string, string, bool) {
	value, rest, ok := takeHex(raw, width, width)
	if !ok {
		return "", raw, false
	}
	r := rune(value)
	if !utf8.ValidRune(r) {
		return "", raw, false
	}
	return string(r), rest, true
}

func decodeOctalByte(first byte, raw string) (string, string, bool) {
	digits := string(first)
	for len(digits) < 3 && len(raw) > 0 && raw[0] >= '0' && raw[0] <= '7' {
		digits += raw[:1]
		raw = raw[1:]
	}
	value, err := strconv.ParseUint(digits, 8, 8)
	if err != nil {
		return "", raw, false
	}
	return string([]byte{byte(value)}), raw, true
}

func takeHex(raw string, minDigits, maxDigits int) (uint64, string, bool) {
	digits := 0
	for digits < maxDigits && digits < len(raw) && isHex(raw[digits]) {
		digits++
	}
	if digits < minDigits {
		return 0, raw, false
	}
	value, err := strconv.ParseUint(raw[:digits], 16, 32)
	if err != nil {
		return 0, raw, false
	}
	return value, raw[digits:], true
}

func isHex(b byte) bool {
	return strings.IndexByte("0123456789abcdefABCDEF", b) >= 0
}

func hasGlobMeta(s string) bool {
	return strings.ContainsAny(s, "*?[{")
}

// hasPathExpansion сообщает, что путь содержит метасимволы shell-раскрытия:
// glob, brace, tilde, подстановку переменной или команды.
func hasPathExpansion(s string) bool {
	return strings.ContainsAny(s, "*?[]{}~$`")
}

func hasDotDot(s string) bool {
	return slices.Contains(strings.Split(s, "/"), "..")
}

func isFdWord(s string) bool {
	if s == "-" {
		return true
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}
