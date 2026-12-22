// json_test.go: проверка точных JSON-полей и тегов контрактных структур.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func assertJSON(t *testing.T, v any, want string) {
	t.Helper()
	got, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	if string(got) != want {
		t.Errorf("JSON mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestStatusViewJSON(t *testing.T) {
	assertJSON(t, StatusView{
		ID:          "7",
		State:       string(StateAwaitingApproval),
		Message:     "Plan ready: 7-1 Fix nginx",
		PlanID:      "7-1",
		PlanHash:    "abc123",
		Risk:        string(RiskHigh),
		VerifyRound: 2,
	}, `{"id":"7","state":"awaiting_approval","message":"Plan ready: 7-1 Fix nginx","plan_id":"7-1","plan_hash":"abc123","risk":"high","verify_round":2}`)

	assertJSON(t, StatusView{
		ID:      "7",
		State:   string(StateInvestigating),
		Message: "Investigating: task 7 is in progress",
	}, `{"id":"7","state":"investigating","message":"Investigating: task 7 is in progress"}`)
}

func samplePlan() *Plan {
	return &Plan{
		ID:      "7-1",
		Task:    "7",
		Summary: "Fix nginx",
		Risk:    RiskHigh,
		Actions: []Action{
			{
				Index: 1,
				Kind:  ActionKindCommand,
				Command: &CommandAction{
					Argv: []string{"systemctl", "restart", "nginx"},
				},
				Reason: "restart after config",
				Repeat: 1,
				Preview: Preview{
					Rollback: "not automatic",
					RiskTags: []string{"service_restart"},
					Preconditions: []Precondition{
						{Kind: "unit", Target: "nginx.service", Expected: "active", OK: true},
					},
					ModelClaimsMismatch: []string{},
				},
			},
		},
		PlanHash: "hash",
	}
}

func TestPlanJSON(t *testing.T) {
	assertJSON(t, samplePlan(), `{"id":"7-1","task":"7","summary":"Fix nginx","risk":"high","actions":[{"index":1,"kind":"command","command":{"argv":["systemctl","restart","nginx"]},"reason":"restart after config","repeat":1,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"not automatic","risk_tags":["service_restart"],"preconditions":[{"kind":"unit","target":"nginx.service","expected":"active","ok":true}],"model_claims_mismatch":[]}}],"plan_hash":"hash"}`)
}

func TestActionFileWriteJSON(t *testing.T) {
	assertJSON(t, Action{
		Index: 2,
		Kind:  ActionKindFileWrite,
		File: &FileAction{
			Path:    "/etc/nginx/nginx.conf",
			Content: "worker_processes auto;",
		},
		Reason: "fix config",
		Repeat: 1,
	}, `{"index":2,"kind":"file_write","file":{"path":"/etc/nginx/nginx.conf","content":"worker_processes auto;"},"reason":"fix config","repeat":1,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"","risk_tags":null,"preconditions":null,"model_claims_mismatch":null}}`)

	assertJSON(t, CommandAction{
		Argv:  []string{"cat"},
		Stdin: "hello",
	}, `{"argv":["cat"],"stdin":"hello"}`)
}

func TestFileSudoAndCommandBackupsJSONHash(t *testing.T) {
	plain := Action{
		Index: 1, Kind: ActionKindFileWrite,
		File:   &FileAction{Path: "/etc/nginx/site.conf", Content: "x\n"},
		Reason: "fix", Repeat: 1,
	}
	assertJSON(t, plain.File, `{"path":"/etc/nginx/site.conf","content":"x\n"}`)
	privileged := plain
	privileged.File = &FileAction{Path: "/etc/nginx/site.conf", Content: "x\n", Sudo: true}
	assertJSON(t, privileged.File, `{"path":"/etc/nginx/site.conf","content":"x\n","sudo":true}`)
	if HashActions([]Action{plain}) == HashActions([]Action{privileged}) {
		t.Fatal("sudo must change plan_hash")
	}

	var oldPlan Plan
	if err := json.Unmarshal([]byte(`{"id":"7-1","task":"7","summary":"s","risk":"low","actions":[{"index":1,"kind":"file_write","file":{"path":"/tmp/a","content":"x"},"repeat":1,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"","risk_tags":[],"preconditions":[],"model_claims_mismatch":[]}}],"plan_hash":"h"}`), &oldPlan); err != nil {
		t.Fatal(err)
	}
	if oldPlan.Actions[0].File == nil || oldPlan.Actions[0].File.Sudo || oldPlan.Actions[0].Preview.Backups != nil {
		t.Fatalf("old plan file/preview = %+v", oldPlan.Actions[0])
	}
	wantHash := HashActions([]Action{{
		Index: 1, Kind: ActionKindFileWrite,
		File: &FileAction{Path: "/tmp/a", Content: "x"}, Repeat: 1,
	}})
	if HashActions(oldPlan.Actions) != wantHash {
		t.Fatal("old plan hash changed")
	}

	preview := Preview{
		Backups: []BackupPreview{{
			Target: "/etc/nginx/site.conf", Backup: "/var/lib/agent/backups/7/1/1/1/original",
			SizeBefore: 4, SHA256Before: "abc",
		}},
	}
	assertJSON(t, preview.Backups, `[{"target":"/etc/nginx/site.conf","backup":"/var/lib/agent/backups/7/1/1/1/original","size_before":4,"sha256_before":"abc"}]`)
	got, err := json.Marshal(Preview{})
	if err != nil || strings.Contains(string(got), `"backups"`) {
		t.Fatalf("empty preview JSON = %s, err=%v", got, err)
	}
}

func TestTaskViewJSONCarriesRequestAndFailure(t *testing.T) {
	assertJSON(t, TaskView{
		ID:         "7",
		Text:       "The website is not opening",
		State:      string(StateFailed),
		Message:    "Failed: ssh_error",
		Failed:     string(FailureSSHError),
		FailedFrom: string(StateExecuting),
		UpdatedAt:  time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		PlansCount: 1,
		Usage: &Usage{
			InputTokens: 100, OutputTokens: 20, Cost: 0.01, Currency: "RUB", Turns: 2, ToolCalls: 3,
		},
	}, `{"id":"7","text":"The website is not opening","state":"failed","message":"Failed: ssh_error","failed":"ssh_error","failed_from":"executing","updated_at":"2026-12-10T12:00:00Z","plans_count":1,"usage":{"input_tokens":100,"output_tokens":20,"cost":0.01,"currency":"RUB","turns":2,"tool_calls":3}}`)
}

func TestTaskViewJSON(t *testing.T) {
	updated := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	assertJSON(t, TaskView{
		ID:          "7",
		State:       string(StateDone),
		Message:     "Done: verify passed (1 checks)",
		UpdatedAt:   updated,
		Plan:        samplePlan(),
		Verdict:     &Verdict{Round: 1, OK: true, Checks: []Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}}, Remarks: ""},
		VerifyRound: 1,
		PlansCount:  2,
	}, `{"id":"7","state":"done","message":"Done: verify passed (1 checks)","updated_at":"2026-12-10T12:00:00Z","plan":{"id":"7-1","task":"7","summary":"Fix nginx","risk":"high","actions":[{"index":1,"kind":"command","command":{"argv":["systemctl","restart","nginx"]},"reason":"restart after config","repeat":1,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"not automatic","risk_tags":["service_restart"],"preconditions":[{"kind":"unit","target":"nginx.service","expected":"active","ok":true}],"model_claims_mismatch":[]}}],"plan_hash":"hash"},"verdict":{"round":1,"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""},"verify_round":1,"plans_count":2}`)

	assertJSON(t, TaskView{
		ID:        "7",
		State:     string(StateInvestigating),
		Message:   "Investigating: task 7 is in progress",
		UpdatedAt: updated,
	}, `{"id":"7","state":"investigating","message":"Investigating: task 7 is in progress","updated_at":"2026-12-10T12:00:00Z","plans_count":0}`)

	history := []Verdict{
		{Round: 1, OK: false, Checks: []Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}}, Remarks: "down"},
		{Round: 2, OK: true, Checks: []Check{{Name: "nginx active", Expected: "active", Actual: "active", Pass: true}}},
	}
	assertJSON(t, TaskView{
		ID:             "7",
		State:          string(StateAwaitingReply),
		Message:        "Question: restart nginx?",
		UpdatedAt:      updated,
		Decision:       &Decision{PlanID: "7-1", PlanHash: "hash", Decision: DecisionApprove, Note: "go"},
		Verdict:        &history[1],
		VerdictHistory: history,
		VerifyRound:    2,
		AwaitText:      "restart nginx?",
		PlansCount:     1,
	}, `{"id":"7","state":"awaiting_reply","message":"Question: restart nginx?","updated_at":"2026-12-10T12:00:00Z","decision":{"plan_id":"7-1","plan_hash":"hash","decision":"approve","note":"go"},"verdict":{"round":2,"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""},"verdict_history":[{"round":1,"ok":false,"checks":[{"name":"nginx active","expected":"active","actual":"failed","pass":false}],"remarks":"down"},{"round":2,"ok":true,"checks":[{"name":"nginx active","expected":"active","actual":"active","pass":true}],"remarks":""}],"verify_round":2,"await_text":"restart nginx?","plans_count":1}`)
}

func TestVerdictAndCheckJSON(t *testing.T) {
	assertJSON(t, Verdict{
		Round:   1,
		OK:      false,
		Checks:  []Check{{Name: "nginx active", Expected: "active", Actual: "failed", Pass: false}},
		Remarks: "service down",
	}, `{"round":1,"ok":false,"checks":[{"name":"nginx active","expected":"active","actual":"failed","pass":false}],"remarks":"service down"}`)

	assertJSON(t, Check{
		Name:     "nginx active",
		Expected: "active",
		Actual:   "active",
		Pass:     true,
	}, `{"name":"nginx active","expected":"active","actual":"active","pass":true}`)
}

func TestHashActionsCoversContractFieldsOnly(t *testing.T) {
	actions := []Action{{
		Index:   1,
		Kind:    ActionKindCommand,
		Command: &CommandAction{Argv: []string{"systemctl", "restart", "nginx"}},
		Reason:  "r",
		Repeat:  2,
	}}
	got := HashActions(actions)
	want := sha256.Sum256([]byte(`[{"index":1,"kind":"command","command":{"argv":["systemctl","restart","nginx"]},"reason":"r","repeat":2}]`))
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("hash = %s, want %s", got, hex.EncodeToString(want[:]))
	}
	withPreview := append([]Action(nil), actions...)
	withPreview[0].Preview = Preview{
		Diff:          "--- a/x\n+++ b/x\n",
		Backup:        "/var/lib/agent/backups/7/1/1/original",
		RiskTags:      []string{"service_restart"},
		Preconditions: []Precondition{{Kind: "unit", Target: "nginx", Expected: "exists", OK: true}},
	}
	if HashActions(withPreview) != got {
		t.Fatal("preview must not change plan_hash")
	}
	if PlanID("7", 2) != "7-2" {
		t.Fatalf("plan id = %s", PlanID("7", 2))
	}
}

func TestScriptActionJSONHashAndOldTask(t *testing.T) {
	action := Action{
		Index:  1,
		Kind:   ActionKindScript,
		Script: &ScriptAction{Interpreter: "bash", Content: "uptime\n"},
		Reason: "check host",
		Repeat: 2,
	}
	assertJSON(t, action, `{"index":1,"kind":"script","script":{"interpreter":"bash","content":"uptime\n"},"reason":"check host","repeat":2,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"","risk_tags":null,"preconditions":null,"model_claims_mismatch":null}}`)

	base := HashActions([]Action{action})
	want := sha256.Sum256([]byte(`[{"index":1,"kind":"script","script":{"interpreter":"bash","content":"uptime\n"},"reason":"check host","repeat":2}]`))
	if base != hex.EncodeToString(want[:]) {
		t.Fatalf("script hash = %s, want %s", base, hex.EncodeToString(want[:]))
	}
	for _, changed := range []Action{
		func(a Action) Action { a.Script = &ScriptAction{Interpreter: "python3", Content: "update"}; return a }(action),
		func(a Action) Action { a.Script = &ScriptAction{Interpreter: "bash", Content: "date\n"}; return a }(action),
	} {
		if HashActions([]Action{changed}) == base {
			t.Fatal("script content/interpreter change must change plan_hash")
		}
	}

	var old Task
	if err := json.Unmarshal([]byte(`{"id":"7","text":"t","state":"investigating","message":"Investigating"}`), &old); err != nil {
		t.Fatal(err)
	}
	if len(old.WrittenPaths) != 0 {
		t.Fatalf("old task written_paths = %v", old.WrittenPaths)
	}
	withPaths := Task{ID: "7", WrittenPaths: []string{"/tmp/x"}}
	data, err := json.Marshal(withPaths)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"written_paths":["/tmp/x"]`) {
		t.Fatalf("task json = %s", data)
	}
}

func TestCommandLaunchBoundaryPreviewPreconditionsAndHash(t *testing.T) {
	action := Action{
		Index:   1,
		Kind:    ActionKindCommand,
		Command: &CommandAction{Argv: []string{"true"}},
		Reason:  "probe",
		Repeat:  1,
		Preview: Preview{
			ResolvedArgv: []string{"/usr/bin/true"},
			WritePaths:   []string{"/tmp/a", "/tmp/b"},
			Preconditions: []Precondition{
				{Kind: "binary_path", Target: "/usr/bin/true", Expected: "/usr/bin/true", OK: true},
				{Kind: "binary_sha256", Target: "/usr/bin/true", Expected: "abc", OK: true},
				{Kind: "binary_inode", Target: "/usr/bin/true", Expected: "1:2", OK: true},
				{Kind: "binary_mode", Target: "/usr/bin/true", Expected: "755", OK: true},
				{Kind: "writable", Target: "/tmp/a", Expected: "writable", OK: true, User: "postgres"},
			},
		},
	}
	raw, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"resolved_argv":["/usr/bin/true"]`,
		`"write_paths":["/tmp/a","/tmp/b"]`,
		`"user":"postgres"`,
		`"kind":"binary_path"`,
		`"kind":"writable"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("action JSON = %s, missing %s", raw, want)
		}
	}
	withoutUser := Precondition{Kind: "writable", Target: "/tmp/a", Expected: "writable", OK: true}
	raw, err = json.Marshal(withoutUser)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"user"`) {
		t.Fatalf("empty user must be omitted: %s", raw)
	}

	baseActions := []Action{{
		Index: 1, Kind: ActionKindCommand,
		Command: &CommandAction{Argv: []string{"true"}}, Reason: "probe", Repeat: 1,
	}}
	hash := HashActions(baseActions)
	withPreview := append([]Action(nil), baseActions...)
	withPreview[0].Preview = action.Preview
	if HashActions(withPreview) != hash {
		t.Fatal("resolved_argv/write_paths/preconditions must not change plan_hash")
	}

	var old Plan
	if err := json.Unmarshal([]byte(`{"id":"7-1","task":"7","summary":"s","risk":"low","actions":[{"index":1,"kind":"command","command":{"argv":["true"]},"repeat":1,"preview":{"diff":"","new_file":false,"size_before":0,"sha256_before":"","backup":"","rollback":"","risk_tags":[],"preconditions":[],"model_claims_mismatch":[]}}],"plan_hash":"h"}`), &old); err != nil {
		t.Fatal(err)
	}
	if len(old.Actions) != 1 || old.Actions[0].Preview.ResolvedArgv != nil || old.Actions[0].Preview.WritePaths != nil {
		t.Fatalf("old plan preview = %+v", old.Actions)
	}
	if got, err := json.Marshal(Preview{}); err != nil || strings.Contains(string(got), "resolved_argv") ||
		strings.Contains(string(got), "write_paths") {
		t.Fatalf("empty preview JSON = %s, err=%v", got, err)
	}
	if Risk("high").Valid() == false {
		t.Fatal("high risk must stay valid")
	}
}

func TestExecutionFactScriptEchoJSON(t *testing.T) {
	assertJSON(t, ExecutionFact{
		PlanID: "7-1", Index: 1, Kind: ActionKindScript,
		Script: &ExecutionScriptEcho{Interpreter: "bash", Size: 9, SHA256: "abc"},
		Repeat: 1, ExecutionsLimit: 1,
	}, `{"plan_id":"7-1","index":1,"kind":"script","script":{"interpreter":"bash","size":9,"sha256":"abc"},"repeat":1,"exit_code":0,"duration_ms":0,"executions_used":0,"executions_limit":1}`)

	commandFact := ExecutionFact{
		PlanID: "7-1", Index: 2, Kind: ActionKindCommand,
		Command: &CommandAction{Argv: []string{"ls"}},
		Repeat:  1, ExecutionsLimit: 1,
	}
	data, err := json.Marshal(commandFact)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"script"`) {
		t.Fatalf("command fact must omit script echo: %s", data)
	}

	var old ExecutionFact
	if err := json.Unmarshal([]byte(`{"plan_id":"7-1","index":1,"kind":"script","repeat":1,"exit_code":0}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Script != nil || old.Kind != ActionKindScript {
		t.Fatalf("old execution fact = %+v", old)
	}
}

func TestStatusViewOf(t *testing.T) {
	view := TaskView{
		ID:          "7",
		State:       string(StateAwaitingApproval),
		Message:     "Plan ready: 7-1 Fix nginx",
		UpdatedAt:   time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Plan:        samplePlan(),
		VerifyRound: 2,
	}
	assertJSON(t, StatusViewOf(view), `{"id":"7","state":"awaiting_approval","message":"Plan ready: 7-1 Fix nginx","plan_id":"7-1","plan_hash":"hash","risk":"high","verify_round":2}`)
	assertJSON(t, StatusViewOf(TaskView{ID: "8", State: string(StateInvestigating), Message: "Investigating: task 8 is in progress"}), `{"id":"8","state":"investigating","message":"Investigating: task 8 is in progress"}`)
}
