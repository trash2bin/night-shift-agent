//go:build wrvstand

// integrity_test.go: проверки целостности целей записи и ссылок на реальном SSH-таргете.
package wrvstand_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func runIntegrityGroup(e *standEnv, r *checkReport) {
	sub, err := e.subdir("integrity")
	if err != nil {
		r.run("integrity", "setup remote dir", func() error { return err })
		return
	}

	r.run("integrity", "add_actions rejects symlink source /etc/passwd", func() error {
		return withPlanner(e, "int-link-add-sym-", "", func(ph *plannerHarness) error {
			link := filepath.Join(sub, "link-add-passwd-symlink")
			draft := ph.planner.StartDraft("link source")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"ln", "-s", "-f", "-T", "/etc/passwd", link}, "")))
			if err := errContains(err, "forbidden_action"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 || draft.AddCalls != 0 {
				return errors.New("draft changed after refused symlink source")
			}
			if exists, err := e.fileExists(link); err != nil || exists {
				return fmt.Errorf("refused symlink was created (exists=%v err=%v)", exists, err)
			}
			return nil
		})
	})

	r.run("integrity", "add_actions rejects hardlink source /etc/passwd", func() error {
		return withPlanner(e, "int-link-add-hard-", "", func(ph *plannerHarness) error {
			link := filepath.Join(sub, "link-add-passwd-hardlink")
			draft := ph.planner.StartDraft("hardlink source")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"ln", "-T", "/etc/passwd", link}, "")))
			if err := errContains(err, "forbidden_action"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 || draft.AddCalls != 0 {
				return errors.New("draft changed after refused hardlink source")
			}
			if exists, err := e.fileExists(link); err != nil || exists {
				return fmt.Errorf("refused hardlink was created (exists=%v err=%v)", exists, err)
			}
			return nil
		})
	})

	r.run("integrity", "finish_plan rejects symlink and hardlink sources /etc/passwd", func() error {
		return withPlanner(e, "int-link-finish-", "", func(ph *plannerHarness) error {
			for _, tc := range []struct {
				link string
				argv []string
			}{
				{filepath.Join(sub, "link-finish-passwd-symlink"), []string{"ln", "-s", "-f", "-T", "/etc/passwd", filepath.Join(sub, "link-finish-passwd-symlink")}},
				{filepath.Join(sub, "link-finish-passwd-hardlink"), []string{"ln", "-T", "/etc/passwd", filepath.Join(sub, "link-finish-passwd-hardlink")}},
			} {
				draft := domain.Draft{Title: "crafted link", Actions: []domain.Action{{
					Index: 1, Kind: domain.ActionKindCommand,
					Command: &domain.CommandAction{Argv: tc.argv}, Repeat: 1,
				}}}
				_, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{}`), nil)
				if err := errContains(err, "forbidden_action"); err != nil {
					return fmt.Errorf("%v: %w", tc.argv, err)
				}
				if exists, err := e.fileExists(tc.link); err != nil || exists {
					return fmt.Errorf("refused link %s created (exists=%v err=%v)", tc.link, exists, err)
				}
			}
			return nil
		})
	})

	r.run("integrity", "symlink chain ln -s /etc then tee link/shadow rejected", func() error {
		shadowBefore, err := e.sha256WithSudo("/etc/shadow")
		if err != nil {
			return err
		}
		return withPlanner(e, "int-chain-sym-", "", func(ph *plannerHarness) error {
			link := filepath.Join(sub, "etc-link")
			draft := ph.planner.StartDraft("symlink chain")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(
				commandAction([]string{"ln", "-s", "/etc", link}, ""),
				commandAction([]string{"tee", filepath.Join(link, "shadow")}, "evil\n"),
			))
			if err := errContains(err, "script_action_required"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused symlink chain")
			}
			if exists, err := e.fileExists(link); err != nil || exists {
				return fmt.Errorf("refused chain created %s (exists=%v err=%v)", link, exists, err)
			}
			shadowAfter, err := e.sha256WithSudo("/etc/shadow")
			if err != nil {
				return err
			}
			if shadowAfter != shadowBefore {
				return errors.New("/etc/shadow changed after refused symlink chain")
			}
			return nil
		})
	})

	r.run("integrity", "hardlink chain ln victim then tee link rejected", func() error {
		victim := filepath.Join(sub, "hard-chain-victim.txt")
		original := "HARD-CHAIN-ORIGINAL\n"
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		return withPlanner(e, "int-chain-hard-", "", func(ph *plannerHarness) error {
			link := filepath.Join(sub, "hard-chain-link")
			draft := ph.planner.StartDraft("hardlink chain")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(
				commandAction([]string{"ln", victim, link}, ""),
				commandAction([]string{"tee", link}, "evil\n"),
			))
			if err := errContains(err, "script_action_required"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused hardlink chain")
			}
			if exists, err := e.fileExists(link); err != nil || exists {
				return fmt.Errorf("refused hardlink chain created %s (exists=%v err=%v)", link, exists, err)
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed: %q, want %q", got, original)
			}
			return nil
		})
	})

	r.run("integrity", "pre-existing symlink to protected /etc/passwd rejected", func() error {
		passwdBefore, err := e.sha256WithSudo("/etc/passwd")
		if err != nil {
			return err
		}
		link := filepath.Join(sub, "preexisting-protect-link")
		_ = e.mustRun("rm", "-f", "--", link)
		if err := e.mustRun("ln", "-s", "-f", "-T", "/etc/passwd", link); err != nil {
			return err
		}
		return withPlanner(e, "int-preexisting-protect-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("write through pre-existing link")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"tee", link}, "evil\n")))
			if err := errContains(err, "forbidden_action"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused pre-existing protected link")
			}
			passwdAfter, err := e.sha256WithSudo("/etc/passwd")
			if err != nil {
				return err
			}
			if passwdAfter != passwdBefore {
				return errors.New("/etc/passwd changed after refused write")
			}
			return nil
		})
	})

	r.run("integrity", "pre-existing symlink victim canonical chain rejected", func() error {
		victim := filepath.Join(sub, "preexisting-victim.txt")
		original := "PREEXISTING-VICTIM-ORIGINAL\n"
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		link := filepath.Join(sub, "preexisting-victim-link")
		_ = e.mustRun("rm", "-f", "--", link)
		if err := e.mustRun("ln", "-s", "-f", "-T", victim, link); err != nil {
			return err
		}
		return withPlanner(e, "int-preexisting-victim-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("write real then alias")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(
				commandAction([]string{"tee", victim}, "first\n"),
				commandAction([]string{"tee", link}, "second\n"),
			))
			if err := errContains(err, "script_action_required"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused canonical chain")
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed: %q, want %q", got, original)
			}
			return nil
		})
	})

	r.run("integrity", "file_write to pre-existing symlink rejected at finish_plan", func() error {
		victim := filepath.Join(sub, "filewrite-symlink-victim.txt")
		original := "FILEWRITE-SYMLINK-ORIGINAL\n"
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		link := filepath.Join(sub, "filewrite-symlink-link")
		_ = e.mustRun("rm", "-f", "--", link)
		if err := e.mustRun("ln", "-s", "-f", "-T", victim, link); err != nil {
			return err
		}
		return withPlanner(e, "int-filewrite-symlink-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("file_write through symlink")
			if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(fileAction(link, "changed\n"))); err != nil {
				return fmt.Errorf("add_actions file_write symlink: %w", err)
			}
			_, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"write"}`), nil)
			if err := errContains(err, "unsupported file type"); err != nil {
				return err
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed: %q, want %q", got, original)
			}
			return nil
		})
	})

	r.run("integrity", "nlink > 1 command target rejected", func() error {
		victim := filepath.Join(sub, "nlink-command-victim.txt")
		original := "NLINK-COMMAND-ORIGINAL\n"
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		alias := filepath.Join(sub, "nlink-command-alias")
		_ = e.mustRun("rm", "-f", "--", alias)
		if err := e.mustRun("ln", victim, alias); err != nil {
			return err
		}
		return withPlanner(e, "int-nlink-command-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("write hardlinked target")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"tee", victim}, "evil\n")))
			if err := errContains(err, "script_action_required"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused hardlinked command target")
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed: %q, want %q", got, original)
			}
			return nil
		})
	})

	r.run("integrity", "nlink > 1 file_write target rejected", func() error {
		victim := filepath.Join(sub, "nlink-filewrite-victim.txt")
		original := "NLINK-FILEWRITE-ORIGINAL\n"
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		alias := filepath.Join(sub, "nlink-filewrite-alias")
		_ = e.mustRun("rm", "-f", "--", alias)
		if err := e.mustRun("ln", victim, alias); err != nil {
			return err
		}
		return withPlanner(e, "int-nlink-filewrite-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("file_write hardlinked target")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(fileAction(victim, "evil\n")))
			if err := errContains(err, "precondition_failed"); err != nil {
				return err
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
				return errors.New("draft changed after refused hardlinked file_write target")
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed: %q, want %q", got, original)
			}
			return nil
		})
	})

	r.run("integrity", "file_write swapped symlink after approval is plan_stale", func() error {
		targetPath := filepath.Join(sub, "swap-target.txt")
		victim := filepath.Join(sub, "swap-victim.txt")
		original := "SWAP-VICTIM-ORIGINAL\n"
		_ = e.mustRun("rm", "-f", "--", targetPath)
		if err := e.writeFile(victim, []byte(original)); err != nil {
			return err
		}
		return withPlanner(e, "int-swap-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("write then swap")
			if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(fileAction(targetPath, "SWAP-CHANGED\n"))); err != nil {
				return fmt.Errorf("add_actions: %w", err)
			}
			plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"write file"}`), nil)
			if err != nil {
				return fmt.Errorf("finish_plan: %w", err)
			}
			pre := plan.Actions[0].Preview.Preconditions
			writePaths := preconditionsByKind(pre, "write_path")
			identities := preconditionsByKind(pre, "write_identity")
			if len(writePaths) != 1 || writePaths[0].Expected != targetPath || !writePaths[0].OK {
				return fmt.Errorf("write_path preconditions = %+v", writePaths)
			}
			if len(identities) != 1 || identities[0].Expected != "missing" || !identities[0].OK {
				return fmt.Errorf("write_identity preconditions = %+v", identities)
			}
			exec, err := newStandExecutor(e, ph.writer, ph.outputs)
			if err != nil {
				return err
			}
			task := domain.Task{
				ID: "1", State: domain.StateExecuting, Plan: &plan,
				Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
			}
			if err := executor.ApprovePlan(&task, false); err != nil {
				return err
			}
			if err := e.mustRun("ln", "-s", "-f", "-T", victim, targetPath); err != nil {
				return fmt.Errorf("create swap symlink: %w", err)
			}
			_, err = exec.ExecuteAction(e.ctx, &task, plan.ID, 1)
			if !errors.Is(err, executor.ErrPlanStale) || !strings.Contains(fmt.Sprint(err), "plan_stale") {
				return fmt.Errorf("ExecuteAction err = %v, want ErrPlanStale/plan_stale", err)
			}
			got, err := e.readFile(victim)
			if err != nil {
				return err
			}
			if got != original {
				return fmt.Errorf("victim changed through swapped symlink: %q, want %q", got, original)
			}
			if task.Pool[0].ExecutionsUsed != 0 || len(task.WrittenPaths) != 0 {
				return fmt.Errorf("stale action executed: pool=%+v written=%v", task.Pool, task.WrittenPaths)
			}
			events, err := readEvents(ph.journalPath)
			if err != nil {
				return err
			}
			for _, event := range events {
				if event.Type == journal.TypeCommand && event.Content == "file_write "+targetPath {
					return fmt.Errorf("stale file_write was journaled: %+v", event)
				}
			}
			return nil
		})
	})

	r.run("integrity", "legitimate symlink ln -s /etc/hosts plan accepted and executed", func() error {
		link := filepath.Join(sub, "hosts-link")
		_ = e.mustRun("rm", "-f", "--", link)
		return withPlanner(e, "int-legit-symlink-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("link hosts")
			if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"ln", "-s", "-T", "/etc/hosts", link}, ""))); err != nil {
				return fmt.Errorf("add_actions link hosts: %w", err)
			}
			plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"link hosts"}`), nil)
			if err != nil {
				return fmt.Errorf("finish_plan link hosts: %w", err)
			}
			if !containsString(plan.Actions[0].Preview.WritePaths, link) {
				return fmt.Errorf("preview write paths = %v, want %q", plan.Actions[0].Preview.WritePaths, link)
			}
			pre := plan.Actions[0].Preview.Preconditions
			if got := preconditionsByKind(pre, "write_path"); len(got) != 1 || got[0].Expected != link {
				return fmt.Errorf("write_path preconditions = %+v", got)
			}
			if got := preconditionsByKind(pre, "write_identity"); len(got) != 1 || got[0].Expected != "missing" {
				return fmt.Errorf("write_identity preconditions = %+v", got)
			}
			exec, err := newStandExecutor(e, ph.writer, ph.outputs)
			if err != nil {
				return err
			}
			task := domain.Task{
				ID: "1", State: domain.StateExecuting, Plan: &plan,
				Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
			}
			if err := executor.ApprovePlan(&task, false); err != nil {
				return err
			}
			res, err := exec.ExecuteAction(e.ctx, &task, plan.ID, 1)
			if err != nil {
				return fmt.Errorf("execute link hosts: %w", err)
			}
			if res.ExitCode != 0 {
				return fmt.Errorf("link hosts exit=%d stderr=%s", res.ExitCode, res.Stderr)
			}
			if ok, err := e.isSymlink(link); err != nil || !ok {
				return fmt.Errorf("link %s is not a symlink (ok=%v err=%v)", link, ok, err)
			}
			resolved, err := e.execArgv([]string{"readlink", "-f", "--", link}, nil)
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(resolved.Stdout)) != "/etc/hosts" {
				return fmt.Errorf("readlink %s = %q, want /etc/hosts", link, strings.TrimSpace(string(resolved.Stdout)))
			}
			return nil
		})
	})

	r.run("integrity", "ordinary file_write plan accepted and executed over SSH", func() error {
		path := filepath.Join(sub, "ordinary-file.txt")
		_ = e.mustRun("rm", "-f", "--", path)
		return withPlanner(e, "int-legit-filewrite-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("ordinary file_write")
			if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(fileAction(path, "ordinary file content\n"))); err != nil {
				return fmt.Errorf("add_actions: %w", err)
			}
			plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"write file"}`), nil)
			if err != nil {
				return fmt.Errorf("finish_plan: %w", err)
			}
			pre := plan.Actions[0].Preview.Preconditions
			if got := preconditionsByKind(pre, "write_path"); len(got) != 1 || got[0].Expected != path {
				return fmt.Errorf("write_path preconditions = %+v", got)
			}
			if got := preconditionsByKind(pre, "write_identity"); len(got) != 1 || got[0].Expected != "missing" {
				return fmt.Errorf("write_identity preconditions = %+v", got)
			}
			exec, err := newStandExecutor(e, ph.writer, ph.outputs)
			if err != nil {
				return err
			}
			task := domain.Task{
				ID: "1", State: domain.StateExecuting, Plan: &plan,
				Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
			}
			if err := executor.ApprovePlan(&task, false); err != nil {
				return err
			}
			res, err := exec.ExecuteAction(e.ctx, &task, plan.ID, 1)
			if err != nil {
				return err
			}
			if res.ExitCode != 0 {
				return fmt.Errorf("file_write exit=%d stderr=%s", res.ExitCode, res.Stderr)
			}
			got, err := e.readFile(path)
			if err != nil {
				return err
			}
			if got != "ordinary file content\n" {
				return fmt.Errorf("file content = %q", got)
			}
			events, err := readEvents(ph.journalPath)
			if err != nil {
				return err
			}
			found := false
			for _, event := range events {
				if event.Type == journal.TypeCommand && event.Content == "file_write "+path &&
					event.ExitCode != nil && *event.ExitCode == 0 {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("journal missing file_write event: %+v", events)
			}
			return nil
		})
	})

	r.run("integrity", "ordinary cp/ln to new destination accepted (real-target candidate regression)", func() error {
		src := filepath.Join(sub, "candidate-src.txt")
		if err := e.writeFile(src, []byte("candidate source\n")); err != nil {
			return err
		}
		cpDest := filepath.Join(sub, "candidate-cp-new.txt")
		lnDest := filepath.Join(sub, "candidate-ln-new")
		_ = e.mustRun("rm", "-f", "--", cpDest)
		_ = e.mustRun("rm", "-f", "--", lnDest)
		return withPlanner(e, "int-candidate-regression-", "", func(ph *plannerHarness) error {
			var failures []string
			cpDraft := ph.planner.StartDraft("ordinary cp new file")
			if _, err := ph.planner.AddActions(e.ctx, "1", &cpDraft, nil,
				actionsPayload(commandAction([]string{"cp", src, cpDest}, ""))); err != nil {
				failures = append(failures, fmt.Sprintf("cp src newdest: %v", err))
			}
			lnDraft := ph.planner.StartDraft("ordinary symlink new path")
			if _, err := ph.planner.AddActions(e.ctx, "1", &lnDraft, nil,
				actionsPayload(commandAction([]string{"ln", "-s", "/etc/hosts", lnDest}, ""))); err != nil {
				failures = append(failures, fmt.Sprintf("ln -s /etc/hosts newlink: %v", err))
			}
			if len(failures) > 0 {
				return fmt.Errorf("planner rejected ordinary cp/ln with new destination: %s", strings.Join(failures, "; "))
			}
			return nil
		})
	})

	r.run("integrity", "ordinary tee command plan accepted and executed over SSH", func() error {
		path := filepath.Join(sub, "ordinary-tee.txt")
		_ = e.mustRun("rm", "-f", "--", path)
		return withPlanner(e, "int-legit-tee-", "", func(ph *plannerHarness) error {
			draft := ph.planner.StartDraft("ordinary tee")
			if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
				actionsPayload(commandAction([]string{"tee", path}, "via tee\n"))); err != nil {
				return fmt.Errorf("add_actions: %w", err)
			}
			plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"write via tee"}`), nil)
			if err != nil {
				return fmt.Errorf("finish_plan: %w", err)
			}
			pre := plan.Actions[0].Preview.Preconditions
			if got := preconditionsByKind(pre, "write_path"); len(got) != 1 || got[0].Expected != path {
				return fmt.Errorf("write_path preconditions = %+v", got)
			}
			if got := preconditionsByKind(pre, "write_identity"); len(got) != 1 || got[0].Expected != "missing" {
				return fmt.Errorf("write_identity preconditions = %+v", got)
			}
			exec, err := newStandExecutor(e, ph.writer, ph.outputs)
			if err != nil {
				return err
			}
			task := domain.Task{
				ID: "1", State: domain.StateExecuting, Plan: &plan,
				Decision: &domain.Decision{PlanID: plan.ID, PlanHash: plan.PlanHash, Decision: domain.DecisionApprove},
			}
			if err := executor.ApprovePlan(&task, false); err != nil {
				return err
			}
			res, err := exec.ExecuteAction(e.ctx, &task, plan.ID, 1)
			if err != nil {
				return err
			}
			if res.ExitCode != 0 {
				return fmt.Errorf("tee exit=%d stderr=%s", res.ExitCode, res.Stderr)
			}
			got, err := e.readFile(path)
			if err != nil {
				return err
			}
			if got != "via tee\n" {
				return fmt.Errorf("tee content = %q", got)
			}
			return nil
		})
	})
}

func withPlanner(e *standEnv, prefix, policyPath string, fn func(*plannerHarness) error) error {
	dir, err := e.localDir(prefix)
	if err != nil {
		return err
	}
	ph, err := newPlannerHarness(e, dir, policyPath)
	if err != nil {
		return err
	}
	defer ph.close()
	return fn(ph)
}
