// flagparse.go: GNU-подобный разбор опций пишущих команд с отказом на неизвестные флаги.
package gate

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var symbolicModeRE = regexp.MustCompile(`^[-+=][rwxXstugoa]+(,[-+=][rwxXstugoa]+)*$`)

type parsedFlag struct {
	Flag  string // канонический вид флага: -x или --long
	Value string
	Kind  string // value | optional | bool
}

type parsedArgs struct {
	Pos   []string
	Flags []parsedFlag
}

func (p parsedArgs) hasFlag(flags ...string) bool {
	for _, fv := range p.Flags {
		if slices.Contains(flags, fv.Flag) {
			return true
		}
	}
	return false
}

func (p parsedArgs) hasBool(flags ...string) bool {
	for _, fv := range p.Flags {
		if fv.Kind == "bool" && slices.Contains(flags, fv.Flag) {
			return true
		}
	}
	return false
}

func (p parsedArgs) lastValue(flags ...string) (string, bool) {
	for i := range slices.Backward(p.Flags) {
		fv := p.Flags[i]
		if fv.Kind != "bool" && slices.Contains(flags, fv.Flag) {
			return fv.Value, true
		}
	}
	return "", false
}

func (p parsedArgs) allValues(flags ...string) []string {
	var out []string
	for _, fv := range p.Flags {
		if fv.Kind != "bool" && slices.Contains(flags, fv.Flag) {
			out = append(out, fv.Value)
		}
	}
	return out
}

func (spec FlagSet) kind(flag string) string {
	switch {
	case slices.Contains(spec.OptionalValueFlags, flag):
		return "optional"
	case slices.Contains(spec.ValueFlags, flag):
		return "value"
	case slices.Contains(spec.BoolFlags, flag):
		return "bool"
	default:
		return ""
	}
}

func (spec FlagSet) allFlags() []string {
	out := make([]string, 0, len(spec.ValueFlags)+len(spec.OptionalValueFlags)+len(spec.BoolFlags))
	out = append(out, spec.ValueFlags...)
	out = append(out, spec.OptionalValueFlags...)
	out = append(out, spec.BoolFlags...)
	return out
}

// ищет длинный флаг точно или по однозначному префиксу (getopt_long).
func (spec FlagSet) matchLongFlag(name string) (string, string, bool) {
	all := spec.allFlags()
	if slices.Contains(all, name) {
		return name, spec.kind(name), true
	}
	match := ""
	count := 0
	for _, candidate := range all {
		if strings.HasPrefix(candidate, name) {
			match = candidate
			count++
		}
	}
	if count == 1 {
		return match, spec.kind(match), true
	}
	return "", "", false
}

// разбирает argv пишущей команды: GNU-перестановка опций, `--`,
// короткие кластеры и длинные флаги с '='; неизвестный флаг — fail-closed ошибка.
func parseCommandArgs(args []string, spec FlagSet, modeOperand bool) (parsedArgs, string) {
	parser := commandArgsParser{args: args, spec: spec, modeOperand: modeOperand}
	return parser.parse()
}

type commandArgsParser struct {
	args        []string
	spec        FlagSet
	modeOperand bool
	out         parsedArgs
	endOptions  bool
	i           int
}

func (p *commandArgsParser) parse() (parsedArgs, string) {
	for p.i < len(p.args) {
		token := p.args[p.i]
		if p.endOptions {
			p.appendOperand(token)
			continue
		}
		if token == "--" {
			p.endOptions = true
			p.i++
			continue
		}
		if p.isOperand(token) {
			p.appendOperand(token)
			continue
		}
		if strings.HasPrefix(token, "--") {
			if errKind := p.parseLongFlag(token); errKind != "" {
				return p.out, errKind
			}
			continue
		}
		if errKind := p.parseShortCluster(token); errKind != "" {
			return p.out, errKind
		}
	}
	return p.out, ""
}

func (p *commandArgsParser) appendOperand(token string) {
	p.out.Pos = append(p.out.Pos, token)
	p.i++
}

// Операнд — не-флаг, '-', либо символическая запись прав у первого операнда chmod.
func (p *commandArgsParser) isOperand(token string) bool {
	if token == "-" || !strings.HasPrefix(token, "-") {
		return true
	}
	return p.modeOperand && len(p.out.Pos) == 0 && symbolicModeRE.MatchString(token)
}

func (p *commandArgsParser) parseLongFlag(token string) string {
	name, value, hasValue := strings.Cut(token, "=")
	flag, kind, ok := p.spec.matchLongFlag(name)
	if !ok {
		return fmt.Sprintf("unknown flag %s", token)
	}
	switch kind {
	case "value":
		return p.parseLongValueFlag(flag, value, hasValue)
	case "optional":
		p.addOptional(flag, value)
		p.i++
		return ""
	default:
		if hasValue {
			return fmt.Sprintf("flag %s does not take a value", flag)
		}
		p.addBool(flag)
		p.i++
		return ""
	}
}

func (p *commandArgsParser) parseLongValueFlag(flag, value string, hasValue bool) string {
	if hasValue {
		p.addValue(flag, value)
		p.i++
		return ""
	}
	if p.i+1 >= len(p.args) {
		return fmt.Sprintf("flag %s requires a value", flag)
	}
	p.addValue(flag, p.args[p.i+1])
	p.i += 2
	return ""
}

func (p *commandArgsParser) parseShortCluster(token string) string {
	consumedNext, errKind := p.parseShortClusterFlags(token)
	if errKind != "" {
		return errKind
	}
	if consumedNext {
		p.i += 2
	} else {
		p.i++
	}
	return ""
}

func (p *commandArgsParser) parseShortClusterFlags(token string) (bool, string) {
	cluster := token[1:]
	consumedNext := false
	for j := 0; j < len(cluster); {
		flag := "-" + string(cluster[j])
		kind := p.spec.kind(flag)
		if kind == "" {
			return false, fmt.Sprintf("unknown flag -%s in %s", string(cluster[j]), token)
		}
		switch kind {
		case "value":
			next, errKind := p.consumeShortValue(flag, cluster, j)
			if errKind != "" {
				return false, errKind
			}
			consumedNext = consumedNext || next
			j = len(cluster)
		case "optional":
			value, width := shortOptionalValue(cluster, j)
			p.addOptional(flag, value)
			j += width
		default:
			p.addBool(flag)
			j++
		}
	}
	return consumedNext, ""
}

// Значение необязательного короткого флага — остаток кластера, иначе пусто.
func shortOptionalValue(cluster string, j int) (string, int) {
	if j+1 < len(cluster) {
		return cluster[j+1:], len(cluster) - j
	}
	return "", 1
}

func (p *commandArgsParser) consumeShortValue(flag, cluster string, j int) (bool, string) {
	if j+1 < len(cluster) {
		p.addValue(flag, cluster[j+1:])
		return false, ""
	}
	if p.i+1 >= len(p.args) {
		return false, fmt.Sprintf("flag %s requires a value", flag)
	}
	p.addValue(flag, p.args[p.i+1])
	return true, ""
}

func (p *commandArgsParser) addValue(flag, value string) {
	p.out.Flags = append(p.out.Flags, parsedFlag{Flag: flag, Value: value, Kind: "value"})
}

func (p *commandArgsParser) addOptional(flag, value string) {
	p.out.Flags = append(p.out.Flags, parsedFlag{Flag: flag, Value: value, Kind: "optional"})
}

func (p *commandArgsParser) addBool(flag string) {
	p.out.Flags = append(p.out.Flags, parsedFlag{Flag: flag, Kind: "bool"})
}
