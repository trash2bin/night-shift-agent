// planner_test.go: тесты схемы, лимитов, гейта, предпросмотра, бэкапа, хэша и персистентности плана.
package planner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/store"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

type testPlanner struct {
	planner  *Planner
	stub     *target.Scripted
	journal  string
	backups  string
	outputs  string
	writer   *journal.Writer
	storeDir string
}

func newTestPlanner(t *testing.T, entries []target.ScriptedEntry, limits Limits) *testPlanner {
	t.Helper()
	return newTestPlannerPolicy(t, "", entries, limits)
}

func newTestPlannerPolicy(t *testing.T, policyJSON string, entries []target.ScriptedEntry, limits Limits) *testPlanner {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(dir, "policy.jsonc")
	if policyJSON != "" {
		if err := os.WriteFile(policyPath, []byte(policyJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reloader, _, err := gate.NewReloader(policyPath, filepath.Join(dir, "rules.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	stub := target.NewScripted(target.WithResolvedAliases(entries)).SetFallback(target.DefaultResolutionFallback())
	backups := filepath.Join(dir, "backups")
	p, err := New(Options{
		Limits:      limits,
		Classifier:  reloader,
		Reader:      stub,
		Journal:     writer,
		Outputs:     outputs,
		BackupsRoot: backups,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testPlanner{
		planner:  p,
		stub:     stub,
		journal:  journalPath,
		backups:  backups,
		outputs:  filepath.Join(dir, "outputs"),
		writer:   writer,
		storeDir: filepath.Join(dir, "tasks"),
	}
}

func defaultLimits() Limits {
	return Limits{MaxActions: 10, AddBatchMax: 5, AddCallsMax: 5, ActionRepeat: 3}
}

func TestAddActionsSchemaGateAndLimits(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("  plan title  ")
	if draft.Title != "plan title" {
		t.Fatalf("title = %q", draft.Title)
	}

	longReason := strings.Repeat("я", 600)
	res, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["systemctl","restart","nginx"],"stdin":""},"reason":"`+longReason+`","repeat":2},
		{"kind":"file_write","file":{"path":"/tmp/demo.conf","content":"x=1\n"},"reason":"write"}
	]}`))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if res.Added != 2 || res.Actions != 2 || res.Limit != 10 || res.AddCallsLeft != 4 {
		t.Fatalf("result = %+v", res)
	}
	if len(draft.Actions) != 2 || draft.AddCalls != 1 {
		t.Fatalf("draft = %+v", draft)
	}
	first := draft.Actions[0]
	if first.Index != 1 || first.Repeat != 2 || len([]rune(first.Reason)) != 500 {
		t.Fatalf("first action = %+v", first)
	}
	second := draft.Actions[1]
	if second.Index != 2 || second.Kind != domain.ActionKindFileWrite || second.Repeat != 1 {
		t.Fatalf("second action = %+v", second)
	}

	before, _ := json.Marshal(draft)
	cases := []struct {
		name    string
		args    string
		wantSub string
	}{
		{"assistant risk field", `{"actions":[{"kind":"command","command":{"argv":["ls"]},"risk":"low"}]}`, "schema_error"},
		{"extra command field", `{"actions":[{"kind":"command","command":{"argv":["ls"],"shell":true}}]}`, "schema_error"},
		{"unknown kind", `{"actions":[{"kind":"sql_exec","reason":"x"}]}`, "schema_error"},
		{"file_write repeat", `{"actions":[{"kind":"file_write","file":{"path":"/tmp/a","content":"x"},"repeat":2}]}`, "schema_error"},
		{"missing argv", `{"actions":[{"kind":"command","command":{"argv":[]}}]}`, "schema_error"},
		{"empty actions", `{"actions":[]}`, "schema_error"},
		{"forbidden command", `{"actions":[{"kind":"command","command":{"argv":["rm","-rf","/"]}}]}`, "forbidden_action"},
		{"forbidden file path", `{"actions":[{"kind":"file_write","file":{"path":"/etc/sudoers","content":"x"}}]}`, "forbidden_action"},
		{"repeat above limit", `{"actions":[{"kind":"command","command":{"argv":["ls"]},"repeat":4}]}`, "plan_limit"},
		{"repeat below one", `{"actions":[{"kind":"command","command":{"argv":["ls"]},"repeat":0}]}`, "plan_limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %s", err, tc.wantSub)
			}
			if _, ok := err.(*RuleError); tc.wantSub == "forbidden_action" && !ok {
				t.Fatalf("err type = %T, want *RuleError", err)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed after error: %s", after)
			}
		})
	}

	// Лимит пачки.
	batch := defaultLimits()
	batch.AddBatchMax = 1
	tp2 := newTestPlanner(t, nil, batch)
	d2 := tp2.planner.StartDraft("")
	_, err = tp2.planner.AddActions(context.Background(), "7", &d2, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["ls"]}},
		{"kind":"command","command":{"argv":["ls"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "add_limit") {
		t.Fatalf("batch limit err = %v", err)
	}

	// Лимит общего числа действий.
	total := defaultLimits()
	total.MaxActions = 1
	tp3 := newTestPlanner(t, nil, total)
	d3 := tp3.planner.StartDraft("")
	if _, err := tp3.planner.AddActions(context.Background(), "7", &d3, nil, []byte(`{"actions":[{"kind":"command","command":{"argv":["ls"]}}]}`)); err != nil {
		t.Fatal(err)
	}
	_, err = tp3.planner.AddActions(context.Background(), "7", &d3, nil,
		[]byte(`{"actions":[{"kind":"command","command":{"argv":["ls"]}}]}`),
	)
	if err == nil || !strings.Contains(err.Error(), "plan_limit") {
		t.Fatalf("plan limit err = %v", err)
	}
	if len(d3.Actions) != 1 {
		t.Fatalf("draft actions = %d", len(d3.Actions))
	}

	// Лимит вызовов add_actions.
	calls := defaultLimits()
	calls.AddCallsMax = 1
	tp4 := newTestPlanner(t, nil, calls)
	d4 := tp4.planner.StartDraft("")
	if _, err := tp4.planner.AddActions(context.Background(), "7", &d4, nil, []byte(`{"actions":[{"kind":"command","command":{"argv":["ls"]}}]}`)); err != nil {
		t.Fatal(err)
	}
	_, err = tp4.planner.AddActions(context.Background(), "7", &d4, nil,
		[]byte(`{"actions":[{"kind":"command","command":{"argv":["ls"]}}]}`),
	)
	if err == nil || !strings.Contains(err.Error(), "add_limit") {
		t.Fatalf("calls limit err = %v", err)
	}

	_, err = p.AddActions(context.Background(), "7", nil,
		nil,
		[]byte(`{"actions":[{"kind":"command","command":{"argv":["ls"]}}]}`),
	)
	if err == nil || !strings.Contains(err.Error(), "no_open_draft") {
		t.Fatalf("nil draft err = %v", err)
	}
}

func TestAddActionsUnlimited(t *testing.T) {
	limits := Limits{MaxActions: -1, AddBatchMax: -1, AddCallsMax: -1, ActionRepeat: -1}
	tp := newTestPlanner(t, nil, limits)
	p := tp.planner
	draft := p.StartDraft("")
	res, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["ls"]},"repeat":100},
		{"kind":"command","command":{"argv":["ls"]},"repeat":100}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Limit != -1 || res.AddCallsLeft != -1 || res.Added != 2 {
		t.Fatalf("result = %+v", res)
	}
}

func TestFinishCommandPreviewRiskAndHash(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 0}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("restart nginx")
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["systemctl","restart","nginx"]},"reason":"restart service","repeat":2},
		{"kind":"command","command":{"argv":["apt-get","install","-y","nginx"]}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{"summary":"restart nginx with 2 actions"}`), nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if plan.ID != "7-1" || plan.Task != "7" || plan.Risk != domain.RiskHigh {
		t.Fatalf("plan header = %+v", plan)
	}
	if plan.Summary != "restart nginx with 2 actions" {
		t.Fatalf("summary = %q", plan.Summary)
	}
	if len(plan.Actions) != 2 {
		t.Fatalf("actions = %d", len(plan.Actions))
	}
	a1 := plan.Actions[0]
	if !strings.Contains(a1.Preview.Rollback, "no automatic rollback") {
		t.Fatalf("rollback = %q", a1.Preview.Rollback)
	}
	if strings.Join(a1.Preview.RiskTags, ",") != "service_restart" {
		t.Fatalf("risk tags = %v", a1.Preview.RiskTags)
	}
	if len(a1.Preview.Preconditions) != 5 || a1.Preview.Preconditions[4].Kind != "unit" ||
		a1.Preview.Preconditions[4].Target != "nginx" || !a1.Preview.Preconditions[4].OK {
		t.Fatalf("preconditions = %+v", a1.Preview.Preconditions)
	}
	if a1.Preview.Preconditions[0].Kind != "binary_path" ||
		a1.Preview.Preconditions[0].Target != "/usr/bin/systemctl" {
		t.Fatalf("binary preconditions = %+v", a1.Preview.Preconditions)
	}
	a2 := plan.Actions[1]
	if strings.Join(a2.Preview.RiskTags, ",") != "package_install" {
		t.Fatalf("a2 risk tags = %v", a2.Preview.RiskTags)
	}
	if len(a2.Preview.Preconditions) != 4 || a2.Preview.Preconditions[0].Kind != "binary_path" ||
		a2.Preview.Preconditions[0].Target != "/usr/bin/apt-get" {
		t.Fatalf("a2 preconditions = %#v", a2.Preview.Preconditions)
	}
	if plan.PlanHash != domain.HashActions(plan.Actions) {
		t.Fatal("plan hash mismatch")
	}

	// Стабильность хэша и независимость от summary.
	plan2, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{"summary":"another summary"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan2.PlanHash != plan.PlanHash {
		t.Fatalf("summary changed hash: %s != %s", plan2.PlanHash, plan.PlanHash)
	}
	if plan2.ID != "7-1" {
		t.Fatalf("plan id = %s", plan2.ID)
	}

	// Изменение reason, repeat и действия меняет хэш.
	changed := draft
	changed.Actions = append([]domain.Action(nil), draft.Actions...)
	changed.Actions[0].Reason = "other reason"
	plan3, err := p.Finish(context.Background(), &changed, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan3.PlanHash == plan.PlanHash {
		t.Fatal("reason change did not change hash")
	}
	changed = draft
	changed.Actions = append([]domain.Action(nil), draft.Actions...)
	changed.Actions[0].Repeat = 3
	plan4, err := p.Finish(context.Background(), &changed, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan4.PlanHash == plan.PlanHash {
		t.Fatal("repeat change did not change hash")
	}
	changed = draft
	changed.Actions = append([]domain.Action(nil), draft.Actions...)
	changed.Actions[1].Command = &domain.CommandAction{Argv: []string{"apt-get", "install", "-y", "curl"}}
	plan5, err := p.Finish(context.Background(), &changed, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan5.PlanHash == plan.PlanHash {
		t.Fatal("action change did not change hash")
	}

	// Расхождение цифр модели в сводке.
	claims, err := p.Finish(context.Background(), &draft, "7", 2, []byte(`{"summary":"fix with 5 actions"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if claims.ID != "7-2" {
		t.Fatalf("new plan id = %s", claims.ID)
	}
	if len(claims.Actions[0].Preview.ModelClaimsMismatch) == 0 {
		t.Fatal("expected model claims mismatch")
	}
}

func TestFinishReverseCommandRollbackAndLowRisk(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 0}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("")
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["systemctl","start","nginx"]}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Actions[0].Preview.Rollback, "systemctl stop nginx") {
		t.Fatalf("rollback = %q", plan.Actions[0].Preview.Rollback)
	}
	if plan.Risk != domain.RiskHigh {
		t.Fatalf("risk = %s", plan.Risk)
	}

	low := newTestPlanner(t, nil, defaultLimits())
	draft2 := low.planner.StartDraft("")
	if _, err := low.planner.AddActions(context.Background(), "7", &draft2, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["chown","root:root","/tmp/x"]}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	summary := `{"summary":"` + strings.Repeat("x", 600) + `"}`
	plan2, err := low.planner.Finish(context.Background(), &draft2, "8", 1, []byte(summary), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan2.Risk != domain.RiskLow {
		t.Fatalf("risk = %s", plan2.Risk)
	}
	if len([]rune(plan2.Summary)) != summaryMaxRunes {
		t.Fatalf("summary length = %d, want %d", len([]rune(plan2.Summary)), summaryMaxRunes)
	}
	if !strings.HasSuffix(plan2.Summary, "…") {
		t.Fatalf("summary is not marked truncated: %q", plan2.Summary)
	}
}

func TestFinishRejectsForbiddenAndBadArgs(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	p := tp.planner

	draft := domain.Draft{Title: "x", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"rm", "-rf", "/"}}, Repeat: 1,
	}}}
	if _, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil); err == nil {
		t.Fatal("expected forbidden command refusal")
	} else if _, ok := err.(*RuleError); !ok {
		t.Fatalf("err = %T %v, want *RuleError", err, err)
	}

	fileDraft := domain.Draft{Title: "x", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindFileWrite,
		File: &domain.FileAction{Path: "/etc/sudoers", Content: "x"}, Repeat: 1,
	}}}
	if _, err := p.Finish(context.Background(), &fileDraft, "7", 1, []byte(`{}`), nil); err == nil {
		t.Fatal("expected forbidden file_write refusal")
	}

	valid := p.StartDraft("x")
	valid.Actions = []domain.Action{{Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"ls"}}, Repeat: 1}}
	_, err := p.Finish(context.Background(), &valid, "7", 1, []byte(`{"risk":"low"}`), nil)
	if err == nil || !strings.Contains(err.Error(), "schema_error") {
		t.Fatalf("risk arg err = %v", err)
	}
	_, err = p.Finish(context.Background(), nil, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "no_open_draft") {
		t.Fatalf("nil draft err = %v", err)
	}
	empty := p.StartDraft("x")
	_, err = p.Finish(context.Background(), &empty, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "draft_empty") {
		t.Fatalf("empty draft err = %v", err)
	}
}

func TestFinishPreconditionFailed(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 1, Stderr: []byte("No such unit\n")}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("")
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["systemctl","restart","nginx"]}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	_, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	var preErr *PreconditionError
	if !errors.As(err, &preErr) {
		t.Fatalf("err = %v, want *PreconditionError", err)
	}
	if len(preErr.Preconditions) != 1 || preErr.Preconditions[0].Kind != "unit" || preErr.Preconditions[0].Target != "nginx" {
		t.Fatalf("failed preconditions = %+v", preErr.Preconditions)
	}
	events, err := journal.Read(tp.journal)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == journal.TypeCommand && ev.Actor == journal.ActorOps &&
			ev.Content == "systemctl cat nginx" && ev.ExitCode != nil && *ev.ExitCode == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("journal has no systemctl cat event: %+v", events)
	}
}

func TestFinishFileWriteExistingPreviewBackupAndJournal(t *testing.T) {
	filePath := "/etc/nginx/nginx.conf"
	oldContent := "server {\n  listen 80;\n}\n"
	newContent := "server {\n  listen 8080;\n}\n"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte(filePath + "\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte(oldContent)}},
		{
			Argv: []string{"stat", "-c", "%F", "--", "/etc/nginx"},
			Result: target.Result{
				ExitCode: 0,
				Stdout:   []byte("directory\n"),
			},
		},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("nginx listen port")
	args, _ := json.Marshal(map[string]any{"actions": []map[string]any{{
		"kind": "file_write",
		"file": map[string]string{"path": filePath, "content": newContent},
	}}})
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, args); err != nil {
		t.Fatal(err)
	}
	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if preview.NewFile {
		t.Fatal("expected existing file preview")
	}
	if preview.SizeBefore != len(oldContent) {
		t.Fatalf("size_before = %d", preview.SizeBefore)
	}
	sum := sha256.Sum256([]byte(oldContent))
	wantHash := hex.EncodeToString(sum[:])
	if preview.SHA256Before != wantHash {
		t.Fatalf("sha256_before = %q", preview.SHA256Before)
	}
	if !strings.Contains(preview.Diff, "--- a/etc/nginx/nginx.conf") ||
		!strings.Contains(preview.Diff, "-  listen 80;") ||
		!strings.Contains(preview.Diff, "+  listen 8080;") {
		t.Fatalf("diff = %q", preview.Diff)
	}
	wantBackup := filepath.Join(tp.backups, "7", "1", "1", "original")
	if preview.Backup != wantBackup {
		t.Fatalf("backup = %q, want %q", preview.Backup, wantBackup)
	}
	data, err := os.ReadFile(preview.Backup)
	if err != nil || string(data) != oldContent {
		t.Fatalf("backup content = %q err=%v", data, err)
	}
	assertPrivateBackup(t, tp.backups, preview.Backup)
	if !strings.Contains(preview.Rollback, "restore") || !strings.Contains(preview.Rollback, preview.Backup) {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	if strings.Join(preview.RiskTags, ",") != "file_overwrite,config_write" {
		t.Fatalf("risk tags = %v", preview.RiskTags)
	}
	if plan.Risk != domain.RiskMedium {
		t.Fatalf("plan risk = %s", plan.Risk)
	}
	if len(preview.Preconditions) != 5 {
		t.Fatalf("preconditions = %+v", preview.Preconditions)
	}
	pre0 := preview.Preconditions[0]
	if pre0.Kind != "content_sha256" || pre0.Expected != wantHash || !pre0.OK {
		t.Fatalf("content precondition = %+v", preview.Preconditions[0])
	}
	pre1 := preview.Preconditions[1]
	if pre1.Kind != "dir" || pre1.Target != "/etc/nginx" || !pre1.OK {
		t.Fatalf("dir precondition = %+v", preview.Preconditions[1])
	}
	pre2 := preview.Preconditions[2]
	if pre2.Kind != "writable" || pre2.Target != filePath || pre2.Expected != target.ExpectedWritable || !pre2.OK {
		t.Fatalf("writable precondition = %+v", preview.Preconditions[2])
	}
	if pre3 := preview.Preconditions[3]; pre3.Kind != "write_path" || pre3.Target != filePath ||
		pre3.Expected != filePath || !pre3.OK {
		t.Fatalf("write_path precondition = %+v", pre3)
	}
	if pre4 := preview.Preconditions[4]; pre4.Kind != "write_identity" || pre4.Target != filePath ||
		pre4.Expected == "" || !pre4.OK {
		t.Fatalf("write_identity precondition = %+v", pre4)
	}

	events, err := journal.Read(tp.journal)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 10 {
		t.Fatalf("journal events = %d: %+v", len(events), events)
	}
	for _, ev := range events[:9] {
		if ev.Type != journal.TypeCommand || ev.Actor != journal.ActorOps || ev.ExitCode == nil || *ev.ExitCode != 0 {
			t.Fatalf("read event = %+v", ev)
		}
	}
	backupEv := events[9]
	if backupEv.Content != "backup "+preview.Backup || backupEv.ExitCode == nil || *backupEv.ExitCode != 0 {
		t.Fatalf("backup event = %+v", backupEv)
	}
	wantOutput := "size=" + strconv.Itoa(len(oldContent)) + " sha256=" + wantHash
	if backupEv.Output != wantOutput {
		t.Fatalf("backup output = %q, want %q", backupEv.Output, wantOutput)
	}
}

func TestFinishFileWriteNewFilePreview(t *testing.T) {
	filePath := "/opt/app/new.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv: []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{
				ExitCode: 1,
				Stderr:   []byte("stat: cannot stat '/opt/app/new.conf': No such file or directory\n"),
			},
		},
		{Argv: []string{"stat", "-c", "%F", "--", "/opt/app"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("")
	_, err := p.AddActions(context.Background(), "7", &draft, nil,
		[]byte(`{"actions":[{"kind":"file_write","file":{"path":"/opt/app/new.conf","content":"mode=dev\n"}}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if !preview.NewFile || preview.SizeBefore != 0 || preview.SHA256Before != "" || preview.Backup != "" {
		t.Fatalf("preview = %+v", preview)
	}
	if !strings.Contains(preview.Rollback, "remove created file "+filePath) {
		t.Fatalf("rollback = %q", preview.Rollback)
	}
	if strings.Join(preview.RiskTags, ",") != "new_file" {
		t.Fatalf("risk tags = %v", preview.RiskTags)
	}
	if len(preview.Preconditions) != 5 || preview.Preconditions[0].Kind != "file" ||
		preview.Preconditions[0].Expected != target.ExpectedMissing || !preview.Preconditions[0].OK ||
		preview.Preconditions[2].Kind != "writable" || !preview.Preconditions[2].OK ||
		preview.Preconditions[3].Kind != "write_path" || preview.Preconditions[3].Expected != filePath ||
		preview.Preconditions[4].Kind != "write_identity" || preview.Preconditions[4].Expected != target.ExpectedMissing {
		t.Fatalf("preconditions = %+v", preview.Preconditions)
	}
	if !strings.Contains(preview.Diff, "+mode=dev") {
		t.Fatalf("diff = %q", preview.Diff)
	}
}

func TestFinishFileWriteRefusals(t *testing.T) {
	filePath := "/etc/hosts"
	dirPath := "/etc"
	unchanged := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("same\n")}},
	}, defaultLimits())
	draft := unchanged.planner.StartDraft("")
	draft.Actions = []domain.Action{{
		Index:  1,
		Kind:   domain.ActionKindFileWrite,
		File:   &domain.FileAction{Path: filePath, Content: "same\n"},
		Repeat: 1,
	}}
	_, err := unchanged.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "unchanged") {
		t.Fatalf("unchanged err = %v", err)
	}

	directory := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", dirPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
	}, defaultLimits())
	draft = directory.planner.StartDraft("")
	draft.Actions = []domain.Action{{
		Index:  1,
		Kind:   domain.ActionKindFileWrite,
		File:   &domain.FileAction{Path: dirPath, Content: "x"},
		Repeat: 1,
	}}
	_, err = directory.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("directory err = %v", err)
	}

	unreadable := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{ExitCode: 1, Stderr: []byte("cat: permission denied\n")}},
	}, defaultLimits())
	draft = unreadable.planner.StartDraft("")
	draft.Actions = []domain.Action{{
		Index:  1,
		Kind:   domain.ActionKindFileWrite,
		File:   &domain.FileAction{Path: filePath, Content: "x"},
		Repeat: 1,
	}}
	_, err = unreadable.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "cannot read current content") {
		t.Fatalf("unreadable err = %v", err)
	}

	missingDir := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv: []string{"stat", "-c", "%F", "--", "/opt/nope/file"},
			Result: target.Result{
				ExitCode: 1,
				Stderr:   []byte("stat: cannot stat '/opt/nope/file': No such file or directory\n"),
			},
		},
		{
			Argv: []string{"stat", "-c", "%F", "--", "/opt/nope"},
			Result: target.Result{
				ExitCode: 1,
				Stderr:   []byte("stat: cannot stat '/opt/nope': No such file or directory\n"),
			},
		},
	}, defaultLimits())
	draft = missingDir.planner.StartDraft("")
	draft.Actions = []domain.Action{{
		Index:  1,
		Kind:   domain.ActionKindFileWrite,
		File:   &domain.FileAction{Path: "/opt/nope/file", Content: "x"},
		Repeat: 1,
	}}
	_, err = missingDir.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	var preErr *PreconditionError
	if !errors.As(err, &preErr) || preErr.Preconditions[0].Kind != "dir" {
		t.Fatalf("missing dir err = %v", err)
	}
}

func TestPlanPersistenceAndRefusalDoesNotMoveCounter(t *testing.T) {
	filePath := "/tmp/persist.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv: []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{
				ExitCode: 1,
				Stderr:   []byte("stat: cannot stat 'x': No such file or directory\n"),
			},
		},
		{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
	}, defaultLimits())
	p := tp.planner
	repo, err := store.NewTaskStore(tp.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{ID: "7", Text: "fix", State: domain.StateInvestigating}
	if err := repo.Save(task); err != nil {
		t.Fatal(err)
	}
	draft := p.StartDraft("persist")
	_, err = p.AddActions(context.Background(), "7", &draft, nil,
		[]byte(`{"actions":[{"kind":"file_write","file":{"path":"/tmp/persist.conf","content":"x=1\n"}}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveDraft(repo, task, draft); err != nil {
		t.Fatal(err)
	}

	// Рестарт: новый экземпляр стора видит черновик.
	restarted, err := store.NewTaskStore(tp.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := restarted.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Draft == nil || loaded.Draft.Title != "persist" || len(loaded.Draft.Actions) != 1 || loaded.PlansCount != 0 {
		t.Fatalf("loaded task = %+v", loaded)
	}

	plan, err := p.Finish(context.Background(), loaded.Draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SavePlan(restarted, loaded, plan); err != nil {
		t.Fatal(err)
	}
	loaded, err = restarted.Get("7")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PlansCount != 1 || loaded.Plan == nil || loaded.Plan.ID != "7-1" || loaded.Draft != nil {
		t.Fatalf("task after plan = %+v", loaded)
	}
	if loaded.Plan.PlanHash != plan.PlanHash {
		t.Fatal("plan hash not persisted")
	}

	// Неверный план не публикуется.
	if _, err := SavePlan(restarted, loaded, domain.Plan{ID: "7-1", Task: "7"}); err == nil {
		t.Fatal("expected plan id mismatch error")
	}

	// Отказ планировщика не двигает счётчик и не трогает сохранённый черновик.
	bad := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 1}},
	}, defaultLimits())
	badTask := domain.Task{ID: "8", Text: "x", State: domain.StateInvestigating}
	badDraft := bad.planner.StartDraft("d")
	_, err = bad.planner.AddActions(context.Background(), "7", &badDraft, nil,
		[]byte(`{"actions":[{"kind":"command","command":{"argv":["systemctl","restart","nginx"]}}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	badRepo, err := store.NewTaskStore(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	badTask, err = SaveDraft(badRepo, badTask, badDraft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.planner.Finish(context.Background(), badTask.Draft, "8", 1, []byte(`{}`), nil); err == nil {
		t.Fatal("expected planner refusal")
	}
	afterBad, err := badRepo.Get("8")
	if err != nil {
		t.Fatal(err)
	}
	if afterBad.PlansCount != 0 || afterBad.Plan != nil || afterBad.Draft == nil || len(afterBad.Draft.Actions) != 1 {
		t.Fatalf("task after refusal = %+v", afterBad)
	}
	cleared, err := ClearDraft(badRepo, afterBad)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Draft != nil {
		t.Fatal("draft not cleared")
	}
}

func TestFinishFileWriteEmptyExistingFile(t *testing.T) {
	filePath := "/etc/nginx/conf.d/empty.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv:   []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{ExitCode: 0, Stdout: []byte("regular empty file\n")},
		},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{ExitCode: 0}},
		{
			Argv:   []string{"stat", "-c", "%F", "--", "/etc/nginx/conf.d"},
			Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")},
		},
	}, defaultLimits())
	draft := tp.planner.StartDraft("")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"server {}\n"}}]}`)); err != nil {
		t.Fatal(err)
	}
	plan, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	preview := plan.Actions[0].Preview
	if preview.NewFile || preview.SizeBefore != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	sum := sha256.Sum256(nil)
	wantHash := hex.EncodeToString(sum[:])
	if preview.SHA256Before != wantHash {
		t.Fatalf("sha256_before = %q, want %q", preview.SHA256Before, wantHash)
	}
	if strings.Join(preview.RiskTags, ",") != "file_overwrite,config_write" {
		t.Fatalf("risk tags = %v", preview.RiskTags)
	}
	data, err := os.ReadFile(preview.Backup)
	if err != nil || len(data) != 0 {
		t.Fatalf("backup = %q err=%v", data, err)
	}
}

func TestFinishFileWriteSymlinkRefused(t *testing.T) {
	filePath := "/etc/hosts-link"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv:   []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{ExitCode: 0, Stdout: []byte("symbolic link\n")},
		},
	}, defaultLimits())
	draft := tp.planner.StartDraft("")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x=1\n"}}]}`)); err != nil {
		t.Fatal(err)
	}
	_, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("symlink err = %v", err)
	}
	if len(draft.Actions) != 1 {
		t.Fatal("refusal must not touch the draft")
	}
}

func TestFinishFileWriteTruncatedContentRefused(t *testing.T) {
	filePath := "/etc/hosts"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{
			Argv:   []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")},
		},
		{
			Argv:   []string{"cat", "--", filePath},
			Result: target.Result{ExitCode: 0, Stdout: []byte("partial"), Truncated: true},
		},
	}, defaultLimits())
	draft := tp.planner.StartDraft("")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"x=1\n"}}]}`)); err != nil {
		t.Fatal(err)
	}
	_, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("truncated read err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(tp.backups, "7", "1", "1", "original")); statErr == nil {
		t.Fatal("truncated content must not produce a backup")
	}
}

func TestFinishBackupFailureRefusesAndJournalsError(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	writer, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	outputs, err := journal.NewOutputs(filepath.Join(dir, "outputs"))
	if err != nil {
		t.Fatal(err)
	}
	reloader, _, err := gate.NewReloader(filepath.Join(dir, "policy.jsonc"), filepath.Join(dir, "rules.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dir, "backups")
	if err := os.WriteFile(blocked, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	filePath := "/etc/hosts"
	stub := target.NewScripted(target.WithResolvedAliases([]target.ScriptedEntry{
		{
			Argv:   []string{"stat", "-c", "%F", "--", filePath},
			Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")},
		},
		{Argv: []string{"cat", "--", filePath}, Result: target.Result{ExitCode: 0, Stdout: []byte("old\n")}},
		{
			Argv:   []string{"stat", "-c", "%F", "--", "/etc"},
			Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")},
		},
	})).SetFallback(target.DefaultResolutionFallback())
	p, err := New(Options{
		Limits:      defaultLimits(),
		Classifier:  reloader,
		Reader:      stub,
		Journal:     writer,
		Outputs:     outputs,
		BackupsRoot: blocked,
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := p.StartDraft("")
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[{"kind":"file_write","file":{"path":"`+filePath+`","content":"new\n"}}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil); err == nil {
		t.Fatal("expected backup failure")
	}
	events, err := journal.Read(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 10 {
		t.Fatalf("journal events = %+v", events)
	}
	backupEv := events[9]
	if backupEv.Content != "backup "+filepath.Join(blocked, "7", "1", "1", "original") ||
		backupEv.ExitCode == nil || *backupEv.ExitCode != 1 {
		t.Fatalf("backup event = %+v", backupEv)
	}
}

func TestFinishWrappedCommandRiskAndPreconditions(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"systemctl", "cat", "nginx"}, Result: target.Result{ExitCode: 0}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("wrapped")
	if _, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["sudo","systemctl","restart","nginx"]}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if strings.Join(preview.RiskTags, ",") != "service_restart" || plan.Risk != domain.RiskHigh {
		t.Fatalf("wrapped command risk = %v / %s", preview.RiskTags, plan.Risk)
	}
	if len(preview.Preconditions) != 9 || preview.Preconditions[8].Kind != "unit" ||
		preview.Preconditions[8].Target != "nginx" || !preview.Preconditions[8].OK {
		t.Fatalf("wrapped command preconditions = %+v", preview.Preconditions)
	}
	if preview.Preconditions[0].Kind != "binary_path" || preview.Preconditions[0].Target != "/usr/bin/sudo" ||
		preview.Preconditions[4].Kind != "binary_path" || preview.Preconditions[4].Target != "/usr/bin/systemctl" {
		t.Fatalf("wrapped binary preconditions = %+v", preview.Preconditions)
	}
}

func TestRuleErrorNestedCauseAndReadAction(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	p := tp.planner

	draft := p.StartDraft("nested forbidden")
	before, _ := json.Marshal(draft)
	_, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["sh","-c","ls -la /var/www && rm -rf /"]}}
	]}`))
	if err == nil {
		t.Fatal("nested forbidden command accepted")
	}
	ruleErr, ok := err.(*RuleError)
	if !ok {
		t.Fatalf("err = %T %v, want *RuleError", err, err)
	}
	if ruleErr.Rule != "forbidden-rm" || ruleErr.Cause != "rm -rf /" {
		t.Fatalf("rule error = %+v", ruleErr)
	}
	if !strings.Contains(err.Error(), "forbidden_action:") ||
		!strings.Contains(err.Error(), "denied by rule forbidden-rm: rm -rf /") {
		t.Fatalf("error text = %q", err.Error())
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed after refusal: %s", after)
	}

	forbiddenDraft := domain.Draft{Title: "x", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"sh", "-c", "ls -la /var/www && rm -rf /"}},
		Repeat:  1,
	}}}
	beforeDraft, _ := json.Marshal(forbiddenDraft)
	if _, err := p.Finish(context.Background(), &forbiddenDraft, "7", 1, []byte(`{}`), nil); err == nil {
		t.Fatal("finish accepted nested forbidden action")
	} else if ruleErr, ok := err.(*RuleError); !ok || ruleErr.Rule != "forbidden-rm" ||
		ruleErr.Cause != "rm -rf /" ||
		!strings.Contains(err.Error(), "forbidden_action:") {
		t.Fatalf("finish refusal = %T %v", err, err)
	}
	afterDraft, _ := json.Marshal(forbiddenDraft)
	if string(afterDraft) != string(beforeDraft) {
		t.Fatalf("draft changed after finish refusal: %s", afterDraft)
	}

	readDraft := p.StartDraft("read diagnostics")
	if _, err := p.AddActions(context.Background(), "7", &readDraft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["ls","-la","/var/www"]}}
	]}`)); err != nil {
		t.Fatalf("read action rejected: %v", err)
	}
	plan, err := p.Finish(context.Background(), &readDraft, "7", 2, []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("finish with read action: %v", err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != domain.ActionKindCommand {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestScriptActionValidationPreviewRiskAndRollback(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"command", "-v", "bash"}, Result: target.Result{ExitCode: 0, Stdout: []byte("/usr/bin/bash\n")}},
	}, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("script")
	res, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"bash","content":"set -eu\necho ok\n"},"reason":"probe","repeat":2}
	]}`))
	if err != nil {
		t.Fatalf("add script: %v", err)
	}
	if res.Added != 1 || len(draft.Actions) != 1 || draft.Actions[0].Kind != domain.ActionKindScript ||
		draft.Actions[0].Script == nil || draft.Actions[0].Script.Content != "set -eu\necho ok\n" || draft.Actions[0].Repeat != 2 {
		t.Fatalf("draft = %+v", draft)
	}

	plan, err := p.Finish(context.Background(), &draft, "7", 1, []byte(`{"summary":"run script"}`), nil)
	if err != nil {
		t.Fatalf("finish script: %v", err)
	}
	action := plan.Actions[0]
	if plan.Risk != domain.RiskHigh {
		t.Fatalf("risk = %s, want high", plan.Risk)
	}
	if strings.Join(action.Preview.RiskTags, ",") != "target_script" {
		t.Fatalf("risk tags = %v", action.Preview.RiskTags)
	}
	if action.Preview.Rollback != scriptRollback {
		t.Fatalf("rollback = %q", action.Preview.Rollback)
	}
	if len(action.Preview.Preconditions) != 1 || action.Preview.Preconditions[0].Kind != "executable" ||
		action.Preview.Preconditions[0].Target != "bash" || !action.Preview.Preconditions[0].OK {
		t.Fatalf("preconditions = %+v", action.Preview.Preconditions)
	}
	if plan.PlanHash != domain.HashActions(plan.Actions) {
		t.Fatal("plan hash mismatch")
	}

	before, _ := json.Marshal(draft)
	for _, tc := range []struct {
		name string
		args string
	}{
		{"unknown interpreter", `{"actions":[{"kind":"script","script":{"interpreter":"ruby","content":"puts 1"}}]}`},
		{"empty content", `{"actions":[{"kind":"script","script":{"interpreter":"bash","content":"   "}}]}`},
		{"missing script", `{"actions":[{"kind":"script"}]}`},
		{"mixed fields", `{"actions":[{"kind":"script","script":{"interpreter":"bash","content":"true"},"command":{"argv":["ls"]}}]}`},
		{"extra script field", `{"actions":[{"kind":"script","script":{"interpreter":"bash","content":"true","path":"/tmp/x"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(tc.args))
			if err == nil {
				t.Fatal("invalid script accepted")
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
		})
	}
}

func TestScriptPreviewFailsWhenInterpreterMissing(t *testing.T) {
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"command", "-v", "python3"}, Result: target.Result{ExitCode: 1}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("py")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"python3","content":"print(1)"}}
	]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tp.planner.Finish(context.Background(), &draft, "7", 1, []byte(`{}`), nil); err == nil ||
		!strings.HasPrefix(err.Error(), "precondition_failed:") {
		t.Fatalf("finish err = %v, want precondition_failed", err)
	}
}

func TestFileWriteWithShebangRejected(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("shebang")
	before, _ := json.Marshal(draft)
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"file_write","file":{"path":"/tmp/cleanup","content":"#!/bin/sh\necho hi\n"}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") ||
		!strings.Contains(err.Error(), "use a script action") {
		t.Fatalf("err = %v", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed: %s", after)
	}
}

func TestCommandAbsoluteScriptPathRejectedBeforeApproval(t *testing.T) {
	const scriptPath = "/usr/local/bin/lab-cleanup-test-users"
	entries := []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(scriptPath + "\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file 755 1 42\n")}},
		{Argv: []string{"head", "-c", "4", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
	}
	tp := newTestPlanner(t, entries, defaultLimits())
	draft := tp.planner.StartDraft("cleanup")
	before, _ := json.Marshal(draft)
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["sudo","-n","-u","postgres","`+scriptPath+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("err = %v", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed: %s", after)
	}
	calls := tp.stub.Calls()
	if len(calls) != 7 {
		t.Fatalf("target calls = %d (%+v), want sudo + command resolution reads", len(calls), calls)
	}
	journalEvents := readJournal(t, tp.journal)
	commandEvents := 0
	for _, ev := range journalEvents {
		if ev.Type == journal.TypeCommand {
			commandEvents++
		}
	}
	if commandEvents != 7 {
		t.Fatalf("journal command events = %d, want 7 reads", commandEvents)
	}
}

func TestCommandAbsoluteMissingOrWrittenPathRejected(t *testing.T) {
	const missing = "/opt/nonexistent-tool"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", missing}, Result: target.Result{ExitCode: 0, Stdout: []byte(missing + "\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", missing}, Result: target.Result{ExitCode: 1}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("missing")
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["`+missing+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("missing path err = %v", err)
	}

	const written = "/home/ops/tool"
	tp2 := newTestPlanner(t, nil, defaultLimits())
	draft2 := tp2.planner.StartDraft("written")
	_, err = tp2.planner.AddActions(context.Background(), "7", &draft2, []string{written}, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["sudo","-n","-u","postgres","`+written+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("written path err = %v", err)
	}
	if calls := tp2.stub.Calls(); len(calls) != 0 {
		t.Fatalf("written path check touched target: %+v", calls)
	}
}

func TestScriptActionRepeatBoundsAndFieldConflicts(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	p := tp.planner
	draft := p.StartDraft("bounds")
	before, _ := json.Marshal(draft)
	for _, tc := range []struct {
		name    string
		args    string
		wantSub string
	}{
		{"repeat zero", `{"actions":[{"kind":"script","script":{"interpreter":"bash","content":"true"},"repeat":0}]}`, "plan_limit"},
		{"repeat over limit", `{"actions":[{"kind":"script","script":{"interpreter":"python3","content":"print(1)"},"repeat":4}]}`, "plan_limit"},
		{"unknown interpreter", `{"actions":[{"kind":"script","script":{"interpreter":"node","content":"1"}}]}`, "schema_error"},
		{"script with file field", `{"actions":[{"kind":"script","script":{"interpreter":"bash","content":"true"},"file":{"path":"/tmp/x","content":"x"}}]}`, "schema_error"},
		{"command with script field", `{"actions":[{"kind":"command","command":{"argv":["ls"]},"script":{"interpreter":"bash","content":"true"}}]}`, "schema_error"},
		{"file_write with script field", `{"actions":[{"kind":"file_write","file":{"path":"/tmp/x","content":"x"},"script":{"interpreter":"bash","content":"true"}}]}`, "schema_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %s", err, tc.wantSub)
			}
			after, _ := json.Marshal(draft)
			if string(after) != string(before) {
				t.Fatalf("draft changed: %s", after)
			}
		})
	}

	res, err := p.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"python3","content":"print(1)"},"repeat":3}
	]}`))
	if err != nil {
		t.Fatalf("max repeat script: %v", err)
	}
	if res.Added != 1 || len(draft.Actions) != 1 || draft.Actions[0].Repeat != 3 ||
		draft.Actions[0].Index != 1 || draft.Actions[0].Script == nil {
		t.Fatalf("draft = %+v", draft)
	}
}

func TestCommandExecutableCheckRejectsWrappersAndSymlinkScripts(t *testing.T) {
	const scriptPath = "/usr/local/bin/lab-tool"
	for _, tc := range []struct {
		name string
		argv []string
	}{
		{"env wrapper", []string{"env", "FOO=1", scriptPath}},
		{"nice wrapper", []string{"nice", "-n", "5", scriptPath}},
		{"timeout wrapper", []string{"timeout", "5", scriptPath}},
		{"sudo wrapper", []string{"sudo", "-n", "-u", "postgres", "--", scriptPath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, []target.ScriptedEntry{
				{Argv: []string{"readlink", "-f", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(scriptPath + "\n")}},
				{Argv: []string{"stat", "-c", "%F", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
				{Argv: []string{"head", "-c", "4", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
			}, defaultLimits())
			draft := tp.planner.StartDraft("wrapped")
			args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
				"kind": "command", "command": map[string]any{"argv": tc.argv},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = tp.planner.AddActions(context.Background(), "7", &draft, nil, args)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("err = %v, want script_action_required", err)
			}
			if len(draft.Actions) != 0 || draft.AddCalls != 0 {
				t.Fatalf("draft = %+v", draft)
			}
		})
	}

	const linkPath = "/opt/bin/tool"
	const targetPath = "/usr/local/lib/tool.sh"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", linkPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(targetPath + "\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", targetPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file 755 1 42\n")}},
		{Argv: []string{"head", "-c", "4", "--", targetPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("symlink")
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["`+linkPath+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") || !strings.Contains(err.Error(), linkPath) {
		t.Fatalf("symlink err = %v", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 3 {
		t.Fatalf("target calls = %+v, want readlink/stat/head", calls)
	}
}

func TestCommandExecutableCheckFailClosedAndAllowsBinary(t *testing.T) {
	const tool = "/usr/local/bin/lab-tool"
	readEntries := func(readlink, stat, head target.Result) []target.ScriptedEntry {
		return []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", tool}, Result: readlink},
			{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: stat},
			{Argv: []string{"head", "-c", "4", "--", tool}, Result: head},
		}
	}
	cases := []struct {
		name    string
		entries []target.ScriptedEntry
		wantSub string
		wantErr bool
	}{
		{"readlink failure", readEntries(target.Result{ExitCode: 1}, target.Result{}, target.Result{}), "script_action_required", true},
		{"stat timeout", readEntries(target.Result{Stdout: []byte(tool + "\n")}, target.Result{TimedOut: true, ExitCode: target.TimeoutExitCode}, target.Result{}), "timed out", true},
		{"head timeout", readEntries(target.Result{Stdout: []byte(tool + "\n")}, target.Result{Stdout: []byte("regular file 755 1 42\n")}, target.Result{TimedOut: true, ExitCode: target.TimeoutExitCode}), "timed out", true},
		{"head failure", readEntries(target.Result{Stdout: []byte(tool + "\n")}, target.Result{Stdout: []byte("regular file 755 1 42\n")}, target.Result{ExitCode: 1}), "script_action_required", true},
		{"readlink transport error", []target.ScriptedEntry{{Argv: []string{"readlink", "-f", "--", tool}, Err: errors.New("ssh down")}}, "planner: resolve command path", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, tc.entries, defaultLimits())
			draft := tp.planner.StartDraft("fail-closed")
			_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
				{"kind":"command","command":{"argv":["`+tool+`"]}}
			]}`))
			if tc.wantErr && err == nil {
				t.Fatal("command with failed path inspection accepted")
			}
			if err != nil && !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %s", err, tc.wantSub)
			}
			if tc.wantSub != "script_action_required" && err != nil && strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("read failure must not become script_action_required: %v", err)
			}
			if len(draft.Actions) != 0 {
				t.Fatalf("draft changed: %+v", draft)
			}
		})
	}

	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", "/usr/bin/ls"}, Result: target.Result{Stdout: []byte("/usr/bin/ls\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", "/usr/bin/ls"}, Result: target.Result{Stdout: []byte("regular file 755 1 42\n")}},
		{Argv: []string{"head", "-c", "4", "--", "/usr/bin/ls"}, Result: target.Result{Stdout: []byte("\x7fELF")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("binary")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["/usr/bin/ls","-la"]}}
	]}`)); err != nil {
		t.Fatalf("absolute binary rejected: %v", err)
	}
	if len(draft.Actions) != 1 || len(tp.stub.Calls()) != 3 {
		t.Fatalf("draft=%+v calls=%+v", draft, tp.stub.Calls())
	}
}

func TestAddActionsScriptRejectionLeavesWholeBatchUnchanged(t *testing.T) {
	const scriptPath = "/usr/local/bin/lab-tool"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(scriptPath + "\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
		{Argv: []string{"head", "-c", "4", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("atomic")
	if res, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"bash","content":"uptime\n"}}
	]}`)); err != nil || res.Added != 1 {
		t.Fatalf("first batch res=%+v err=%v", res, err)
	}
	before, _ := json.Marshal(draft)
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"bash","content":"uptime\n"}},
		{"kind":"command","command":{"argv":["`+scriptPath+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("second batch err = %v, want script_action_required", err)
	}
	after, _ := json.Marshal(draft)
	if string(after) != string(before) {
		t.Fatalf("draft changed after rejected batch: %s", after)
	}
	if len(draft.Actions) != 1 || draft.AddCalls != 1 {
		t.Fatalf("draft counters = %+v", draft)
	}
}

func TestCommandScriptInvocationsRejectedInPlan(t *testing.T) {
	for _, argv := range [][]string{
		{"/bin/bash", "-c", "cat /etc/hosts"},
		{"sh", "-c", "systemctl restart nginx"},
		{"/bin/sh", "-c", "echo hi"},
		{"bash", "-c", "echo hi"},
		{"env", "LANG=C", "bash", "-c", "echo hi"},
	} {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("shell")
		args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
			"kind": "command", "command": map[string]any{"argv": argv},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tp.planner.AddActions(context.Background(), "7", &draft, nil, args)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("argv %v err = %v, want script_action_required", argv, err)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("argv %v draft = %+v", argv, draft)
		}
	}
}

func TestCommandWrappersRejectScriptPath(t *testing.T) {
	const scriptPath = "/usr/local/bin/lab-tool"
	for _, argv := range [][]string{
		{"nohup", scriptPath},
		{"setsid", "--wait", scriptPath},
		{"stdbuf", "-oL", scriptPath},
		{"ionice", "-c", "3", scriptPath},
		{"/usr/bin/time", "-p", scriptPath},
	} {
		entries := []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte(scriptPath + "\n")}},
			{Argv: []string{"stat", "-c", "%F", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
			{Argv: []string{"head", "-c", "4", "--", scriptPath}, Result: target.Result{ExitCode: 0, Stdout: []byte("#!")}},
		}
		tp := newTestPlanner(t, entries, defaultLimits())
		draft := tp.planner.StartDraft("wrapper")
		args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
			"kind": "command", "command": map[string]any{"argv": argv},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tp.planner.AddActions(context.Background(), "7", &draft, nil, args)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("argv %v err = %v, want script_action_required", argv, err)
		}
	}
}

func TestCommandWrittenPathAndBareNameRejected(t *testing.T) {
	const written = "/home/ops/cleanup"
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("written")
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, []string{written}, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["cleanup"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("bare name err = %v", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("bare written name touched target: %+v", calls)
	}

	const linkPath = "/tmp/link-cleanup"
	tp2 := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", linkPath}, Result: target.Result{Stdout: []byte(written + "\n")}},
	}, defaultLimits())
	draft2 := tp2.planner.StartDraft("symlink")
	_, err = tp2.planner.AddActions(context.Background(), "7", &draft2, []string{written}, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["`+linkPath+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("symlink to written path err = %v", err)
	}
	if calls := tp2.stub.Calls(); len(calls) != 1 || calls[0].Argv[0] != "readlink" {
		t.Fatalf("symlink calls = %+v", calls)
	}
}

func TestSameDraftFileWritePathBlocksCommand(t *testing.T) {
	const tool = "/usr/local/bin/cleanup"
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("same plan")
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["`+tool+`"]}},
		{"kind":"file_write","file":{"path":"`+tool+`","content":"id\n"}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("same draft err = %v", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("same draft touched target: %+v", calls)
	}

	// Крафт-черновик мимо add_actions тоже отклоняется на finish_plan.
	crafted := domain.Draft{Title: "crafted", Actions: []domain.Action{
		{Index: 1, Kind: domain.ActionKindCommand, Command: &domain.CommandAction{Argv: []string{tool}}, Repeat: 1},
		{Index: 2, Kind: domain.ActionKindFileWrite, File: &domain.FileAction{Path: tool, Content: "id\n"}, Repeat: 1},
	}}
	_, err = tp.planner.Finish(context.Background(), &crafted, "7", 1, []byte(`{}`), nil)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("crafted finish err = %v", err)
	}
}

func TestFileWriteLeadingShebangAndNULRejected(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	for _, content := range []string{"\n#!/bin/sh\nid\n", " \t#!/bin/sh\nid\n", "\ufeff#!/bin/sh\nid\n"} {
		draft := tp.planner.StartDraft("shebang")
		args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
			"kind": "file_write",
			"file": map[string]string{"path": "/tmp/cleanup", "content": content},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tp.planner.AddActions(context.Background(), "7", &draft, nil, args)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("content %q err = %v", content, err)
		}
	}
	draft := tp.planner.StartDraft("nul")
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"file_write","file":{"path":"/tmp/a","content":"a\u0000b"}}
	]}`)); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("file_write NUL err = %v", err)
	}
	if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"script","script":{"interpreter":"bash","content":"echo a\u0000b"}}
	]}`)); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("script NUL err = %v", err)
	}
}

func TestCommandNonELFRejected(t *testing.T) {
	const tool = "/usr/local/bin/plain"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{Stdout: []byte(tool + "\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: target.Result{Stdout: []byte("regular file 755 1 42\n")}},
		{Argv: []string{"head", "-c", "4", "--", tool}, Result: target.Result{Stdout: []byte("id\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("text executable")
	_, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, []byte(`{"actions":[
		{"kind":"command","command":{"argv":["`+tool+`"]}}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("non-ELF err = %v", err)
	}
}

func readJournal(t *testing.T, path string) []journal.Event {
	t.Helper()
	events, err := journal.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	return events
}
