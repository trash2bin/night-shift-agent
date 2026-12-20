//go:build wrvstand

// outcomes_test.go: исходы verify на реальном SSH-таргете, scripted-оркестраторе, API и веб-рендере.
package wrvstand_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/trash2bin/agentygo/core"
	corellm "github.com/trash2bin/agentygo/llm"

	"github.com/trash2bin/night-shift-agent/internal/agents/verify"
	"github.com/trash2bin/night-shift-agent/internal/channel/web"
	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
)

func runOutcomesGroup(e *standEnv, r *checkReport) {
	sub, err := e.subdir("outcomes")
	if err != nil {
		r.run("outcomes", "setup remote dir", func() error { return err })
		return
	}

	r.run("outcomes", "verify submit_verdict accepts four outcomes and legacy verdicts", func() error {
		dir, err := e.localDir("verdict-valid-")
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
			name    string
			args    string
			outcome domain.VerdictOutcome
			ok      bool
			remarks string
		}{
			{"legacy passed", `{"ok":true,"checks":[],"remarks":""}`, domain.VerdictOutcomePassed, true, ""},
			{
				"legacy failed",
				`{"ok":false,"checks":[{"name":"c","expected":"a","actual":"b","pass":false}],"remarks":"bad"}`,
				domain.VerdictOutcomeFailed, false, "bad",
			},
			{"explicit passed", `{"ok":true,"outcome":"passed","checks":[],"remarks":""}`, domain.VerdictOutcomePassed, true, ""},
			{"explicit failed", `{"ok":false,"outcome":"failed","checks":[],"remarks":"still down"}`, domain.VerdictOutcomeFailed, false, "still down"},
			{"unachievable", `{"ok":false,"outcome":"unachievable","checks":[],"remarks":"no package exists"}`, domain.VerdictOutcomeUnachievable, false, "no package exists"},
			{"refused", `{"ok":false,"outcome":"refused","checks":[],"remarks":"ops refused to execute"}`, domain.VerdictOutcomeRefused, false, "ops refused to execute"},
		}
		for _, tc := range cases {
			h.toolbox.BeginSession()
			raw, err := provider.Execute(e.ctx, "submit_verdict", json.RawMessage(tc.args))
			if err != nil {
				return fmt.Errorf("%s: %w", tc.name, err)
			}
			var out verify.SubmitVerdictOutput
			if err := json.Unmarshal(raw, &out); err != nil {
				return err
			}
			if !out.Accepted {
				return fmt.Errorf("%s: output = %s", tc.name, raw)
			}
			verdict, ok := h.toolbox.ConsumeVerdict()
			if !ok {
				return fmt.Errorf("%s: verdict was not stored", tc.name)
			}
			if verdict.EffectiveOutcome() != tc.outcome || verdict.Outcome != tc.outcome ||
				verdict.OK != tc.ok || verdict.Remarks != tc.remarks {
				return fmt.Errorf("%s: verdict = %+v", tc.name, verdict)
			}
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		if len(events) != 0 {
			return fmt.Errorf("submit_verdict journaled events: %+v", events)
		}
		return nil
	})

	r.run("outcomes", "verify submit_verdict rejects invalid outcomes and duplicate verdict", func() error {
		dir, err := e.localDir("verdict-invalid-")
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
		invalid := []string{
			`{"ok":false,"outcome":"unachievable","checks":[],"remarks":""}`,
			`{"ok":true,"outcome":"refused","checks":[],"remarks":"x"}`,
			`{"ok":false,"outcome":"passed","checks":[],"remarks":"x"}`,
			`{"ok":true,"outcome":"failed","checks":[],"remarks":""}`,
			`{"ok":false,"outcome":"bogus","checks":[],"remarks":"x"}`,
			`{"ok":true,"outcome":"passed","checks":[{"name":"c","expected":"a","actual":"b","pass":false}],"remarks":""}`,
			`{"ok":false,"checks":[{"name":"c","expected":"a","actual":"a","pass":true}],"remarks":""}`,
		}
		for _, args := range invalid {
			h.toolbox.BeginSession()
			if _, err := provider.Execute(e.ctx, "submit_verdict", json.RawMessage(args)); err == nil {
				return fmt.Errorf("accepted invalid verdict %s", args)
			}
			if _, ok := h.toolbox.Verdict(); ok {
				return fmt.Errorf("invalid verdict %s was stored", args)
			}
		}
		h.toolbox.BeginSession()
		valid := `{"ok":false,"outcome":"refused","checks":[],"remarks":"refused"}`
		if _, err := provider.Execute(e.ctx, "submit_verdict", json.RawMessage(valid)); err != nil {
			return err
		}
		if _, err := provider.Execute(e.ctx, "submit_verdict", json.RawMessage(valid)); err == nil ||
			!strings.Contains(err.Error(), "verdict already submitted") {
			return fmt.Errorf("duplicate verdict err = %v", err)
		}
		return nil
	})

	for _, tc := range []struct {
		outcome domain.VerdictOutcome
		reason  domain.FailureReason
	}{
		{domain.VerdictOutcomeUnachievable, domain.FailureUnachievable},
		{domain.VerdictOutcomeRefused, domain.FailureRefused},
	} {
		runTerminalOutcomeFlow(e, r, sub, tc.outcome, tc.reason)
	}
}

func runTerminalOutcomeFlow(
	e *standEnv,
	r *checkReport,
	sub string,
	outcome domain.VerdictOutcome,
	reason domain.FailureReason,
) {
	name := string(outcome)
	dir, err := e.localDir("orchestrator-" + name + "-")
	if err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" setup", func() error { return err })
		return
	}
	path := filepath.Join(sub, "task-"+name+".txt")
	original := "before " + name + "\n"
	updated := "updated " + name + "\n"
	if err := e.writeFile(path, []byte(original)); err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" setup", func() error { return err })
		return
	}

	start := core.ToolCall{ID: "c1", Name: "start_plan", Arguments: json.RawMessage(`{"title":"update outcome file"}`)}
	add := core.ToolCall{ID: "c2", Name: "add_actions", Arguments: actionsPayload(fileAction(path, updated))}
	finish := core.ToolCall{ID: "c3", Name: "finish_plan", Arguments: json.RawMessage(`{"summary":"update outcome file"}`)}
	execute := core.ToolCall{ID: "c4", Name: "execute_plan_action", Arguments: json.RawMessage(`{"plan_id":"1-1","index":1}`)}
	verdict := core.ToolCall{
		ID: "v1", Name: "submit_verdict",
		Arguments: mustJSON(map[string]any{
			"ok":      false,
			"outcome": name,
			"checks": []any{map[string]any{
				"name": "target state", "expected": "updated", "actual": "blocked", "pass": false,
			}},
			"remarks": "verified facts: " + name,
		}),
	}
	responses := []corellm.Response{
		scriptedCalls(start, add, finish),
		scriptedCalls(execute),
		scriptedText("updated the file"),
		scriptedCalls(verdict),
		scriptedText("verification complete"),
	}
	h, err := newOrchestrationHarness(e, dir, responses...)
	if err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" setup", func() error { return err })
		return
	}
	defer h.close()

	id, err := h.svc.Create(e.ctx, "update file and verify outcome "+name)
	if err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" setup", func() error { return err })
		return
	}
	parked, err := waitTaskState(h.store, id, domain.StateAwaitingApproval, 20*time.Second)
	if err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" parks awaiting approval", func() error { return err })
		return
	}
	if err := waitCoreWaiting(h.core, h.sessions, parked, 20*time.Second); err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" parks awaiting approval", func() error { return err })
		return
	}
	if err := h.svc.Approve(e.ctx, id, "approved in wrv-boundaries stand"); err != nil {
		r.run("outcomes", "orchestrator terminal outcome "+name+" approve", func() error { return err })
		return
	}
	task, waitErr := waitTaskState(h.store, id, domain.StateFailed, 30*time.Second)

	r.run("outcomes", "orchestrator terminal outcome "+name+" fails with reason "+string(reason)+" over SSH", func() error {
		if waitErr != nil {
			return waitErr
		}
		if task.State != domain.StateFailed || task.Failed != reason ||
			task.Message != "Failed: "+string(reason) {
			return fmt.Errorf("task state=%s failed=%s message=%q", task.State, task.Failed, task.Message)
		}
		if task.Verdict == nil || task.Verdict.EffectiveOutcome() != outcome || task.Verdict.OK ||
			len(task.VerdictHistory) != 1 || task.VerdictHistory[0].EffectiveOutcome() != outcome {
			return fmt.Errorf("verdict=%+v history=%+v", task.Verdict, task.VerdictHistory)
		}
		got, err := e.readFile(path)
		if err != nil {
			return err
		}
		if got != updated {
			return fmt.Errorf("target file = %q, want %q", got, updated)
		}
		return nil
	})

	r.run("outcomes", "orchestrator terminal outcome "+name+" journals verify/result without ops resume", func() error {
		if waitErr != nil {
			return waitErr
		}
		events, err := readEvents(h.journalPath)
		if err != nil {
			return err
		}
		sawVerify, sawResult := false, false
		for _, event := range events {
			if event.Type == journal.TypeVerify && strings.Contains(event.Content, `"outcome":"`+name+`"`) {
				sawVerify = true
			}
			if event.Type == journal.TypeResult &&
				event.Content == `{"state":"failed","reason":"`+string(reason)+`"}` {
				sawResult = true
			}
		}
		if !sawVerify || !sawResult {
			return fmt.Errorf("journal missing verify/result events: %+v", events)
		}
		if got := len(h.llm.Requests); got != len(responses) {
			return fmt.Errorf("scripted LLM requests = %d, want %d (ops resumed after terminal outcome)", got, len(responses))
		}
		return nil
	})

	r.run("outcomes", "orchestrator terminal outcome "+name+" persisted API and web render", func() error {
		if waitErr != nil {
			return waitErr
		}
		view, err := h.svc.Get(e.ctx, id)
		if err != nil {
			return err
		}
		if view.State != string(domain.StateFailed) || view.Failed != string(reason) ||
			view.Verdict == nil || view.Verdict.Outcome != outcome || len(view.VerdictHistory) != 1 {
			return fmt.Errorf("api view = %+v", view)
		}
		persistedTask, err := h.store.Get(id)
		if err != nil {
			return err
		}
		if persistedTask.State != domain.StateFailed || persistedTask.Failed != reason ||
			persistedTask.Verdict == nil || persistedTask.Verdict.Outcome != outcome {
			return fmt.Errorf("persisted task = %+v", persistedTask)
		}
		rawTask, err := os.ReadFile(filepath.Join(dir, "tasks", string(id)+".json"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(rawTask), `"outcome": "`+name+`"`) ||
			!strings.Contains(string(rawTask), `"failed": "`+string(reason)+`"`) {
			return fmt.Errorf("persisted task JSON missing outcome/failed: %s", rawTask)
		}

		server := httptest.NewServer(web.NewHandler(h.svc, nil))
		defer server.Close()
		cardURL := server.URL + "/ui/tasks/" + string(id)
		cardBody, err := httpGetBody(cardURL)
		if err != nil {
			return err
		}
		if !strings.Contains(cardBody, `data-outcome="`+name+`"`) ||
			!strings.Contains(cardBody, "Failed: "+string(reason)) {
			return fmt.Errorf("web card missing outcome marker for %s", name)
		}
		listBody, err := httpGetBody(server.URL + "/")
		if err != nil {
			return err
		}
		if !strings.Contains(listBody, `data-outcome="`+name+`"`) {
			return fmt.Errorf("web list missing outcome marker for %s", name)
		}
		return nil
	})
}

func httpGetBody(url string) (string, error) {
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}
