// sedscan.go: консервативный разбор sed-скрипта на команды w/W/e и s///e,w.
package gate

import "strings"

type sedScan struct {
	Writes  []string // пути из w/W и флага w у s
	Exec    bool     // e/s///e: исполнение shell-команд
	Unknown string   // не разобрали — fail-closed
}

// Разбирает одну строку скрипта sed; всё незнакомое даёт Unknown.
// Это посимвольный парсер, а не одна регулярка: нужны балансируемые разделители,
// character class, escape-последовательности и fail-closed на любом незнакомом синтаксисе.
func scanSedScript(script string) sedScan {
	parser := sedParser{script: script}
	parser.parse()
	return parser.info
}

type sedParser struct {
	script string
	pos    int
	info   sedScan
}

func (p *sedParser) parse() {
	for {
		p.skipSeparators()
		if p.atEnd() || !p.parseAddresses() {
			return
		}
		if p.atEnd() {
			return
		}
		if !p.parseCommand() {
			return
		}
	}
}

func (p *sedParser) atEnd() bool {
	return p.pos >= len(p.script)
}

func (p *sedParser) fail(reason string) bool {
	p.info.Unknown = reason
	return false
}

// Разделители команд верхнего уровня: пробелы, ';' и переводы строк.
func (p *sedParser) skipSeparators() {
	for p.pos < len(p.script) && isSedSeparator(p.script[p.pos]) {
		p.pos++
	}
}

func isSedSeparator(c byte) bool {
	return c == ' ' || c == '\t' || c == ';' || c == '\n' || c == '\r'
}

func isSedCommandSep(c byte) bool {
	return c == ';' || c == '\n' || c == '\r'
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// Адреса перед командой: номера/$, диапазоны, !, /regex/ и \c...c.
func (p *sedParser) parseAddresses() bool {
	for p.pos < len(p.script) {
		c := p.script[p.pos]
		switch {
		case c == '!' || c == ' ' || c == '\t':
			p.pos++
		case isDigit(c) || c == '$':
			p.skipAddressNumber()
		case c == ',':
			p.pos++
		case c == '/' || c == '\\':
			if !p.parseAddressRegex() {
				return false
			}
		default:
			return true
		}
	}
	return true
}

func (p *sedParser) skipAddressNumber() {
	for p.pos < len(p.script) && (isDigit(p.script[p.pos]) || p.script[p.pos] == '$') {
		p.pos++
	}
	if p.pos < len(p.script) && (p.script[p.pos] == '~' || p.script[p.pos] == ',') {
		p.pos++
		for p.pos < len(p.script) && isAddressRangeChar(p.script[p.pos]) {
			p.pos++
		}
	}
}

func isAddressRangeChar(c byte) bool {
	return isDigit(c) || c == '+' || c == '~' || c == '$'
}

func (p *sedParser) parseAddressRegex() bool {
	if p.script[p.pos] == '\\' {
		return p.parseCustomAddress()
	}
	p.pos++
	if !p.readDelimited('/') {
		return p.fail("unterminated address regex")
	}
	if !p.atEnd() && (p.script[p.pos] == 'I' || p.script[p.pos] == 'M') {
		p.pos++
	}
	return true
}

func (p *sedParser) parseCustomAddress() bool {
	if p.pos+1 >= len(p.script) {
		return p.fail("dangling backslash address")
	}
	delim := p.script[p.pos+1]
	p.pos += 2
	j := p.pos
	for j < len(p.script) && p.script[j] != delim {
		if p.script[j] == '\\' && j+1 < len(p.script) {
			j += 2
			continue
		}
		j++
	}
	if j >= len(p.script) {
		return p.fail("unterminated address regex")
	}
	p.pos = j + 1
	return true
}

// Читает текст до разделителя, учитывая escape и character class.
func (p *sedParser) readDelimited(delim byte) bool {
	inClass := false
	for p.pos < len(p.script) {
		c := p.script[p.pos]
		if c == '\\' && p.pos+1 < len(p.script) {
			p.pos += 2
			continue
		}
		switch c {
		case '\n':
			return false
		case '[':
			inClass = true
		case ']':
			inClass = false
		}
		if c == delim && !inClass {
			p.pos++
			return true
		}
		p.pos++
	}
	return false
}

// Хвост до ';'/перевода строки без учёта '}' (используется флагом w).
func (p *sedParser) readUntilSep() string {
	start := p.pos
	p.skipUntilSep()
	return strings.TrimSpace(p.script[start:p.pos])
}

func (p *sedParser) skipUntilSep() {
	for p.pos < len(p.script) && !isSedCommandSep(p.script[p.pos]) {
		p.pos++
	}
}

func (p *sedParser) parseCommand() bool {
	cmd := p.script[p.pos]
	p.pos++
	switch cmd {
	case 's':
		return p.parseSubstitute()
	case 'y':
		return p.parseTranslate()
	case 'w', 'W':
		return p.parseWrite()
	case 'e':
		return p.parseExec()
	case 'r', 'R':
		p.skipUntilSep()
		return true
	case 'a', 'i', 'c':
		p.skipText()
		return true
	case 'b', 't', 'T', ':', 'l', 'q', 'Q', 'L':
		p.skipUntilSep()
		return true
	case '{', '}', '=', 'p', 'P', 'd', 'D', 'g', 'G', 'h', 'H', 'x', 'n', 'N', 'z', 'F', ' ':
		return true
	default:
		return p.fail("unknown sed command " + string(cmd))
	}
}

// s///: два ограниченных разделителем поля и флаги вплоть до ';'/'\n'/'\r'/'}'.
func (p *sedParser) parseSubstitute() bool {
	if p.atEnd() {
		return p.fail("s without delimiter")
	}
	delim := p.script[p.pos]
	if delim == '\\' || delim == '\n' {
		return p.fail("s bad delimiter")
	}
	p.pos++
	if !p.readDelimited(delim) {
		return p.fail("s unterminated pattern")
	}
	if !p.readDelimited(delim) {
		return p.fail("s unterminated replacement")
	}
	return p.parseSubstituteFlags()
}

func (p *sedParser) parseSubstituteFlags() bool {
	for p.pos < len(p.script) && !isSubstituteFlagStop(p.script[p.pos]) {
		c := p.script[p.pos]
		switch {
		case isSubstituteFlag(c):
			p.pos++
		case c == 'e':
			p.info.Exec = true
			p.pos++
		case c == 'w':
			if !p.parseSubstituteWrite() {
				return false
			}
		default:
			return p.fail("unknown s flag " + string(c))
		}
	}
	return true
}

func isSubstituteFlagStop(c byte) bool {
	return c == ';' || c == '\n' || c == '\r' || c == '}'
}

func isSubstituteFlag(c byte) bool {
	switch c {
	case 'g', 'p', 'i', 'I', 'm', 'M':
		return true
	default:
		return isDigit(c)
	}
}

func (p *sedParser) parseSubstituteWrite() bool {
	p.pos++
	for p.pos < len(p.script) && (p.script[p.pos] == ' ' || p.script[p.pos] == '\t') {
		p.pos++
	}
	path := p.readUntilSep()
	if path == "" {
		return p.fail("s///w without filename")
	}
	p.info.Writes = append(p.info.Writes, path)
	return true
}

func (p *sedParser) parseTranslate() bool {
	if p.atEnd() {
		return p.fail("y without delimiter")
	}
	delim := p.script[p.pos]
	p.pos++
	if !p.readDelimited(delim) {
		return p.fail("y unterminated")
	}
	if !p.readDelimited(delim) {
		return p.fail("y unterminated")
	}
	return true
}

func (p *sedParser) parseWrite() bool {
	path := p.readUntilSep()
	if path == "" {
		return p.fail("w without filename")
	}
	p.info.Writes = append(p.info.Writes, path)
	return true
}

func (p *sedParser) parseExec() bool {
	p.info.Exec = true
	p.skipUntilSep()
	return true
}

// Текст a/i/c продолжается до перевода строки; escape-перевод строки не завершает его.
func (p *sedParser) skipText() {
	for p.pos < len(p.script) && p.script[p.pos] != '\n' {
		if p.script[p.pos] == '\\' && p.pos+1 < len(p.script) {
			p.pos += 2
			continue
		}
		p.pos++
	}
}
