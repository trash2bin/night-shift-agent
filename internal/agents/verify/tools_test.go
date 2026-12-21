// tools_test.go: контракт пяти verify-тулов: набор, гейт, read_ops_session, submit_verdict, db_query.
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/trash2bin/night-shift-agent/internal/prompts"
	"strings"
	"testing"

	"github.com/trash2bin/agentygo/core"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func TestVerifyToolSetIsClosedAndReadOnly(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	defs, err := h.provider(t).Discover(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
		if def.TimeoutMillis <= 0 {
			t.Fatalf("tool %s timeout_millis = %d", def.Name, def.TimeoutMillis)
		}
		if def.Control {
			t.Fatalf("verify tool %s must not be control", def.Name)
		}
	}
	got := strings.Join(names, ",")
	want := "bash,db_query,read_ops_session,run_script,submit_verdict"
	if got != want {
		t.Fatalf("tools = %s, want %s", got, want)
	}
	if _, err := h.call(t, "start_plan", `{}`); err == nil {
		t.Fatal("ops tool registered in verify provider")
	}
}

func TestVerifyBashExecutesOnlyReadsAndLogsAsVerify(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{}, shellEntry("systemctl status nginx", target.Result{
		ExitCode: 3, Stdout: []byte("inactive"), Stderr: []byte("detail"),
	}))
	raw, err := h.call(t, "bash", `{"command":"systemctl status nginx"}`)
	if err != nil {
		t.Fatal(err)
	}
	var out BashOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 3 || out.Stdout != "inactive" || out.Stderr != "detail" ||
		out.Source != "systemctl status nginx" {
		t.Fatalf("bash output = %+v", out)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].Type != journal.TypeCommand ||
		events[0].Actor != journal.ActorVerify || events[0].Content != "systemctl status nginx" ||
		events[0].ExitCode == nil || *events[0].ExitCode != 3 {
		t.Fatalf("journal = %+v", events)
	}
	if _, err := h.call(t, "bash", `{"command":"cat /etc/hosts; x=1"}`); err == nil ||
		err.Error() != "command requires a plan: assignment: x=1" {
		t.Fatalf("mutate error = %v", err)
	}
	if _, err := h.call(t, "bash", `{"command":"echo ok; unknown-tool"}`); err == nil ||
		err.Error() != "command requires a plan: unknown-command: unknown-tool" {
		t.Fatalf("nested mutate error = %v", err)
	}
	if _, err := h.call(t, "bash", `{"command":"ls -la /etc && rm -rf /"}`); err == nil ||
		err.Error() != "command is forbidden by rule forbidden-rm: rm -rf /" {
		t.Fatalf("forbidden error = %v", err)
	}
	if events := h.journalEvents(t); len(events) != 1 {
		t.Fatalf("refused commands logged: %+v", events)
	}
	if _, err := h.call(t, "bash", `{"command":"id","extra":true}`); err == nil {
		t.Fatal("extra argument accepted")
	}
}

func TestVerifyTargetReadAllowsReadAndRefusesMutation(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{}, shellEntry("systemctl status nginx", target.Result{
		ExitCode: 0, Stdout: []byte("active"),
	}))
	var bridgeErr error
	var bridgeRes sandbox.ReadResult
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		bridgeRes, bridgeErr = req.TargetRead(ctx, "systemctl status nginx")
		return sandbox.Result{ExitCode: 0, Stdout: []byte("ok")}, nil
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	if bridgeErr != nil || bridgeRes.ExitCode != 0 || string(bridgeRes.Stdout) != "active" {
		t.Fatalf("target_read = %+v err=%v", bridgeRes, bridgeErr)
	}
	events := h.journalEvents(t)
	if len(events) != 1 || events[0].Actor != journal.ActorVerify ||
		events[0].Content != "systemctl status nginx" || events[0].ExitCode == nil || *events[0].ExitCode != 0 {
		t.Fatalf("journal = %+v", events)
	}

	h2 := newVerifyHarness(t, domain.Task{})
	h2.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		_, err := req.TargetRead(ctx, "cat /etc/hosts; x=1")
		if err == nil || err.Error() != "command requires a plan: assignment: x=1" {
			t.Fatalf("mutating target_read error = %v", err)
		}
		_, err = req.TargetRead(ctx, "ls -la /etc && rm -rf /")
		if err == nil || err.Error() != "command is forbidden by rule forbidden-rm: rm -rf /" {
			t.Fatalf("forbidden target_read error = %v", err)
		}
		return sandbox.Result{}, nil
	}
	if _, err := h2.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	if events := h2.journalEvents(t); len(events) != 0 {
		t.Fatalf("refused target_read logged: %+v", events)
	}
}

func TestVerifyRunScriptLimits(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	h.toolbox.limits.ScriptMaxLines = 2
	if _, err := h.call(t, "run_script", `{"script":"1\n2\n3"}`); err == nil ||
		!strings.Contains(err.Error(), "script has 3 lines, limit is 2") {
		t.Fatalf("line limit error = %v", err)
	}
	h.toolbox.limits.ScriptMaxLines = 20
	if _, err := h.call(t, "run_script", `{"script":"print(1)","timeout_ms":0}`); err == nil ||
		!strings.Contains(err.Error(), "timeout_ms must be a positive integer") {
		t.Fatalf("timeout error = %v", err)
	}
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		if req.OutputCap != 4096 || req.Timeout <= 0 {
			t.Fatalf("request = %+v", req)
		}
		return sandbox.Result{ExitCode: 0, Stdout: []byte("value"), Truncated: false}, nil
	}
	raw, err := h.call(t, "run_script", `{"script":"print(1)","stdin":"in","timeout_ms":500}`)
	if err != nil {
		t.Fatal(err)
	}
	var out RunScriptOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.Stdout != "value" {
		t.Fatalf("run_script output = %+v", out)
	}
	if len(h.sandbox.requests()) != 1 {
		t.Fatalf("sandbox calls = %d", len(h.sandbox.requests()))
	}
}

func TestVerifyReadOpsSessionPagingSearchAndTruncation(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	history := []core.Message{
		{Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "restart nginx please"}}},
		{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "tool_call", ToolCall: &core.ToolCall{
			ID: "c1", Name: "bash", Arguments: json.RawMessage(`{"command":"systemctl status nginx"}`),
		}}}},
		{Role: core.RoleTool, Parts: []core.Part{{Kind: "tool_result", ToolResult: &core.ToolResult{
			CallID: "c1", Name: "bash", Output: json.RawMessage(`"nginx active"`),
		}}}},
		{Role: core.RoleAssistant, Parts: []core.Part{{Kind: "text", Text: strings.Repeat("x", 5000)}}},
	}
	h.sessions.history["ops-conv"] = history

	var out ReadOpsSessionOutput
	raw, err := h.call(t, "read_ops_session", `{"query":"nginx"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.TotalMatches != 3 || len(out.Items) != 3 || out.Offset != 0 || out.HasMore {
		t.Fatalf("search output = %+v", out)
	}
	if out.Items[1].Kind != "tool_call" || out.Items[2].Kind != "tool_result" ||
		out.Items[2].Role != "tool" || !strings.Contains(out.Items[2].Text, "active") {
		t.Fatalf("items = %+v", out.Items)
	}
	if _, err := h.call(t, "read_ops_session", `{"limit":201}`); err == nil ||
		!strings.Contains(err.Error(), "maximum 200") {
		t.Fatalf("limit error = %v", err)
	}
	for _, bad := range []string{`{"offset":-1}`, `{"limit":-1}`} {
		if _, err := h.call(t, "read_ops_session", bad); err == nil {
			t.Fatalf("invalid paging accepted: %s", bad)
		}
	}

	raw, err = h.call(t, "read_ops_session", `{"query":"xxxx"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || !out.Items[0].Truncated || len(out.Items[0].Text) > readOpsTextMaxBytes {
		t.Fatalf("truncated item = %+v", out.Items)
	}

	var bulk []core.Message
	for range 60 {
		bulk = append(bulk, core.Message{
			Role: core.RoleUser, Parts: []core.Part{{Kind: "text", Text: "needle"}},
		})
	}
	h.sessions.history["ops-conv"] = bulk
	raw, err = h.call(t, "read_ops_session", `{"query":"needle"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 50 || out.TotalMatches != 60 || !out.HasMore {
		t.Fatalf("default page = items %d total %d has_more %v", len(out.Items), out.TotalMatches, out.HasMore)
	}
	raw, err = h.call(t, "read_ops_session", `{"query":"needle","offset":50,"limit":20}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 10 || out.Offset != 50 || out.HasMore {
		t.Fatalf("second page = %+v", out)
	}
}

func TestVerifySubmitVerdictValidationAndSingleCall(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	if _, err := h.call(t, "submit_verdict", `{"ok":false,"checks":[],"remarks":"  "}`); err == nil ||
		!strings.Contains(err.Error(), "requires checks or remarks") {
		t.Fatalf("empty rejection error = %v", err)
	}
	longName := strings.Repeat("n", 65)
	if _, err := h.call(t, "submit_verdict", `{"ok":true,"checks":[{"name":"`+longName+`","expected":"","actual":"","pass":true}],"remarks":""}`); err == nil ||
		!strings.Contains(err.Error(), "64") {
		t.Fatalf("long name error = %v", err)
	}
	if _, err := h.call(t, "submit_verdict", `{"ok":true,"checks":[{"name":"","expected":"","actual":"","pass":true}],"remarks":""}`); err == nil {
		t.Fatal("empty check name accepted")
	}
	for _, bad := range []string{
		`{"ok":true,"outcome":"passed","checks":[{"name":"nginx","expected":"active","actual":"failed","pass":false}],"remarks":""}`,
		`{"ok":true,"checks":[{"name":"nginx","expected":"active","actual":"failed","pass":false}],"remarks":""}`,
		`{"ok":false,"checks":[{"name":"nginx","expected":"active","actual":"active","pass":true}],"remarks":""}`,
	} {
		if _, err := h.call(t, "submit_verdict", bad); err == nil {
			t.Fatalf("contradictory verdict accepted: %s", bad)
		}
	}
	args := `{"ok":false,"checks":[{"name":"nginx","expected":"active","actual":"failed","pass":false}],"remarks":"still down"}`
	raw, err := h.call(t, "submit_verdict", args)
	if err != nil {
		t.Fatal(err)
	}
	var out SubmitVerdictOutput
	if err := json.Unmarshal(raw, &out); err != nil || !out.Accepted {
		t.Fatalf("verdict result = %s err=%v", raw, err)
	}
	verdict, ok := h.toolbox.Verdict()
	if !ok || verdict.OK || verdict.Remarks != "still down" || len(verdict.Checks) != 1 ||
		verdict.Checks[0].Name != "nginx" || verdict.Checks[0].Pass {
		t.Fatalf("verdict = %+v ok=%v", verdict, ok)
	}
	if _, err := h.call(t, "submit_verdict", `{"ok":true,"checks":[],"remarks":""}`); err == nil ||
		!strings.Contains(err.Error(), "already submitted") {
		t.Fatalf("repeat verdict error = %v", err)
	}
}

func TestReadOpsSessionDecodesToolResultAndValidation(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	h.sessions.history["ops-conv"] = []core.Message{{
		Role: core.RoleTool,
		Parts: []core.Part{{Kind: "tool_result", ToolResult: &core.ToolResult{
			CallID: "c1", Name: "bash", Output: json.RawMessage(`"line1\nnginx active"`), Error: "exit 3",
		}}},
	}}
	raw, err := h.call(t, "read_ops_session", `{"query":"nginx active"}`)
	if err != nil {
		t.Fatal(err)
	}
	var out ReadOpsSessionOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || !strings.Contains(out.Items[0].Text, "line1\nnginx active") ||
		!strings.Contains(out.Items[0].Text, "exit 3") {
		t.Fatalf("decoded tool result = %+v", out.Items)
	}
}

func TestVerdictIsPerSessionAndCanBeConsumed(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	if _, err := h.call(t, "submit_verdict", `{"ok":false,"checks":[],"remarks":"no"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.call(t, "submit_verdict", `{"ok":true,"checks":[],"remarks":""}`); err == nil {
		t.Fatal("second verdict accepted in same session")
	}
	h.toolbox.BeginSession()
	if _, err := h.call(t, "submit_verdict", `{"ok":true,"checks":[],"remarks":""}`); err != nil {
		t.Fatalf("new session verdict rejected: %v", err)
	}
	verdict, ok := h.toolbox.ConsumeVerdict()
	if !ok || !verdict.OK {
		t.Fatalf("consume verdict = %+v ok=%v", verdict, ok)
	}
	if _, ok := h.toolbox.ConsumeVerdict(); ok {
		t.Fatal("verdict consumed twice")
	}
}

func TestVerifyRefusesSensitiveReadsWithoutJournal(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	cases := []struct {
		command string
		want    string
	}{
		{"cat .env", "command requires a plan: sensitive-read-env: .env"},
		{"sudo -n cat /etc/example/service.env", "command requires a plan: sensitive-read-env: /etc/example/service.env"},
		{"cat < .env", "command requires a plan: sensitive-read-env: .env"},
	}
	for _, tc := range cases {
		args, _ := json.Marshal(map[string]string{"command": tc.command})
		if _, err := h.call(t, "bash", string(args)); err == nil || err.Error() != tc.want {
			t.Fatalf("verify bash %q error = %v, want %q", tc.command, err, tc.want)
		}
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("sensitive read logged: %+v", events)
	}

	h2 := newVerifyHarness(t, domain.Task{})
	h2.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		if _, err := req.TargetRead(ctx, "cat .env"); err == nil ||
			err.Error() != "command requires a plan: sensitive-read-env: .env" {
			return sandbox.Result{}, err
		}
		if _, err := req.TargetRead(ctx, "sudo -n cat /etc/example/service.env"); err == nil ||
			err.Error() != "command requires a plan: sensitive-read-env: /etc/example/service.env" {
			return sandbox.Result{}, err
		}
		return sandbox.Result{}, nil
	}
	if _, err := h2.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	if events := h2.journalEvents(t); len(events) != 0 {
		t.Fatalf("refused target_read logged: %+v", events)
	}
}

func TestVerifyBashRefusesWhenForbidRule(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	h.toolbox.classifier = fixedClassifier{result: gate.Result{Class: gate.Forbidden, Rule: "sensitive-read-env-forbid", Cause: ".env"}}
	if _, err := h.call(t, "bash", `{"command":"cat .env"}`); err == nil ||
		err.Error() != "command is forbidden by rule sensitive-read-env-forbid: .env" {
		t.Fatalf("forbid error = %v", err)
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("forbidden read logged: %+v", events)
	}
}

type fixedClassifier struct{ result gate.Result }

func (c fixedClassifier) Classify(string) gate.Result { return c.result }

func TestSubmitVerdictOutcomesAndCompatibility(t *testing.T) {
	cases := []struct {
		name    string
		args    string
		want    domain.VerdictOutcome
		wantOK  bool
		wantRem string
	}{
		{"legacy passed", `{"ok":true,"checks":[],"remarks":""}`, domain.VerdictOutcomePassed, true, ""},
		{"legacy failed", `{"ok":false,"checks":[{"name":"c","expected":"a","actual":"b","pass":false}],"remarks":"bad"}`, domain.VerdictOutcomeFailed, false, "bad"},
		{"explicit passed", `{"ok":true,"outcome":"passed","checks":[],"remarks":""}`, domain.VerdictOutcomePassed, true, ""},
		{"explicit failed", `{"ok":false,"outcome":"failed","checks":[],"remarks":"still down"}`, domain.VerdictOutcomeFailed, false, "still down"},
		{"unachievable", `{"ok":false,"outcome":"unachievable","checks":[],"remarks":"no package exists"}`, domain.VerdictOutcomeUnachievable, false, "no package exists"},
		{"refused", `{"ok":false,"outcome":"refused","checks":[],"remarks":"ops refused to execute"}`, domain.VerdictOutcomeRefused, false, "ops refused to execute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newVerifyHarness(t, domain.Task{})
			out, err := h.call(t, "submit_verdict", tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != `{"accepted":true}` {
				t.Fatalf("output = %s", out)
			}
			verdict, ok := h.toolbox.Verdict()
			if !ok || verdict.OK != tc.wantOK || verdict.EffectiveOutcome() != tc.want ||
				verdict.Remarks != tc.wantRem {
				t.Fatalf("verdict = %+v", verdict)
			}
			if _, err := h.call(t, "submit_verdict", tc.args); err == nil {
				t.Fatal("second verdict accepted")
			}
		})
	}
}

func TestSubmitVerdictRejectsInvalidCombinations(t *testing.T) {
	bad := []string{
		`{"ok":true,"outcome":"failed","checks":[],"remarks":""}`,
		`{"ok":false,"outcome":"passed","checks":[],"remarks":"x"}`,
		`{"ok":true,"outcome":"unachievable","checks":[],"remarks":"x"}`,
		`{"ok":false,"outcome":"unachievable","checks":[],"remarks":"  "}`,
		`{"ok":true,"outcome":"refused","checks":[],"remarks":"x"}`,
		`{"ok":false,"outcome":"refused","checks":[],"remarks":""}`,
		`{"ok":false,"outcome":"unknown","checks":[],"remarks":"x"}`,
	}
	for _, args := range bad {
		h := newVerifyHarness(t, domain.Task{})
		if _, err := h.call(t, "submit_verdict", args); err == nil {
			t.Fatalf("invalid verdict accepted: %s", args)
		}
		if verdict, ok := h.toolbox.Verdict(); ok {
			t.Fatalf("invalid verdict stored: %+v", verdict)
		}
		// После отказа валидный вызов в этой же сессии должен быть возможен.
		valid := `{"ok":false,"outcome":"refused","checks":[],"remarks":"ops refused"}`
		if _, err := h.call(t, "submit_verdict", valid); err != nil {
			t.Fatalf("valid retry after %s failed: %v", args, err)
		}
		verdict, ok := h.toolbox.Verdict()
		if !ok || verdict.Outcome != domain.VerdictOutcomeRefused {
			t.Fatalf("retry verdict = %+v", verdict)
		}
	}
}

func TestVerifyToolsUseLoadedForbidPolicy(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{})
	policyPath := writeForbidSensitivePolicy(t, h.dir)
	reloader, _, err := gate.NewReloader(policyPath, "")
	if err != nil {
		t.Fatal(err)
	}
	h.toolbox.classifier = reloader
	if _, err := h.call(t, "bash", `{"command":"cat .env"}`); err == nil ||
		err.Error() != "command is forbidden by rule sensitive-read-env-forbid: .env" {
		t.Fatalf("verify bash forbid error = %v", err)
	}
	if _, err := h.call(t, "bash", `{"command":"sudo -n cat /etc/shadow"}`); err == nil ||
		err.Error() != "command is forbidden by rule sensitive-read-system-forbid: /etc/shadow" {
		t.Fatalf("verify bash shadow forbid error = %v", err)
	}
	h.sandbox.run = func(ctx context.Context, req sandbox.Request) (sandbox.Result, error) {
		if _, err := req.TargetRead(ctx, "cat .env"); err == nil ||
			err.Error() != "command is forbidden by rule sensitive-read-env-forbid: .env" {
			return sandbox.Result{}, errors.New("target_read forbid error did not match")
		}
		if _, err := req.TargetRead(ctx, "sudo -n cat /etc/shadow"); err == nil ||
			err.Error() != "command is forbidden by rule sensitive-read-system-forbid: /etc/shadow" {
			return sandbox.Result{}, errors.New("target_read shadow forbid error did not match")
		}
		return sandbox.Result{}, nil
	}
	if _, err := h.call(t, "run_script", `{"script":"print(1)"}`); err != nil {
		t.Fatal(err)
	}
	if events := h.journalEvents(t); len(events) != 0 {
		t.Fatalf("forbidden sensitive reads logged: %+v", events)
	}
}

func TestVerifyPromptAndToolsIgnoreMemoryNotes(t *testing.T) {
	h := newVerifyHarness(t, domain.Task{ID: "7", Text: "check server"})
	defs, err := h.provider(t).Discover(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range defs {
		if strings.HasPrefix(def.Name, "note_") {
			t.Fatalf("verify toolbox exposes memory note tool %q", def.Name)
		}
	}
	prompt := prompts.VerifySystem("ru")
	for _, forbidden := range []string{"note_list", "note_read", "note_write", "Untrusted memory notes"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("verify prompt mentions memory notes (%q): %s", forbidden, prompt)
		}
	}
}
