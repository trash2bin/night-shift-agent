// integrity.go: предусловия целостности целей записи и запрет цепочек записи в одном плане.
package planner

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// путь, затронутый действием плана; link отмечает создаваемую/меняемую ссылку.
type writeTouch struct {
	path string
	link bool
}

// actionCommandAnalysis повторяет разбор command с известным cwd target.
func (r *planRun) actionCommandAnalysis(ctx context.Context, action domain.Action) (gate.CommandAnalysis, error) {
	if action.Command == nil {
		return gate.CommandAnalysis{}, nil
	}
	cwd := ""
	if r.cwdKnown {
		cwd = r.cwd
	}
	analysis := r.p.classifier.AnalyzeCommand(action.Command.Argv, action.Command.Stdin, cwd)
	if analysis.NeedsCwd && !r.cwdKnown {
		resolved, err := r.targetCwd(ctx)
		if err != nil {
			return gate.CommandAnalysis{}, err
		}
		analysis = r.p.classifier.AnalyzeCommand(action.Command.Argv, action.Command.Stdin, resolved)
	}
	return analysis, nil
}

// пути одного действия и эффективный пользователь для их canonical-резолва.
type chainGroup struct {
	touches []writeTouch
	user    string
}

// actionTouches возвращает сырые пути, затронутые действием, для проверки цепочек записи.
func (r *planRun) actionTouches(ctx context.Context, action domain.Action, analysis *gate.CommandAnalysis) (chainGroup, error) {
	switch action.Kind {
	case domain.ActionKindFileWrite:
		if action.File == nil || action.File.Path == "" {
			return chainGroup{}, nil
		}
		return chainGroup{touches: pathTouches([]writeTouch{{path: action.File.Path}})}, nil
	case domain.ActionKindCommand:
		var commandAnalysis gate.CommandAnalysis
		if analysis != nil {
			commandAnalysis = *analysis
		} else {
			var err error
			commandAnalysis, err = r.actionCommandAnalysis(ctx, action)
			if err != nil {
				return chainGroup{}, err
			}
		}
		var raw []writeTouch
		for _, t := range commandAnalysis.Targets {
			if t.Op == "remove" || t.Op == "move-src" {
				continue
			}
			link := t.LinkKind != "" || t.Op == "link"
			if t.Path != "" {
				raw = append(raw, writeTouch{path: t.Path, link: link})
			}
			for _, candidate := range t.Candidates {
				if candidate != "" {
					raw = append(raw, writeTouch{path: candidate, link: link})
				}
			}
		}
		return chainGroup{touches: pathTouches(raw), user: effectivePreconditionUser(commandAnalysis.Context)}, nil
	default:
		return chainGroup{}, nil
	}
}

// canonicalChainGroups добавляет canonical-эквиваленты путей, когда возможна цепочка между действиями.
func (r *planRun) canonicalChainGroups(ctx context.Context, groups []chainGroup) ([][]writeTouch, error) {
	nonEmpty := 0
	for _, group := range groups {
		if len(group.touches) > 0 {
			nonEmpty++
		}
	}
	out := make([][]writeTouch, len(groups))
	for i, group := range groups {
		if nonEmpty <= 1 || len(group.touches) == 0 {
			out[i] = group.touches
			continue
		}
		touches, err := r.canonicalTouches(ctx, group.touches, group.user)
		if err != nil {
			return nil, err
		}
		out[i] = touches
	}
	return out, nil
}

func chainTouchLists(groups []chainGroup) [][]writeTouch {
	out := make([][]writeTouch, len(groups))
	for i, group := range groups {
		out[i] = group.touches
	}
	return out
}

// canonicalTouches добавляет к сырым путям их canonical-эквиваленты для проверки цепочек.
func (r *planRun) canonicalTouches(ctx context.Context, raw []writeTouch, user string) ([]writeTouch, error) {
	out := make([]writeTouch, 0, len(raw)*2)
	for _, item := range raw {
		if item.path == "" {
			continue
		}
		clean := filepath.Clean(item.path)
		out = append(out, writeTouch{path: clean, link: item.link})
		real, resolved, err := r.canonicalWritePathOptional(ctx, clean, user)
		if err != nil {
			return nil, err
		}
		if resolved && real != "" && real != clean {
			out = append(out, writeTouch{path: real, link: item.link})
		}
	}
	return pathTouches(out), nil
}

// pathTouches убирает дубли путей внутри действия, сохраняя признак ссылки.
func pathTouches(raw []writeTouch) []writeTouch {
	out := make([]writeTouch, 0, len(raw))
	index := make(map[string]int)
	for _, item := range raw {
		if item.path == "" {
			continue
		}
		clean := filepath.Clean(item.path)
		if pos, ok := index[clean]; ok {
			out[pos].link = out[pos].link || item.link
			continue
		}
		index[clean] = len(out)
		out = append(out, writeTouch{path: clean, link: item.link})
	}
	return out
}

// checkWriteChains запрещает повторную запись/изменение прав пути и запись через созданную ссылку.
func checkWriteChains(groups [][]writeTouch) error {
	var prior []writeTouch
	for _, group := range groups {
		for _, cur := range group {
			for _, prev := range prior {
				if cur.path == prev.path {
					return fmt.Errorf("script_action_required: path %s is already touched by an earlier action", cur.path)
				}
				if prev.link && pathWithinDir(cur.path, prev.path) {
					return fmt.Errorf("script_action_required: path %s is inside link target %s of an earlier action",
						cur.path, prev.path)
				}
			}
		}
		prior = append(prior, group...)
	}
	return nil
}

// сырой путь записи, признак identity и спекулятивность кандидата.
type integrityEntry struct {
	path      string
	identity  bool
	candidate bool
}

func commandIntegrityEntries(analysis gate.CommandAnalysis) []integrityEntry {
	var out []integrityEntry
	index := make(map[string]int)
	add := func(raw string, identity, candidate bool) {
		if raw == "" {
			return
		}
		clean := filepath.Clean(raw)
		if pos, ok := index[clean]; ok {
			out[pos].identity = out[pos].identity || identity
			out[pos].candidate = out[pos].candidate && candidate
			return
		}
		index[clean] = len(out)
		out = append(out, integrityEntry{path: clean, identity: identity, candidate: candidate})
	}
	for _, t := range analysis.Targets {
		identity := t.Op != "remove" && t.Op != "move-src"
		add(t.Path, identity, false)
		for _, candidate := range t.Candidates {
			add(candidate, identity, true)
		}
	}
	return out
}

// writePathAndIdentity читает canonical-путь и при необходимости отпечаток цели записи на target.
func (p *Planner) writePathAndIdentity(
	ctx context.Context,
	run *planRun,
	path, user string,
	optional, needIdentity bool,
) (domain.Precondition, domain.Precondition, target.WriteIdentity, bool, error) {
	reader := taskReader{p: p, task: run.task}
	var (
		pathValue string
		resolved  bool
		err       error
	)
	if optional {
		pathValue, resolved, err = run.canonicalWritePathOptional(ctx, path, user)
		if err != nil {
			return domain.Precondition{}, domain.Precondition{}, target.WriteIdentity{}, false, err
		}
		if !resolved {
			return domain.Precondition{}, domain.Precondition{}, target.WriteIdentity{}, false, nil
		}
	} else {
		pathValue, err = run.canonicalWritePath(ctx, path, user)
		if err != nil {
			return domain.Precondition{}, domain.Precondition{}, target.WriteIdentity{}, false, err
		}
		resolved = true
	}
	pathPre := domain.Precondition{Kind: "write_path", Target: path, Expected: pathValue, OK: true, User: user}
	if !needIdentity {
		return pathPre, domain.Precondition{}, target.WriteIdentity{}, true, nil
	}
	identityPreSpec := domain.Precondition{Kind: "write_identity", Target: path, User: user}
	identityValue, err := target.ReadPreconditionValue(ctx, reader, identityPreSpec)
	if err != nil {
		return domain.Precondition{}, domain.Precondition{}, target.WriteIdentity{}, false, err
	}
	identity, ok := target.ParseWriteIdentity(identityValue)
	if !ok {
		return domain.Precondition{}, domain.Precondition{}, target.WriteIdentity{}, false, fmt.Errorf(
			"precondition write_identity %s: unexpected value %q", path, identityValue)
	}
	identityPre := domain.Precondition{
		Kind: "write_identity", Target: path, Expected: identity.String(), OK: true, User: user,
	}
	return pathPre, identityPre, identity, true, nil
}

// commandWriteIntegrity строит write_path/write_identity и отклоняет hardlink-алиас.
func (p *Planner) commandWriteIntegrity(ctx context.Context, run *planRun, analysis gate.CommandAnalysis) ([]domain.Precondition, error) {
	user := effectivePreconditionUser(analysis.Context)
	entries := commandIntegrityEntries(analysis)
	pre := make([]domain.Precondition, 0, len(entries)*2)
	for _, entry := range entries {
		pathPre, identityPre, identity, resolved, err := p.writePathAndIdentity(
			ctx, run, entry.path, user, entry.candidate, entry.identity)
		if err != nil {
			return nil, err
		}
		if !resolved {
			continue
		}
		pre = append(pre, pathPre)
		if !entry.identity {
			continue
		}
		if identity.MultiLink() {
			return nil, fmt.Errorf("script_action_required: write target %s has multiple links", entry.path)
		}
		pre = append(pre, identityPre)
	}
	return pre, nil
}

// fileWriteIntegrity строит write_path/write_identity для file_write; hardlink даёт precondition_failed.
func (p *Planner) fileWriteIntegrity(ctx context.Context, run *planRun, path, user string) ([]domain.Precondition, error) {
	pathPre, identityPre, identity, _, err := p.writePathAndIdentity(ctx, run, path, user, false, true)
	if err != nil {
		return nil, err
	}
	if res := p.classifier.SensitiveReadPath(pathPre.Expected); res.Class == gate.Forbidden {
		return nil, &RuleError{
			Rule: res.Rule, Class: res.Class, Subject: "file_write " + path, Cause: res.Cause,
		}
	}
	if identity.MultiLink() {
		failed := identityPre
		failed.OK = false
		return nil, &PreconditionError{Preconditions: []domain.Precondition{failed}}
	}
	return []domain.Precondition{pathPre, identityPre}, nil
}

// checkLinkSources проверяет источники ссылок как пути политики и известные пути плана.
func (p *Planner) checkLinkSources(
	ctx context.Context,
	run *planRun,
	analysis gate.CommandAnalysis,
	known []knownPath,
) error {
	user := effectivePreconditionUser(analysis.Context)
	for _, t := range analysis.Targets {
		if t.LinkKind == "" {
			continue
		}
		for _, source := range t.Sources {
			if err := p.checkLinkSource(ctx, run, t, source, known, user); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Planner) checkLinkSource(
	ctx context.Context,
	run *planRun,
	target gate.WriteTarget,
	source string,
	known []knownPath,
	user string,
) error {
	canonical, err := run.canonicalWritePath(ctx, source, user)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, candidate := range []string{filepath.Clean(source), canonical} {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		if res := p.classifier.ClassifyFileWritePath(candidate); res.Class != gate.Mutate {
			return &RuleError{
				Rule: res.Rule, Class: res.Class,
				Subject: "link " + target.Raw + " source " + candidate, Cause: res.Cause,
			}
		}
		if res := p.classifier.SensitiveReadPath(candidate); res.Class == gate.Forbidden {
			return &RuleError{
				Rule: res.Rule, Class: res.Class,
				Subject: "link " + target.Raw + " source " + candidate, Cause: res.Cause,
			}
		} else if res.Class == gate.Mutate {
			return fmt.Errorf("script_action_required: link source %s matches sensitive read rule %s",
				candidate, res.Rule)
		}
		for _, dir := range p.classifier.ExecDirs() {
			if pathWithinDir(candidate, dir) {
				return fmt.Errorf("script_action_required: link source %s is in PATH directory %s", candidate, dir)
			}
		}
		conflict, err := run.knownConflict(ctx, known, candidate, canonical, "", "", true)
		if err != nil {
			return err
		}
		if conflict != "" {
			return fmt.Errorf("script_action_required: link source %s matches written path %s", candidate, conflict)
		}
	}
	return nil
}
