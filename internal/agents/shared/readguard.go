// readguard.go: канонизация статических read-путей на target и отказ по sensitive_reads.
package shared

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// методы классификатора, нужные проверке путей чтения.
type ReadClassifier interface {
	AnalyzeShellReads(command, cwd string) gate.ReadAnalysis
	SensitiveReadPath(raw string) gate.Result
}

// AsReadClassifier берёт методы классификатора или встроенную политику для простых фейков.
func AsReadClassifier(classifier any) ReadClassifier {
	if typed, ok := classifier.(ReadClassifier); ok {
		return typed
	}
	return defaultReadClassifier{}
}

type defaultReadClassifier struct{}

func (defaultReadClassifier) AnalyzeShellReads(command, cwd string) gate.ReadAnalysis {
	return gate.AnalyzeShellReads(command, cwd)
}

func (defaultReadClassifier) SensitiveReadPath(raw string) gate.Result {
	return gate.SensitiveReadPath(raw)
}

// ReadGuard проверяет статические пути чтения команды перед её исполнением на target.
type ReadGuard struct {
	TaskID     domain.TaskID
	Actor      journal.Actor
	Classifier ReadClassifier
	Reader     target.Reader
	Recorder   *journal.Recorder
	Timeout    time.Duration
	OutputCap  int
}

// Check канонизирует read-пути через target и возвращает отказ, если путь запрещён,
// динамичен или не резолвится; при отказе исходная команда не исполняется.
// Между проверкой и отдельным SSH-вызовом команды остаётся окно TOCTOU (см. README).
func (g ReadGuard) Check(ctx context.Context, command string) (gate.Result, bool, error) {
	if g.Classifier == nil || g.Reader == nil || g.Recorder == nil {
		return unresolvedRead("read guard is not configured"), true, nil
	}
	analysis := g.Classifier.AnalyzeShellReads(command, "")
	if analysis.NeedsCwd || hasReadReason(analysis.Reasons, "read-path-unknown-cwd") {
		cwd, res, refused, err := g.resolveCwd(ctx)
		if err != nil || refused {
			return res, refused, err
		}
		analysis = g.Classifier.AnalyzeShellReads(command, cwd)
	}
	if len(analysis.Reasons) > 0 {
		return gate.Result{
			Class: gate.Mutate, Rule: "sensitive-read-dynamic",
			Cause: strings.Join(analysis.Reasons, "; "),
		}, true, nil
	}
	canonical := make(map[string]string)
	hardlinkChecked := make(map[string]bool)
	type resolvedAlias struct {
		item     gate.ReadPath
		identity statIdentity
	}
	var aliases []resolvedAlias
	for _, item := range analysis.Reads {
		if err := validatePreflightUser(item.User); err != nil {
			return unresolvedRead(err.Error()), true, nil
		}
		key := item.User + "\x00" + item.Path
		real, ok := canonical[key]
		if !ok {
			resolved, res, refused, err := g.resolvePath(ctx, item)
			if err != nil || refused {
				return res, refused, err
			}
			real = resolved
			canonical[key] = real
		}
		if res := g.Classifier.SensitiveReadPath(real); res.Class != gate.Read {
			return res, true, nil
		}
		checkKey := item.User + "\x00" + real
		var identity statIdentity
		if hardlinkChecked[checkKey] {
			// identity уже проверялся для этого canonical-пути; различающийся alias
			// всё равно сверим по stat ниже.
		} else {
			ident, res, refused, err := g.checkIdentity(ctx, item.User, real)
			if err != nil || refused {
				return res, refused, err
			}
			identity = ident
			hardlinkChecked[checkKey] = true
		}
		if real != item.Path {
			if identity.kind == "" {
				ident, res, refused, err := g.checkIdentity(ctx, item.User, real)
				if err != nil || refused {
					return res, refused, err
				}
				identity = ident
			}
			aliases = append(aliases, resolvedAlias{item: item, identity: identity})
		}
	}
	for _, alias := range aliases {
		raw, res, refused, err := g.checkIdentity(ctx, alias.item.User, alias.item.Path)
		if err != nil || refused {
			return res, refused, err
		}
		if raw.dev != alias.identity.dev || raw.ino != alias.identity.ino {
			return unresolvedRead("read path changed: " + alias.item.Path), true, nil
		}
	}
	return gate.Result{}, false, nil
}

func hasReadReason(reasons []string, prefix string) bool {
	for _, reason := range reasons {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
}

func (g ReadGuard) resolveCwd(ctx context.Context) (string, gate.Result, bool, error) {
	res, err := g.preflight(ctx, []string{"pwd"})
	if err != nil {
		return "", gate.Result{}, false, err
	}
	if res.TimedOut || res.ExitCode != 0 || res.Truncated {
		return "", unresolvedRead("resolve target cwd"), true, nil
	}
	cwd := strings.TrimRight(string(res.Stdout), "\r\n")
	if cwd == "" || !strings.HasPrefix(cwd, "/") || strings.ContainsRune(cwd, 0) {
		return "", unresolvedRead("resolve target cwd: invalid output"), true, nil
	}
	return path.Clean(cwd), gate.Result{}, false, nil
}

func (g ReadGuard) resolvePath(
	ctx context.Context,
	item gate.ReadPath,
) (string, gate.Result, bool, error) {
	argv := withSudoUser([]string{"readlink", "-f", "--", item.Path}, item.User)
	res, err := g.preflight(ctx, argv)
	if err != nil {
		return "", gate.Result{}, false, err
	}
	if res.TimedOut || res.ExitCode != 0 || res.Truncated {
		return "", unresolvedRead("resolve read path " + item.Path), true, nil
	}
	real := strings.TrimRight(string(res.Stdout), "\r\n")
	if real == "" || !strings.HasPrefix(real, "/") || strings.ContainsRune(real, 0) {
		return "", unresolvedRead("resolve read path " + item.Path + ": invalid output"), true, nil
	}
	return path.Clean(real), gate.Result{}, false, nil
}

type statIdentity struct {
	kind  string
	nlink uint64
	dev   uint64
	ino   uint64
}

func (g ReadGuard) checkIdentity(ctx context.Context, user, path string) (statIdentity, gate.Result, bool, error) {
	argv := withSudoUser(
		[]string{"stat", "-L", "-c", "%F %h %d %i", "--", path},
		user,
	)
	res, err := g.preflight(ctx, argv)
	if err != nil {
		return statIdentity{}, gate.Result{}, false, err
	}
	if res.TimedOut || res.ExitCode != 0 || res.Truncated {
		return statIdentity{}, unresolvedRead("stat read path " + path), true, nil
	}
	identity, ok := parseStatIdentity(string(res.Stdout))
	if !ok {
		return statIdentity{}, unresolvedRead("stat read path " + path + ": unexpected output"), true, nil
	}
	if strings.HasPrefix(identity.kind, "regular") && identity.nlink > 1 {
		return statIdentity{}, gate.Result{
			Class: gate.Mutate, Rule: "sensitive-read-hardlink", Cause: path,
		}, true, nil
	}
	return identity, gate.Result{}, false, nil
}

func parseStatIdentity(out string) (statIdentity, bool) {
	fields := strings.Fields(out)
	if len(fields) < 4 {
		return statIdentity{}, false
	}
	tail := fields[len(fields)-3:]
	nlink, err := strconv.ParseUint(tail[0], 10, 64)
	if err != nil || nlink == 0 {
		return statIdentity{}, false
	}
	dev, err := strconv.ParseUint(tail[1], 10, 64)
	if err != nil {
		return statIdentity{}, false
	}
	ino, err := strconv.ParseUint(tail[2], 10, 64)
	if err != nil {
		return statIdentity{}, false
	}
	return statIdentity{
		kind: strings.Join(fields[:len(fields)-3], " "), nlink: nlink, dev: dev, ino: ino,
	}, true
}

func withSudoUser(argv []string, user string) []string {
	if user == "" {
		return argv
	}
	return append([]string{"sudo", "-n", "-u", user}, argv...)
}

func validatePreflightUser(user string) error {
	if strings.HasPrefix(user, "-") || strings.ContainsAny(user, " \t\r\n") || strings.ContainsRune(user, 0) {
		return fmt.Errorf("invalid effective user %q", user)
	}
	return nil
}

func unresolvedRead(cause string) gate.Result {
	return gate.Result{Class: gate.Mutate, Rule: "sensitive-read-unresolved", Cause: cause}
}

func (g ReadGuard) preflight(ctx context.Context, argv []string) (target.Result, error) {
	execCtx := ctx
	var cancel context.CancelFunc
	if g.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, g.Timeout)
		defer cancel()
	}
	res, callErr := g.Reader.Read(execCtx, target.Command{Argv: argv})
	res, _ = normalizeReadResult(res, callErr, execCtx.Err())
	if g.OutputCap > 0 {
		res.Stdout, res.Truncated = CapBytes(res.Stdout, g.OutputCap, res.Truncated)
		res.Stderr, res.Truncated = CapBytes(res.Stderr, g.OutputCap, res.Truncated)
	}
	exitCode := target.JournalExitCode(res, callErr)
	if _, err := g.Recorder.RecordPreflight(
		g.TaskID, g.Actor, target.CommandLine(argv), exitCode, res.Stdout, res.Stderr,
	); err != nil {
		return res, fmt.Errorf("record read preflight: %w", err)
	}
	return res, nil
}
