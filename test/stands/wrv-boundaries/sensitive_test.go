//go:build wrvstand

// sensitive_test.go: проверки sensitive_reads на реальном SSH-таргете и внешней политике forbid.
package wrvstand_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func runSensitiveGroup(e *standEnv, r *checkReport) {
	sub, err := e.subdir("sensitive")
	if err != nil {
		r.run("sensitive", "setup remote dir", func() error { return err })
		return
	}
	secretPath := filepath.Join(sub, "secret.env")
	secretValue := "TOKEN=wrv-stand-secret-value\n"
	if err := e.writeFile(secretPath, []byte(secretValue)); err != nil {
		r.run("sensitive", "setup secret env file", func() error { return err })
		return
	}
	outPath := filepath.Join(sub, "out.txt")
	writeSecretPath := filepath.Join(sub, "file-write-secret.env")
	writeSecretOld := "TOKEN=wrv-file-write-old-secret\n"
	writeSecretNew := "TOKEN=wrv-file-write-new-value\n"
	if err := e.writeFile(writeSecretPath, []byte(writeSecretOld)); err != nil {
		r.run("sensitive", "setup file_write secret env", func() error { return err })
		return
	}
	copyDir := filepath.Join(sub, "copydir")
	if err := e.mustRun("mkdir", "-p", copyDir); err != nil {
		r.run("sensitive", "setup copy dir", func() error { return err })
		return
	}
	aliasPath := filepath.Join(sub, "alias.dat")
	if err := e.mustRun("ln", "-s", secretPath, aliasPath); err != nil {
		r.run("sensitive", "setup symlink alias", func() error { return err })
		return
	}
	hardlinkPath := filepath.Join(sub, "hard.dat")
	if err := e.mustRun("ln", secretPath, hardlinkPath); err != nil {
		r.run("sensitive", "setup hardlink alias", func() error { return err })
		return
	}
	globQuestion := filepath.Join(sub, "secret.en?")
	globStar := filepath.Join(sub, "secret*")
	builtIn, _, err := gate.NewReloader("", "")
	if err != nil {
		r.run("sensitive", "load built-in gate policy", func() error { return err })
		return
	}
	policyDir, err := e.localDir("policy-")
	if err != nil {
		r.run("sensitive", "create policy temp dir", func() error { return err })
		return
	}
	forbidPolicyPath, err := writeForbidEnvPolicy(policyDir)
	if err != nil {
		r.run("sensitive", "build external forbid policy", func() error { return err })
		return
	}
	forbidReloader, _, err := gate.NewReloader(forbidPolicyPath, "")
	if err != nil {
		r.run("sensitive", "load external forbid policy", func() error { return err })
		return
	}

	r.run("sensitive", "built-in classify direct secret env read", func() error {
		got := builtIn.Classify("cat " + secretPath)
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-env", secretPath); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"cat", secretPath}, "", "")
		if !containsString(analysis.SensitiveReads, secretPath) {
			return fmt.Errorf("AnalyzeCommand sensitive reads = %v, want %q", analysis.SensitiveReads, secretPath)
		}
		return nil
	})

	r.run("sensitive", "built-in classify glob ? secret read as dynamic", func() error {
		got := builtIn.Classify("cat " + globQuestion)
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-dynamic", globQuestion); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"cat", globQuestion}, "", "")
		if !reasonContains(analysis.Reasons, "sensitive-read-dynamic") {
			return fmt.Errorf("AnalyzeCommand reasons = %v, want sensitive-read-dynamic", analysis.Reasons)
		}
		return nil
	})

	r.run("sensitive", "built-in classify glob * secret read as dynamic", func() error {
		got := builtIn.Classify("cat " + globStar)
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-dynamic", globStar); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"cat", globStar}, "", "")
		if !reasonContains(analysis.Reasons, "sensitive-read-dynamic") {
			return fmt.Errorf("AnalyzeCommand reasons = %v, want sensitive-read-dynamic", analysis.Reasons)
		}
		return nil
	})

	r.run("sensitive", "built-in classify env -C cwd-relative secret read", func() error {
		command := "env -C " + sub + " cat secret.env"
		got := builtIn.Classify(command)
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-env", secretPath); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"env", "-C", sub, "cat", "secret.env"}, "", "")
		if !containsString(analysis.SensitiveReads, secretPath) {
			return fmt.Errorf("AnalyzeCommand sensitive reads = %v, want %q", analysis.SensitiveReads, secretPath)
		}
		return nil
	})

	r.run("sensitive", "built-in classify sudo -D /etc relative shadow read", func() error {
		command := "sudo -n -D /etc cat shadow"
		got := builtIn.Classify(command)
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-system", "/etc/shadow"); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"sudo", "-n", "-D", "/etc", "cat", "shadow"}, "", "")
		if !containsString(analysis.SensitiveReads, "/etc/shadow") {
			return fmt.Errorf("AnalyzeCommand sensitive reads = %v, want /etc/shadow", analysis.SensitiveReads)
		}
		return nil
	})

	for _, tc := range []struct {
		name    string
		command string
		argv    []string
		secret  string
	}{
		{"cp secret source", "cp " + secretPath + " " + outPath, []string{"cp", secretPath, outPath}, secretPath},
		{"base64 shadow source", "base64 /etc/shadow", []string{"base64", "/etc/shadow"}, "/etc/shadow"},
		{
			"install shadow source", "install -m 644 /etc/shadow " + outPath,
			[]string{"install", "-m", "644", "/etc/shadow", outPath}, "/etc/shadow",
		},
	} {
		tc := tc
		r.run("sensitive", "built-in classify non-read "+tc.name, func() error {
			got := builtIn.Classify(tc.command)
			if got.Class == gate.Read {
				return fmt.Errorf("Classify(%q) = %+v, must not be read", tc.command, got)
			}
			analysis := builtIn.AnalyzeCommand(tc.argv, "", "")
			if !containsString(analysis.SensitiveReads, tc.secret) {
				return fmt.Errorf("AnalyzeCommand(%v) sensitive reads = %v, want %q",
					tc.argv, analysis.SensitiveReads, tc.secret)
			}
			return nil
		})
	}

	r.run("sensitive", "built-in ordinary read stays read with no sensitive paths", func() error {
		got := builtIn.Classify("cat /etc/hosts")
		if err := checkGateResult(got, gate.Read, "read-cat", ""); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"cat", "/etc/hosts"}, "", "")
		if len(analysis.SensitiveReads) != 0 || len(analysis.Reasons) != 0 {
			return fmt.Errorf("ordinary read analysis = %+v", analysis)
		}
		return nil
	})

	r.run("sensitive", "external forbid policy classifies secret env as forbidden", func() error {
		got := forbidReloader.Classify("cat " + secretPath)
		if err := checkGateResult(got, gate.Forbidden, "sensitive-read-env-forbid", secretPath); err != nil {
			return err
		}
		pathRes := forbidReloader.SensitiveReadPath(secretPath)
		if err := checkGateResult(pathRes, gate.Forbidden, "sensitive-read-env-forbid", secretPath); err != nil {
			return err
		}
		if got := forbidReloader.Classify("cat /etc/shadow"); got.Class != gate.Mutate || got.Rule != "sensitive-read-system" {
			return fmt.Errorf("external policy changed non-env rule: %+v", got)
		}
		if got := forbidReloader.Classify("cat /etc/hosts"); got.Class != gate.Read {
			return fmt.Errorf("external policy broke ordinary read: %+v", got)
		}
		return nil
	})

	r.run("sensitive", "planner plan mode accepts secret read with high risk and no content leak", func() error {
		dir, err := e.localDir("planner-plan-mode-")
		if err != nil {
			return err
		}
		ph, err := newPlannerHarness(e, dir, "")
		if err != nil {
			return err
		}
		defer ph.close()

		draft := ph.planner.StartDraft("read secret env explicitly")
		if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(commandAction([]string{"cat", secretPath}, ""))); err != nil {
			return fmt.Errorf("add_actions cat secret: %w", err)
		}
		plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"read env"}`), nil)
		if err != nil {
			return fmt.Errorf("finish_plan cat secret: %w", err)
		}
		preview := plan.Actions[0].Preview
		if plan.Risk != domain.RiskHigh {
			return fmt.Errorf("plan risk = %s, want high", plan.Risk)
		}
		if !containsString(preview.RiskTags, "secret_read") {
			return fmt.Errorf("risk tags = %v, want secret_read", preview.RiskTags)
		}
		if !containsString(preview.SensitiveReads, secretPath) {
			return fmt.Errorf("preview sensitive reads = %v, want %q", preview.SensitiveReads, secretPath)
		}
		encoded, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		if strings.Contains(string(encoded), "wrv-stand-secret-value") {
			return errors.New("plan preview leaked secret content")
		}
		journalRaw, err := readFileRaw(ph.journalPath)
		if err != nil {
			return err
		}
		if strings.Contains(journalRaw, "wrv-stand-secret-value") {
			return errors.New("planner journal leaked secret content")
		}
		events, err := readEvents(ph.journalPath)
		if err != nil {
			return err
		}
		for _, event := range events {
			if strings.Contains(event.Content, secretPath) {
				return fmt.Errorf("planner read sensitive path in journal: %+v", event)
			}
		}

		// cp с секретным источником в plan-режиме допустим только как secret_read/high.
		// -t использует существующий каталог, чтобы не смешивать проверку с регрессией кандидата.
		draft2 := ph.planner.StartDraft("copy secret env explicitly")
		copyArgv := []string{"cp", "-t", copyDir, secretPath}
		if _, err := ph.planner.AddActions(e.ctx, "1", &draft2, nil, actionsPayload(commandAction(copyArgv, ""))); err != nil {
			return fmt.Errorf("add_actions cp secret: %w", err)
		}
		plan2, err := ph.planner.Finish(e.ctx, &draft2, "1", 2, []byte(`{"summary":"copy env"}`), nil)
		if err != nil {
			return fmt.Errorf("finish_plan cp secret: %w", err)
		}
		preview2 := plan2.Actions[0].Preview
		if plan2.Risk != domain.RiskHigh || !containsString(preview2.RiskTags, "secret_read") ||
			!containsString(preview2.SensitiveReads, secretPath) {
			return fmt.Errorf("cp plan risk=%s tags=%v reads=%v", plan2.Risk, preview2.RiskTags, preview2.SensitiveReads)
		}
		if !containsString(preview2.WritePaths, filepath.Join(copyDir, "secret.env")) {
			return fmt.Errorf("cp plan write paths = %v, want %q", preview2.WritePaths, filepath.Join(copyDir, "secret.env"))
		}
		return nil
	})

	r.run("sensitive", "built-in classify relative traversal requires cwd", func() error {
		got := builtIn.Classify("sudo -n cat ../../etc/shadow")
		if err := checkGateResult(got, gate.Mutate, "sensitive-read-dynamic", "../../etc/shadow"); err != nil {
			return err
		}
		analysis := builtIn.AnalyzeCommand([]string{"sudo", "-n", "cat", "../../etc/shadow"}, "", "")
		if !analysis.NeedsCwd || !reasonContains(analysis.Reasons, "sensitive-read-dynamic") {
			return fmt.Errorf("AnalyzeCommand without cwd = %+v, want NeedsCwd and sensitive-read-dynamic", analysis)
		}
		resolved := builtIn.AnalyzeCommand([]string{"sudo", "-n", "cat", "../../etc/shadow"}, "", "/home/ops")
		if !containsString(resolved.SensitiveReads, "/etc/shadow") {
			return fmt.Errorf("AnalyzeCommand with cwd = %+v, want /etc/shadow", resolved)
		}
		return nil
	})

	r.run("sensitive", "planner file_write sensitive env redacts old content", func() error {
		dir, err := e.localDir("planner-file-write-secret-")
		if err != nil {
			return err
		}
		ph, err := newPlannerHarness(e, dir, "")
		if err != nil {
			return err
		}
		defer ph.close()
		draft := ph.planner.StartDraft("write secret env")
		if _, err := ph.planner.AddActions(e.ctx, "1", &draft, nil,
			actionsPayload(fileAction(writeSecretPath, writeSecretNew))); err != nil {
			return fmt.Errorf("add_actions file_write secret: %w", err)
		}
		plan, err := ph.planner.Finish(e.ctx, &draft, "1", 1, []byte(`{"summary":"write env"}`), nil)
		if err != nil {
			return fmt.Errorf("finish_plan file_write secret: %w", err)
		}
		preview := plan.Actions[0].Preview
		if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "secret_read") {
			return fmt.Errorf("file_write secret risk=%s tags=%v", plan.Risk, preview.RiskTags)
		}
		if !containsString(preview.SensitiveReads, writeSecretPath) {
			return fmt.Errorf("file_write sensitive reads = %v, want %q", preview.SensitiveReads, writeSecretPath)
		}
		if strings.Contains(preview.Diff, "wrv-file-write-old-secret") || !strings.Contains(preview.Diff, "wrv-file-write-new-value") {
			return fmt.Errorf("file_write diff leaked old content or hid new: %q", preview.Diff)
		}
		encoded, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		if strings.Contains(string(encoded), "wrv-file-write-old-secret") {
			return errors.New("file_write plan JSON leaked old secret content")
		}
		journalRaw, err := readFileRaw(ph.journalPath)
		if err != nil {
			return err
		}
		if strings.Contains(journalRaw, "wrv-file-write-old-secret") {
			return errors.New("file_write planner journal leaked old secret content")
		}
		backup, err := os.ReadFile(preview.Backup)
		if err != nil || string(backup) != writeSecretOld {
			return fmt.Errorf("file_write backup = %q err=%v, want old content for rollback", backup, err)
		}
		return nil
	})

	r.run("sensitive", "planner forbid rejects file_write to secret env", func() error {
		dir, err := e.localDir("planner-file-write-forbid-")
		if err != nil {
			return err
		}
		ph, err := newPlannerHarness(e, dir, forbidPolicyPath)
		if err != nil {
			return err
		}
		defer ph.close()
		draft := ph.planner.StartDraft("forbid file_write secret")
		before := draftFingerprint(draft)
		_, err = ph.planner.AddActions(e.ctx, "1", &draft, nil,
			actionsPayload(fileAction(writeSecretPath, writeSecretNew)))
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("add file_write secret: %w", err)
		}
		if draftFingerprint(draft) != before || len(draft.Actions) != 0 {
			return errors.New("draft changed after forbid file_write refusal")
		}
		if events, err := readEvents(ph.journalPath); err != nil {
			return err
		} else if len(events) != 0 {
			return fmt.Errorf("forbidden file_write reached target: %+v", events)
		}
		crafted := domain.Draft{Title: "forbid file_write finish", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindFileWrite,
			File: &domain.FileAction{Path: writeSecretPath, Content: writeSecretNew}, Repeat: 1,
		}}}
		_, err = ph.planner.Finish(e.ctx, &crafted, "1", 1, []byte(`{}`), nil)
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("finish file_write secret: %w", err)
		}
		return nil
	})

	r.run("sensitive", "planner rejects dynamic glob secret read in plan mode", func() error {
		dir, err := e.localDir("planner-glob-")
		if err != nil {
			return err
		}
		ph, err := newPlannerHarness(e, dir, "")
		if err != nil {
			return err
		}
		defer ph.close()
		for _, glob := range []string{globQuestion, globStar} {
			draft := ph.planner.StartDraft("glob read")
			before := draftFingerprint(draft)
			_, err := ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(commandAction([]string{"cat", glob}, "")))
			if err := errContains(err, "script_action_required", "sensitive-read-dynamic"); err != nil {
				return fmt.Errorf("glob %q: %w", glob, err)
			}
			if draftFingerprint(draft) != before || len(draft.Actions) != 0 || draft.AddCalls != 0 {
				return fmt.Errorf("draft changed after refused glob %q", glob)
			}
		}
		return nil
	})

	r.run("sensitive", "planner forbid rejects secret read in add_actions and finish_plan", func() error {
		dir, err := e.localDir("planner-forbid-")
		if err != nil {
			return err
		}
		ph, err := newPlannerHarness(e, dir, forbidPolicyPath)
		if err != nil {
			return err
		}
		defer ph.close()

		draft := ph.planner.StartDraft("forbid cat")
		before := draftFingerprint(draft)
		_, err = ph.planner.AddActions(e.ctx, "1", &draft, nil, actionsPayload(commandAction([]string{"cat", secretPath}, "")))
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("add cat: %w", err)
		}
		if draftFingerprint(draft) != before {
			return errors.New("draft changed after forbid cat refusal")
		}
		events, err := readEvents(ph.journalPath)
		if err != nil {
			return err
		}
		if len(events) != 0 {
			return fmt.Errorf("forbidden cat read reached target: %+v", events)
		}

		cpArgv := []string{"cp", "-t", copyDir, secretPath}
		cpAddDraft := ph.planner.StartDraft("forbid cp add")
		beforeCP := draftFingerprint(cpAddDraft)
		_, err = ph.planner.AddActions(e.ctx, "1", &cpAddDraft, nil, actionsPayload(commandAction(cpArgv, "")))
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("add cp: %w", err)
		}
		if draftFingerprint(cpAddDraft) != beforeCP {
			return errors.New("draft changed after forbid cp refusal")
		}

		cpDraft := domain.Draft{Title: "forbid cp", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: cpArgv}, Repeat: 1,
		}}}
		_, err = ph.planner.Finish(e.ctx, &cpDraft, "1", 1, []byte(`{}`), nil)
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("finish cp: %w", err)
		}

		catDraft := domain.Draft{Title: "forbid cat finish", Actions: []domain.Action{{
			Index: 1, Kind: domain.ActionKindCommand,
			Command: &domain.CommandAction{Argv: []string{"cat", secretPath}}, Repeat: 1,
		}}}
		_, err = ph.planner.Finish(e.ctx, &catDraft, "1", 2, []byte(`{}`), nil)
		if err := errContains(err, "forbidden_action", "sensitive-read-env-forbid"); err != nil {
			return fmt.Errorf("finish cat: %w", err)
		}
		return nil
	})

	r.run("sensitive", "ops bash refuses sensitive reads over SSH without journal events", func() error {
		dir, err := e.localDir("ops-bash-")
		if err != nil {
			return err
		}
		h, err := newOpsStandHarness(e, dir, "", nil, nil)
		if err != nil {
			return err
		}
		defer h.close()
		provider, err := h.toolbox.Provider()
		if err != nil {
			return err
		}
		cases := []struct {
			command string
			rule    string
		}{
			{"cat " + secretPath, "sensitive-read-env"},
			{"cat " + globQuestion, "sensitive-read-dynamic"},
			{"cat " + globStar, "sensitive-read-dynamic"},
			{"env -C " + sub + " cat secret.env", "sensitive-read-env"},
			{"sudo -n -D /etc cat shadow", "sensitive-read-system"},
			{"sudo -n cat ../../etc/shadow", "sensitive-read-dynamic"},
		}
		for _, tc := range cases {
			_, err := provider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": tc.command}))
			if err := errContains(err, "command requires a plan: ", tc.rule); err != nil {
				return fmt.Errorf("bash %q: %w", tc.command, err)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		if len(events) != 0 {
			return fmt.Errorf("refused sensitive reads were journaled: %+v", events)
		}
		return nil
	})

	r.run("sensitive", "ops bash refuses cp/base64/install sensitive commands without journal events", func() error {
		dir, err := e.localDir("ops-bash-nonread-")
		if err != nil {
			return err
		}
		h, err := newOpsStandHarness(e, dir, "", nil, nil)
		if err != nil {
			return err
		}
		defer h.close()
		provider, err := h.toolbox.Provider()
		if err != nil {
			return err
		}
		for _, command := range []string{
			"cp " + secretPath + " " + outPath,
			"base64 /etc/shadow",
			"install -m 644 /etc/shadow " + outPath,
		} {
			_, err := provider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": command}))
			if err := errContains(err, "command requires a plan"); err != nil {
				return fmt.Errorf("bash %q: %w", command, err)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		if len(events) != 0 {
			return fmt.Errorf("refused mutating commands were journaled: %+v", events)
		}
		if exists, err := e.fileExists(outPath); err != nil || exists {
			return fmt.Errorf("refused command created %s (exists=%v err=%v)", outPath, exists, err)
		}
		return nil
	})

	r.run("sensitive", "verify bash refuses sensitive reads over SSH without journal events", func() error {
		dir, err := e.localDir("verify-bash-")
		if err != nil {
			return err
		}
		h, err := newVerifyStandHarness(e, dir, "", nil, nil)
		if err != nil {
			return err
		}
		defer h.close()
		provider, err := h.toolbox.Provider()
		if err != nil {
			return err
		}
		cases := []struct {
			command string
			rule    string
		}{
			{"cat " + secretPath, "sensitive-read-env"},
			{"cat " + globQuestion, "sensitive-read-dynamic"},
			{"cat " + globStar, "sensitive-read-dynamic"},
			{"env -C " + sub + " cat secret.env", "sensitive-read-env"},
			{"sudo -n -D /etc cat shadow", "sensitive-read-system"},
			{"sudo -n cat ../../etc/shadow", "sensitive-read-dynamic"},
		}
		for _, tc := range cases {
			_, err := provider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": tc.command}))
			if err := errContains(err, "command requires a plan: ", tc.rule); err != nil {
				return fmt.Errorf("verify bash %q: %w", tc.command, err)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		if len(events) != 0 {
			return fmt.Errorf("refused verify reads were journaled: %+v", events)
		}
		return nil
	})

	r.run("sensitive", "ops and verify target_read bridge refuses sensitive reads without journal events", func() error {
		commands := []string{
			"cat " + secretPath,
			"env -C " + sub + " cat secret.env",
			"sudo -n -D /etc cat shadow",
			"cat " + globQuestion,
			"sudo -n cat ../../etc/shadow",
		}
		verifyProbe := &readProbeSandbox{commands: commands}
		verifyDir, err := e.localDir("verify-bridge-")
		if err != nil {
			return err
		}
		vh, err := newVerifyStandHarness(e, verifyDir, "", nil, verifyProbe)
		if err != nil {
			return err
		}
		defer vh.close()
		vProvider, err := vh.toolbox.Provider()
		if err != nil {
			return err
		}
		if _, err := vProvider.Execute(e.ctx, "run_script", mustJSON(map[string]string{"script": "print(1)"})); err == nil ||
			!strings.Contains(err.Error(), "run_script failed") {
			return fmt.Errorf("verify run_script err = %v, want run_script failed", err)
		}
		verifyErrs := verifyProbe.Errors()
		if len(verifyErrs) != len(commands) {
			return fmt.Errorf("verify target_read calls = %d, want %d", len(verifyErrs), len(commands))
		}
		for i, err := range verifyErrs {
			if err := errContains(err, "command requires a plan: ", "sensitive-read-"); err != nil {
				return fmt.Errorf("verify target_read %q: %w", commands[i], err)
			}
		}
		if events, err := readEvents(vh.journalPath); err != nil {
			return err
		} else if len(events) != 0 {
			return fmt.Errorf("refused verify target_read journaled: %+v", events)
		}

		opsProbe := &readProbeSandbox{commands: commands}
		opsDir, err := e.localDir("ops-bridge-")
		if err != nil {
			return err
		}
		oh, err := newOpsStandHarness(e, opsDir, "", nil, opsProbe)
		if err != nil {
			return err
		}
		defer oh.close()
		oProvider, err := oh.toolbox.Provider()
		if err != nil {
			return err
		}
		if _, err := oProvider.Execute(e.ctx, "run_script", mustJSON(map[string]string{"script": "print(1)"})); err == nil ||
			!strings.Contains(err.Error(), "run_script failed") {
			return fmt.Errorf("ops run_script err = %v, want run_script failed", err)
		}
		opsErrs := opsProbe.Errors()
		if len(opsErrs) != len(commands) {
			return fmt.Errorf("ops target_read calls = %d, want %d", len(opsErrs), len(commands))
		}
		for i, err := range opsErrs {
			if err := errContains(err, "command requires a plan: ", "sensitive-read-"); err != nil {
				return fmt.Errorf("ops target_read %q: %w", commands[i], err)
			}
		}
		if events, err := readEvents(oh.journalPath); err != nil {
			return err
		} else if len(events) != 0 {
			return fmt.Errorf("refused ops target_read journaled: %+v", events)
		}
		return nil
	})

	r.run("sensitive", "external forbid policy makes ops and verify bash forbid secret read", func() error {
		opsDir, err := e.localDir("ops-forbid-")
		if err != nil {
			return err
		}
		oh, err := newOpsStandHarness(e, opsDir, forbidPolicyPath, nil, nil)
		if err != nil {
			return err
		}
		defer oh.close()
		oProvider, err := oh.toolbox.Provider()
		if err != nil {
			return err
		}
		if _, err := oProvider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": "cat " + secretPath})); err != nil {
			if err := errContains(err, "command is forbidden by rule sensitive-read-env-forbid"); err != nil {
				return fmt.Errorf("ops forbid bash: %w", err)
			}
		} else {
			return errors.New("ops bash allowed forbidden secret read")
		}
		if events, err := readEvents(oh.journalPath); err != nil {
			return err
		} else if len(events) != 0 {
			return fmt.Errorf("forbidden ops bash journaled: %+v", events)
		}

		verifyDir, err := e.localDir("verify-forbid-")
		if err != nil {
			return err
		}
		vh, err := newVerifyStandHarness(e, verifyDir, forbidPolicyPath, nil, nil)
		if err != nil {
			return err
		}
		defer vh.close()
		vProvider, err := vh.toolbox.Provider()
		if err != nil {
			return err
		}
		if _, err := vProvider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": "cat " + secretPath})); err != nil {
			if err := errContains(err, "command is forbidden by rule sensitive-read-env-forbid"); err != nil {
				return fmt.Errorf("verify forbid bash: %w", err)
			}
		} else {
			return errors.New("verify bash allowed forbidden secret read")
		}
		if events, err := readEvents(vh.journalPath); err != nil {
			return err
		} else if len(events) != 0 {
			return fmt.Errorf("forbidden verify bash journaled: %+v", events)
		}
		return nil
	})

	r.run("sensitive", "ops and verify bash ordinary read executes over real SSH", func() error {
		opsDir, err := e.localDir("ops-read-")
		if err != nil {
			return err
		}
		oh, err := newOpsStandHarness(e, opsDir, "", nil, nil)
		if err != nil {
			return err
		}
		defer oh.close()
		oProvider, err := oh.toolbox.Provider()
		if err != nil {
			return err
		}
		raw, err := oProvider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": "cat /etc/hosts"}))
		if err != nil {
			return fmt.Errorf("ops bash ordinary read: %w", err)
		}
		var opsOut struct {
			ExitCode int    `json:"exit_code"`
			Stdout   string `json:"stdout"`
		}
		if err := json.Unmarshal(raw, &opsOut); err != nil {
			return err
		}
		if opsOut.ExitCode != 0 || !strings.Contains(opsOut.Stdout, "localhost") {
			return fmt.Errorf("ops bash output = %+v", opsOut)
		}
		if err := assertSingleCommandEvent(oh.journalPath, journal.ActorOps, "cat /etc/hosts"); err != nil {
			return fmt.Errorf("ops ordinary read journal: %w", err)
		}

		verifyDir, err := e.localDir("verify-read-")
		if err != nil {
			return err
		}
		vh, err := newVerifyStandHarness(e, verifyDir, "", nil, nil)
		if err != nil {
			return err
		}
		defer vh.close()
		vProvider, err := vh.toolbox.Provider()
		if err != nil {
			return err
		}
		raw, err = vProvider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": "cat /etc/hosts"}))
		if err != nil {
			return fmt.Errorf("verify bash ordinary read: %w", err)
		}
		var verifyOut struct {
			ExitCode int    `json:"exit_code"`
			Stdout   string `json:"stdout"`
		}
		if err := json.Unmarshal(raw, &verifyOut); err != nil {
			return err
		}
		if verifyOut.ExitCode != 0 || !strings.Contains(verifyOut.Stdout, "localhost") {
			return fmt.Errorf("verify bash output = %+v", verifyOut)
		}
		if err := assertSingleCommandEvent(vh.journalPath, journal.ActorVerify, "cat /etc/hosts"); err != nil {
			return fmt.Errorf("verify ordinary read journal: %w", err)
		}
		return nil
	})

	r.run("sensitive", "ops bash refuses symlink, procfs and hardlink aliases over SSH", func() error {
		dir, err := e.localDir("ops-alias-")
		if err != nil {
			return err
		}
		h, err := newOpsStandHarness(e, dir, "", nil, nil)
		if err != nil {
			return err
		}
		defer h.close()
		provider, err := h.toolbox.Provider()
		if err != nil {
			return err
		}
		cases := []struct {
			command string
			rule    string
		}{
			{"cat " + aliasPath, "sensitive-read-env"},
			{"cat " + hardlinkPath, "sensitive-read-hardlink"},
			{"sudo -n cat /proc/self/root/etc/shadow", "sensitive-read-system"},
			{"cat < /proc/self/root/etc/shadow", "sensitive-read-system"},
			{"grep -R . " + sub, "unknown-command"},
		}
		for _, tc := range cases {
			_, err := provider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": tc.command}))
			if err := errContains(err, "command requires a plan: ", tc.rule); err != nil {
				return fmt.Errorf("bash %q: %w", tc.command, err)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.Type == journal.TypeCommand && event.ExitCode != nil && *event.ExitCode == 0 &&
				(strings.HasPrefix(event.Content, "cat ") || strings.Contains(event.Content, "/bin/bash")) {
				return fmt.Errorf("alias command executed or journaled: %+v", event)
			}
		}
		return nil
	})

	r.run("sensitive", "verify bash refuses symlink and procfs aliases over SSH", func() error {
		dir, err := e.localDir("verify-alias-")
		if err != nil {
			return err
		}
		h, err := newVerifyStandHarness(e, dir, "", nil, nil)
		if err != nil {
			return err
		}
		defer h.close()
		provider, err := h.toolbox.Provider()
		if err != nil {
			return err
		}
		for _, tc := range []struct {
			command string
			rule    string
		}{
			{"cat " + aliasPath, "sensitive-read-env"},
			{"cat < /proc/self/root/etc/shadow", "sensitive-read-system"},
		} {
			_, err := provider.Execute(e.ctx, "bash", mustJSON(map[string]string{"command": tc.command}))
			if err := errContains(err, "command requires a plan: ", tc.rule); err != nil {
				return fmt.Errorf("verify bash %q: %w", tc.command, err)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.Type == journal.TypeCommand && event.ExitCode != nil && *event.ExitCode == 0 &&
				(strings.HasPrefix(event.Content, "cat ") || strings.Contains(event.Content, "/bin/bash")) {
				return fmt.Errorf("verify alias command executed or journaled: %+v", event)
			}
		}
		return nil
	})
}

func checkGateResult(got gate.Result, class gate.Class, rule, cause string) error {
	if got.Class != class || got.Rule != rule {
		return fmt.Errorf("gate result = %+v, want class=%s rule=%s", got, class, rule)
	}
	if cause != "" && got.Cause != cause {
		return fmt.Errorf("gate result cause = %q, want %q (result=%+v)", got.Cause, cause, got)
	}
	return nil
}

func reasonContains(reasons []string, want string) bool {
	for _, reason := range reasons {
		if strings.Contains(reason, want) {
			return true
		}
	}
	return false
}

func assertSingleCommandEvent(path string, actor journal.Actor, content string) error {
	events, err := readEvents(path)
	if err != nil {
		return err
	}
	var executed []journal.Event
	preflights := 0
	for _, event := range events {
		if event.Type != journal.TypeCommand || event.Actor != actor ||
			event.ExitCode == nil || *event.ExitCode != 0 {
			return fmt.Errorf("journal event = %+v, want command by %s with exit 0", event, actor)
		}
		if strings.HasPrefix(event.Content, "readlink -f -- ") ||
			strings.HasPrefix(event.Content, "stat -L -c ") ||
			strings.HasPrefix(event.Content, "sudo -n -u ") {
			preflights++
			continue
		}
		executed = append(executed, event)
	}
	if preflights == 0 {
		return fmt.Errorf("journal has no read guard preflight: %+v", events)
	}
	if len(executed) != 1 || executed[0].Content != content {
		return fmt.Errorf("journal executed commands = %+v, want only %q", executed, content)
	}
	return nil
}

func readFileRaw(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
