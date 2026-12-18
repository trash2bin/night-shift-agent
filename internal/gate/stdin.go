// stdin.go: проверка читающих stdin команд по JSON-политике.
package gate

import (
	"slices"
	"strings"
)

type stdinScan struct {
	positional []arg
	stdinRef   bool
	invalid    bool
}

func (e *Engine) stdinReader(base string) (StdinReader, bool) {
	index := slices.IndexFunc(e.policy.Stdin.Readers, func(reader StdinReader) bool {
		return reader.Command == base
	})
	if index < 0 {
		return StdinReader{}, false
	}
	return e.policy.Stdin.Readers[index], true
}

func (e *Engine) stdinHasInput(reader StdinReader, args []arg, rule Rule, stdinFed bool) bool {
	if stdinFed {
		return true
	}
	rest := args[1:]
	scan := scanStdinArgs(reader, rest, stdinValueFlags(reader, rule), e.policy.Stdin.StdinPaths)
	if scan.invalid || scan.stdinRef {
		return false
	}
	positional := scan.positional
	if reader.Pattern && !anyFlagPresent(rest, reader.PatternFlags) && len(positional) > 0 {
		positional = positional[1:]
	}
	return slices.ContainsFunc(positional, hasInputArg)
}

func stdinValueFlags(reader StdinReader, rule Rule) []string {
	flags := make([]string, 0, len(rule.URLValueFlags)+len(rule.ValueFlags)+1)
	flags = append(flags, rule.URLValueFlags...)
	flags = append(flags, rule.ValueFlags...)
	if reader.Files0Flag != "" && !slices.Contains(flags, reader.Files0Flag) {
		flags = append(flags, reader.Files0Flag)
	}
	return flags
}

func scanStdinArgs(reader StdinReader, rest []arg, valueFlags, stdinPaths []string) stdinScan {
	var scan stdinScan
	endOptions := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a.static && !endOptions {
			switch {
			case a.value == "--":
				endOptions = true
				continue
			case isOptionToken(a.value):
				next, ok := scanOptionValue(reader, rest, i, valueFlags, stdinPaths, &scan)
				if !ok {
					scan.invalid = true
					return scan
				}
				i = next
				continue
			}
		}
		if a.static && slices.Contains(stdinPaths, a.value) {
			scan.stdinRef = true
			continue
		}
		scan.positional = append(scan.positional, a)
	}
	return scan
}

func scanOptionValue(reader StdinReader, rest []arg, index int, valueFlags, stdinPaths []string, scan *stdinScan) (int, bool) {
	consumed, eatsNext, ok := matchValueFlag(valueFlags, rest[index].value)
	if !ok {
		return index, true
	}
	if !eatsNext {
		if reader.Files0Flag != "" && slices.Contains(stdinPaths, consumed) {
			scan.stdinRef = true
		}
		return index, true
	}
	if index+1 >= len(rest) {
		return index, false
	}
	if reader.Files0Flag != "" {
		next := rest[index+1]
		if !next.static {
			return index, false
		}
		if slices.Contains(stdinPaths, next.value) {
			scan.stdinRef = true
		}
	}
	return index + 1, true
}

func isOptionToken(value string) bool {
	return strings.HasPrefix(value, "-") && value != "-"
}

func hasInputArg(a arg) bool {
	return a.static || a.substitution
}
