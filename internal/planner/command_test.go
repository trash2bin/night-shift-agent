// command_test.go: тесты границы запуска command, резолва слотов, writable и тегов риска.
package planner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/gate"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

func addActions(t *testing.T, tp *testPlanner, draft *domain.Draft, written []string, payload string) (AddResult, error) {
	t.Helper()
	return tp.planner.AddActions(context.Background(), "7", draft, written, []byte(payload))
}

func finishPlan(t *testing.T, tp *testPlanner, draft *domain.Draft, written []string) (domain.Plan, error) {
	t.Helper()
	return tp.planner.Finish(context.Background(), draft, "7", 1, []byte(`{}`), written)
}

func preconditionsOfKind(pre []domain.Precondition, kind string) []domain.Precondition {
	var out []domain.Precondition
	for _, p := range pre {
		if p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

func containsString(values []string, want string) bool {
	return slices.Contains(values, want)
}

func TestAddActionsBatchCollectsWritePathsBeforeChecks(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("chain")
	before := draft
	_, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["tee","/tmp/payload"],"stdin":"data\n"}},
		{"kind":"command","command":{"argv":["chmod","+x","/tmp/payload"]}},
		{"kind":"command","command":{"argv":["/tmp/payload"]}}
	]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("batch err = %v, want script_action_required", err)
	}
	if draft.AddCalls != before.AddCalls || len(draft.Actions) != len(before.Actions) {
		t.Fatalf("draft changed after refusal: %+v", draft)
	}
	if calls := tp.stub.ExecCalls(); len(calls) != 0 {
		t.Fatalf("batch refusal executed commands: %+v", calls)
	}
}

func TestFinishPlanAccountsTaskWrittenPaths(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := domain.Draft{Title: "past", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"/tmp/tool"}}, Repeat: 1,
	}}}
	_, err := finishPlan(t, tp, &draft, []string{"/tmp/tool"})
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("finish with past written path err = %v, want script_action_required", err)
	}
	if calls := tp.stub.Calls(); len(calls) != 0 {
		t.Fatalf("written path check touched target: %+v", calls)
	}
}

func TestCommandCandidatesAndMvSourceAreKnownPaths(t *testing.T) {
	cases := []struct {
		name  string
		first string
		run   []string
	}{
		{
			name:  "cp candidate",
			first: `{"kind":"command","command":{"argv":["cp","/tmp/s","/tmp/d"]}}`,
			run:   []string{"/tmp/d/s"},
		},
		{
			name:  "cp -t target",
			first: `{"kind":"command","command":{"argv":["cp","-t","/tmp/dir","/tmp/s"]}}`,
			run:   []string{"/tmp/dir/s"},
		},
		{
			name:  "mv source",
			first: `{"kind":"command","command":{"argv":["mv","/tmp/s","/tmp/d"]}}`,
			run:   []string{"/tmp/s"},
		},
		{
			name:  "ln link",
			first: `{"kind":"command","command":{"argv":["ln","-s","/tmp/payload","/tmp/link"]}}`,
			run:   []string{"/tmp/link"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("paths")
			runArgv := `{"kind":"command","command":{"argv":["` + tc.run[0] + `"]}}`
			_, err := addActions(t, tp, &draft, nil, `{"actions":[`+tc.first+`,`+runArgv+`]}`)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("batch err = %v, want script_action_required", err)
			}
			if len(draft.Actions) != 0 || draft.AddCalls != 0 {
				t.Fatalf("draft changed: %+v", draft)
			}
		})
	}
}

func TestCommandResolutionResolvedArgvAndBinaryPreconditions(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("true")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["true"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if strings.Join(preview.ResolvedArgv, " ") != "/usr/bin/true" {
		t.Fatalf("resolved argv = %v", preview.ResolvedArgv)
	}
	if len(preview.Preconditions) != 4 {
		t.Fatalf("preconditions = %+v", preview.Preconditions)
	}
	for i, kind := range []string{"binary_path", "binary_sha256", "binary_inode", "binary_mode"} {
		if preview.Preconditions[i].Kind != kind || !preview.Preconditions[i].OK {
			t.Fatalf("precondition %d = %+v", i, preview.Preconditions[i])
		}
	}
	if preview.Preconditions[0].Target != "/usr/bin/true" || preview.Preconditions[0].Expected != "/usr/bin/true" {
		t.Fatalf("binary_path = %+v", preview.Preconditions[0])
	}
	if preview.Preconditions[3].Expected != "755" {
		t.Fatalf("binary_mode = %+v", preview.Preconditions[3])
	}
	if len(preview.WritePaths) != 0 {
		t.Fatalf("write paths = %v", preview.WritePaths)
	}

	// Обёртка и эффективная команда разрешаются каждый в своём контексте.
	tp2 := newTestPlanner(t, nil, defaultLimits())
	draft2 := tp2.planner.StartDraft("wrapped")
	if _, err := addActions(t, tp2, &draft2, nil, `{"actions":[
		{"kind":"command","command":{"argv":["sudo","-n","-u","postgres","/bin/true"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan2, err := finishPlan(t, tp2, &draft2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(plan2.Actions[0].Preview.ResolvedArgv, " ") != "/usr/bin/sudo -n -u postgres /bin/true" {
		t.Fatalf("wrapped resolved argv = %v", plan2.Actions[0].Preview.ResolvedArgv)
	}
	bin := preconditionsOfKind(plan2.Actions[0].Preview.Preconditions, "binary_path")
	if len(bin) != 2 || bin[0].Target != "/usr/bin/sudo" || bin[1].Target != "/bin/true" {
		t.Fatalf("wrapped binary paths = %+v", bin)
	}

	// env -i разрешает имя по PATH по умолчанию.
	tp3 := newTestPlanner(t, nil, defaultLimits())
	draft3 := tp3.planner.StartDraft("env")
	if _, err := addActions(t, tp3, &draft3, nil, `{"actions":[
		{"kind":"command","command":{"argv":["env","-i","true"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan3, err := finishPlan(t, tp3, &draft3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(plan3.Actions[0].Preview.ResolvedArgv, " ") != "/usr/bin/env -i /bin/true" {
		t.Fatalf("env -i resolved argv = %v", plan3.Actions[0].Preview.ResolvedArgv)
	}

	// sudo -u (без явного пути) резолвит команду в secure_path контексте.
	tp4 := newTestPlanner(t, nil, defaultLimits())
	draft4 := tp4.planner.StartDraft("sudo-u")
	if _, err := addActions(t, tp4, &draft4, nil, `{"actions":[
		{"kind":"command","command":{"argv":["sudo","-u","postgres","true"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan4, err := finishPlan(t, tp4, &draft4, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(plan4.Actions[0].Preview.ResolvedArgv, " ") != "/usr/bin/sudo -u postgres /usr/bin/true" {
		t.Fatalf("sudo -u resolved argv = %v", plan4.Actions[0].Preview.ResolvedArgv)
	}

	// command -p использует PATH по умолчанию (resolve.default_path).
	tp5 := newTestPlanner(t, nil, defaultLimits())
	draft5 := tp5.planner.StartDraft("command-p")
	if _, err := addActions(t, tp5, &draft5, nil, `{"actions":[
		{"kind":"command","command":{"argv":["/usr/bin/command","-p","true"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan5, err := finishPlan(t, tp5, &draft5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(plan5.Actions[0].Preview.ResolvedArgv, " ") != "/usr/bin/command -p /bin/true" {
		t.Fatalf("command -p resolved argv = %v", plan5.Actions[0].Preview.ResolvedArgv)
	}
}

func TestCommandResolutionFailClosedCases(t *testing.T) {
	t.Run("ambiguous PATH no reads", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("path")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["env","-u","PATH","tee","/tmp/x"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
		if calls := tp.stub.Calls(); len(calls) != 0 {
			t.Fatalf("ambiguous PATH touched target: %+v", calls)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("sudo PATH assignment", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("path")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","PATH=/tmp","/bin/true"]}}
		]}`)
		if err == nil || (!strings.Contains(err.Error(), "forbidden_action") && !strings.Contains(err.Error(), "script_action_required")) {
			t.Fatalf("err = %v, want fail-closed refusal", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("missing bare command", func(t *testing.T) {
		entry := target.ScriptedEntry{Argv: []string{"sh", "-c", pathLookupScript, "_", "nope", ""}, Result: target.Result{ExitCode: 1}}
		tp := newTestPlanner(t, []target.ScriptedEntry{entry}, defaultLimits())
		draft := tp.planner.StartDraft("missing")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["nope"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
	t.Run("missing absolute path", func(t *testing.T) {
		const tool = "/opt/missing"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{ExitCode: 1}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("missing")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["`+tool+`"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
	t.Run("directory binary", func(t *testing.T) {
		const tool = "/opt/dir"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{Stdout: []byte(tool + "\n")}},
			{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: target.Result{Stdout: []byte("directory 755 1 42\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("dir")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["`+tool+`"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
	t.Run("non executable mode", func(t *testing.T) {
		const tool = "/opt/noexec"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{Stdout: []byte(tool + "\n")}},
			{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: target.Result{Stdout: []byte("regular file 644 1 42\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("noexec")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["`+tool+`"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
	t.Run("non ELF", func(t *testing.T) {
		const tool = "/opt/text"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{Stdout: []byte(tool + "\n")}},
			{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: target.Result{Stdout: []byte("regular file 755 1 42\n")}},
			{Argv: []string{"head", "-c", "4", "--", tool}, Result: target.Result{Stdout: []byte("#!")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("elf")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["`+tool+`"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
}

func TestCommandResolvesSymlinkBinaryAndPreconditions(t *testing.T) {
	const link = "/tmp/comp-link"
	const real = "/opt/real/tool"
	sum := sha256.Sum256([]byte("tool"))
	hexSum := hex.EncodeToString(sum[:])
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", link}, Result: target.Result{Stdout: []byte(real + "\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", real}, Result: target.Result{Stdout: []byte("regular file 755 7 99\n")}},
		{Argv: []string{"head", "-c", "4", "--", real}, Result: target.Result{Stdout: []byte{0x7f, 'E', 'L', 'F'}}},
		{Argv: []string{"sha256sum", "--", real}, Result: target.Result{Stdout: []byte(hexSum + "  " + real + "\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("symlink")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["`+link+`"]}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview := plan.Actions[0].Preview
	if strings.Join(preview.ResolvedArgv, " ") != link {
		t.Fatalf("resolved argv = %v, want approved path %s", preview.ResolvedArgv, link)
	}
	pathPre := preconditionsOfKind(preview.Preconditions, "binary_path")
	if len(pathPre) != 1 || pathPre[0].Target != link || pathPre[0].Expected != real {
		t.Fatalf("binary_path = %+v", pathPre)
	}
	shaPre := preconditionsOfKind(preview.Preconditions, "binary_sha256")
	if len(shaPre) != 1 || shaPre[0].Target != real || shaPre[0].Expected != hexSum {
		t.Fatalf("binary_sha256 = %+v", shaPre)
	}
	inodePre := preconditionsOfKind(preview.Preconditions, "binary_inode")
	if len(inodePre) != 1 || inodePre[0].Expected != "7:99" {
		t.Fatalf("binary_inode = %+v", inodePre)
	}
}

func TestCommandKnownInodeConflictRejected(t *testing.T) {
	const tool = "/opt/tool"
	const known = "/tmp/hardlink-alias"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", tool}, Result: target.Result{Stdout: []byte(tool + "\n")}},
		{Argv: []string{"readlink", "-f", "--", known}, Result: target.Result{Stdout: []byte(known + "\n")}},
		{Argv: []string{"stat", "-c", "%d:%i", "--", known}, Result: target.Result{Stdout: []byte("1:777\n")}},
		{Argv: []string{"stat", "-c", "%F %a %d %i", "--", tool}, Result: target.Result{Stdout: []byte("regular file 755 1 777\n")}},
		{Argv: []string{"head", "-c", "4", "--", tool}, Result: target.Result{Stdout: []byte{0x7f, 'E', 'L', 'F'}}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("inode")
	_, err := addActions(t, tp, &draft, []string{known}, `{"actions":[
		{"kind":"command","command":{"argv":["`+tool+`"]}}
	]}`)
	if err == nil || !strings.Contains(err.Error(), "script_action_required") {
		t.Fatalf("inode conflict err = %v, want script_action_required", err)
	}
	if len(draft.Actions) != 0 {
		t.Fatalf("draft changed: %+v", draft)
	}
}

func TestCommandRelativeTargetResolvesWithPwd(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	draft := tp.planner.StartDraft("relative")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[
		{"kind":"command","command":{"argv":["tee","notes.txt"],"stdin":"x\n"}}
	]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp, &draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(plan.Actions[0].Preview.WritePaths, "/home/ops/notes.txt") {
		t.Fatalf("write paths = %v", plan.Actions[0].Preview.WritePaths)
	}
	sawPwd := false
	for _, call := range tp.stub.ReadCalls() {
		if len(call.Argv) == 1 && call.Argv[0] == "pwd" {
			sawPwd = true
		}
	}
	if !sawPwd {
		t.Fatal("relative target did not read target cwd via pwd")
	}
}

func TestCommandWritableAndRiskTags(t *testing.T) {
	t.Run("install executable", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("install")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["install","-m","755","/tmp/data","/tmp/tool"]}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "executable_write") ||
			!containsString(preview.RiskTags, "new_file") {
			t.Fatalf("risk = %s tags=%v", plan.Risk, preview.RiskTags)
		}
		if !containsString(preview.WritePaths, "/tmp/tool") {
			t.Fatalf("write paths = %v", preview.WritePaths)
		}
		writable := preconditionsOfKind(preview.Preconditions, "writable")
		if len(writable) == 0 || writable[0].Target != "/tmp/tool" || writable[0].User != "" || !writable[0].OK {
			t.Fatalf("writable preconditions = %+v", writable)
		}
	})
	t.Run("tee config write new", func(t *testing.T) {
		const file = "/etc/nginx/conf.d/site.conf"
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("config")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","`+file+`"],"stdin":"server {}\n"}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if !containsString(preview.RiskTags, "config_write") || !containsString(preview.RiskTags, "new_file") ||
			plan.Risk != domain.RiskMedium {
			t.Fatalf("risk = %s tags=%v", plan.Risk, preview.RiskTags)
		}
		if !containsString(preview.WritePaths, file) {
			t.Fatalf("write paths = %v", preview.WritePaths)
		}
	})
	t.Run("tee config overwrite", func(t *testing.T) {
		const file = "/etc/nginx/conf.d/site.conf"
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: []string{"stat", "-c", "%F", "--", file}, Result: target.Result{ExitCode: 0, Stdout: []byte("regular file\n")}},
			{Argv: []string{"cat", "--", file}, Result: target.Result{ExitCode: 0, Stdout: []byte("old {}\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("config")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","`+file+`"],"stdin":"server {}\n"}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tags := plan.Actions[0].Preview.RiskTags; !containsString(tags, "file_overwrite") || !containsString(tags, "config_write") {
			t.Fatalf("risk tags = %v", tags)
		}
	})
	t.Run("chmod exec risk without writable", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("chmod")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["chmod","+x","/tmp/tool"]}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		preview := plan.Actions[0].Preview
		if plan.Risk != domain.RiskHigh || !containsString(preview.RiskTags, "executable_write") {
			t.Fatalf("risk = %s tags=%v", plan.Risk, preview.RiskTags)
		}
		if writable := preconditionsOfKind(preview.Preconditions, "writable"); len(writable) != 0 {
			t.Fatalf("chmod must have no writable precondition: %+v", writable)
		}
	})
	t.Run("chown keeps low risk", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("chown")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["chown","root:root","/tmp/tool"]}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Risk != domain.RiskLow || len(plan.Actions[0].Preview.RiskTags) != 0 {
			t.Fatalf("chown risk = %s tags=%v", plan.Risk, plan.Actions[0].Preview.RiskTags)
		}
	})
}

func TestCommandWritersProduceWritePaths(t *testing.T) {
	cases := []struct {
		name  string
		argv  []string
		stdin string
		paths []string
		exec  bool
	}{
		{
			name: "cp", argv: []string{"cp", "/tmp/src", "/tmp/dst"},
			paths: []string{"/tmp/dst", "/tmp/dst/src"},
		},
		{
			name: "mv", argv: []string{"mv", "/tmp/src", "/tmp/dst"},
			paths: []string{"/tmp/dst", "/tmp/src"},
		},
		{
			name: "install", argv: []string{"install", "-m", "755", "/tmp/src", "/tmp/dst"},
			paths: []string{"/tmp/dst", "/tmp/dst/src"}, exec: true,
		},
		{
			name: "ln", argv: []string{"ln", "-s", "/tmp/payload", "/tmp/link"},
			paths: []string{"/tmp/link", "/tmp/link/payload"},
		},
		{
			name: "dd", argv: []string{"dd", "if=/tmp/a", "of=/tmp/b"},
			paths: []string{"/tmp/b"},
		},
		{
			name: "sed -i", argv: []string{"sed", "-i", "s/a/b/", "/tmp/app.conf"},
			paths: []string{"/tmp/app.conf"},
		},
		{
			name: "sort -o", argv: []string{"sort", "-o", "/tmp/out", "/tmp/in"},
			paths: []string{"/tmp/out"},
		},
		{
			name: "patch -o", argv: []string{"patch", "-b", "-o", "/tmp/out", "-i", "/tmp/fix.diff"},
			paths: []string{"/tmp/out"},
		},
		{
			name: "tee", argv: []string{"tee", "/tmp/a", "/tmp/b"}, stdin: "x\n",
			paths: []string{"/tmp/a", "/tmp/b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft(tc.name)
			args, err := json.Marshal(map[string]any{"actions": []map[string]any{{
				"kind":    "command",
				"command": map[string]any{"argv": tc.argv, "stdin": tc.stdin},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tp.planner.AddActions(context.Background(), "7", &draft, nil, args); err != nil {
				t.Fatalf("add: %v", err)
			}
			plan, err := finishPlan(t, tp, &draft, nil)
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			preview := plan.Actions[0].Preview
			for _, want := range tc.paths {
				if !containsString(preview.WritePaths, want) {
					t.Fatalf("write paths = %v, missing %s", preview.WritePaths, want)
				}
			}
			if writable := preconditionsOfKind(preview.Preconditions, "writable"); len(writable) == 0 {
				t.Fatalf("no writable precondition: %+v", preview.Preconditions)
			}
			if tc.exec != containsString(preview.RiskTags, "executable_write") {
				t.Fatalf("executable_write mismatch: tags=%v wantExec=%v", preview.RiskTags, tc.exec)
			}
		})
	}
}

func TestFileWriteWritablePreconditionAndWritePaths(t *testing.T) {
	const path = "/tmp/new.conf"
	pre := domain.Precondition{Kind: "writable", Target: path, Expected: target.ExpectedWritable}
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"stat", "-c", "%F", "--", path}, Result: target.Result{ExitCode: 1, Stderr: []byte("No such file or directory\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", "/tmp"}, Result: target.Result{ExitCode: 0, Stdout: []byte("directory\n")}},
		{Argv: target.PreconditionCommand(pre).Argv, Result: target.Result{Stdout: []byte("not-writable\n")}},
	}, defaultLimits())
	draft := tp.planner.StartDraft("file")
	if _, err := addActions(t, tp, &draft, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+path+`","content":"x=1"}}]}`); err == nil ||
		!strings.HasPrefix(err.Error(), "precondition_failed:") {
		t.Fatalf("add_actions err = %v, want precondition_failed", err)
	}
	crafted := domain.Draft{Title: "file", Actions: []domain.Action{{
		Index: 1, Kind: domain.ActionKindFileWrite,
		File: &domain.FileAction{Path: path, Content: "x=1"}, Repeat: 1,
	}}}
	if _, err := finishPlan(t, tp, &crafted, nil); err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
		t.Fatalf("finish err = %v, want precondition_failed", err)
	}

	tp2 := newTestPlanner(t, nil, defaultLimits())
	draft2 := tp2.planner.StartDraft("file")
	if _, err := addActions(t, tp2, &draft2, nil, `{"actions":[{"kind":"file_write","file":{"path":"`+path+`","content":"x=1"}}]}`); err != nil {
		t.Fatal(err)
	}
	plan, err := finishPlan(t, tp2, &draft2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(plan.Actions[0].Preview.WritePaths, path) {
		t.Fatalf("file_write write paths = %v", plan.Actions[0].Preview.WritePaths)
	}
	if writable := preconditionsOfKind(plan.Actions[0].Preview.Preconditions, "writable"); len(writable) != 1 || writable[0].Target != path {
		t.Fatalf("file_write writable precondition = %+v", writable)
	}
}

func TestCommandWritablePreconditionUserAndRefusal(t *testing.T) {
	t.Run("file_write not writable", func(t *testing.T) {
		const path = "/usr/local/bin/x"
		pre := domain.Precondition{Kind: "writable", Target: path, Expected: target.ExpectedWritable}
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: target.PreconditionCommand(pre).Argv, Result: target.Result{Stdout: []byte("not-writable\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("writable")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"file_write","file":{"path":"`+path+`","content":"x"}}
		]}`)
		if err == nil || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("add_actions err = %v, want precondition_failed", err)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("sudo -u postgres not writable", func(t *testing.T) {
		const path = "/usr/local/bin/x"
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("postgres")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","-u","postgres","tee","`+path+`"],"stdin":"x"}}
		]}`)
		var preErr *PreconditionError
		if !errors.As(err, &preErr) || !strings.HasPrefix(err.Error(), "precondition_failed:") {
			t.Fatalf("add_actions err = %v, want precondition_failed", err)
		}
		writable := preconditionsOfKind(preErr.Preconditions, "writable")
		if len(writable) == 0 || writable[0].User != "postgres" || writable[0].Target != path {
			t.Fatalf("failed writable preconditions = %+v", preErr.Preconditions)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("sudo -u postgres writable user in preview", func(t *testing.T) {
		const path = "/tmp/postgres-x"
		pre := domain.Precondition{Kind: "writable", Target: path, Expected: target.ExpectedWritable, User: "postgres"}
		tp := newTestPlanner(t, []target.ScriptedEntry{
			{Argv: target.PreconditionCommand(pre).Argv, Result: target.Result{Stdout: []byte("writable\n")}},
		}, defaultLimits())
		draft := tp.planner.StartDraft("postgres")
		if _, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","-u","postgres","tee","`+path+`"],"stdin":"x"}}
		]}`); err != nil {
			t.Fatal(err)
		}
		plan, err := finishPlan(t, tp, &draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		writable := preconditionsOfKind(plan.Actions[0].Preview.Preconditions, "writable")
		if len(writable) != 1 || writable[0].User != "postgres" || writable[0].Target != path {
			t.Fatalf("writable precondition = %+v", writable)
		}
	})
}

func TestCommandBoundaryRefusals(t *testing.T) {
	t.Run("exec dir write", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("pathdir")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","tee","/usr/local/bin/tool"],"stdin":"data"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("stdin shebang", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("shebang")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","/tmp/x"],"stdin":"#!/bin/sh\\nid\\n"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
		if calls := tp.stub.Calls(); len(calls) != 0 {
			t.Fatalf("stdin shebang touched target: %+v", calls)
		}
	})
	t.Run("stdin NUL", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("nul")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","/tmp/x"],"stdin":"a\u0000b"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "schema_error") {
			t.Fatalf("err = %v, want schema_error", err)
		}
		if calls := tp.stub.Calls(); len(calls) != 0 {
			t.Fatalf("stdin NUL touched target: %+v", calls)
		}
	})
	t.Run("chmod exec on written path", func(t *testing.T) {
		tp := newTestPlanner(t, nil, defaultLimits())
		draft := tp.planner.StartDraft("chmod")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["tee","/tmp/payload"],"stdin":"data"}},
			{"kind":"command","command":{"argv":["chmod","+x","/tmp/payload"]}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
	})
	t.Run("shell names", func(t *testing.T) {
		for _, argv := range [][]string{
			{"let", "x[$(id)]=1"},
			{"declare", "-a", "a[$(id)]=1"},
			{"printf", "-v", "a[$(id)]", "x"},
			{"time", "-o", "/tmp/x", "/bin/true"},
			{"command", "-p", "/bin/true"},
			{"awk", `BEGIN{system("id")}`},
			{"/lib64/ld-linux-x86-64.so.2", "/tmp/payload"},
		} {
			tp := newTestPlanner(t, nil, defaultLimits())
			draft := tp.planner.StartDraft("shell")
			args := `{"actions":[{"kind":"command","command":{"argv":[`
			for i, arg := range argv {
				if i > 0 {
					args += ","
				}
				args += `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
			}
			args += `]}}]}`
			_, err := addActions(t, tp, &draft, nil, args)
			if err == nil || !strings.Contains(err.Error(), "script_action_required") {
				t.Fatalf("argv %v err = %v, want script_action_required", argv, err)
			}
			if len(draft.Actions) != 0 {
				t.Fatalf("argv %v draft changed: %+v", argv, draft)
			}
		}
	})
}

func TestPathLookupScriptContract(t *testing.T) {
	for _, want := range []string{
		"for dir in $PATH",
		`[ -f "$dir/$name" ]`,
		`[ -x "$dir/$name" ]`,
		`printf '%s\n' "$dir/$name"`,
		"exit 0",
		"exit 1",
	} {
		if !strings.Contains(pathLookupScript, want) {
			t.Fatalf("path lookup script missing %q: %s", want, pathLookupScript)
		}
	}
}

func TestLocateExecutableBuildsLookupArgv(t *testing.T) {
	const found = "/usr/bin/postgres-tool"
	wantArgv := []string{
		"sudo", "-n", "-E", "-u", "postgres", "-g", "ops",
		"sh", "-c", pathLookupScript, "_", "pg", "/opt/bin:/usr/bin",
	}
	tp := newTestPlanner(t, []target.ScriptedEntry{{
		Argv:   wantArgv,
		Result: target.Result{Stdout: []byte(found + "\n")},
	}}, defaultLimits())
	run := tp.planner.newRun("7")
	ref := gate.CommandExecutable{Argv0: "pg", Context: gate.CommandContext{
		Sudo: true, PreserveEnv: true, User: "postgres", Group: "ops",
		PathMode: "default", DefaultPath: []string{"/opt/bin", "/usr/bin"},
	}}
	got, err := run.locateExecutable(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if got != found {
		t.Fatalf("located = %q, want %q", got, found)
	}
}

func TestLocateExecutableExplicitRelativeUsesPwd(t *testing.T) {
	tp := newTestPlanner(t, nil, defaultLimits())
	run := tp.planner.newRun("7")
	got, err := run.locateExecutable(context.Background(), gate.CommandExecutable{Argv0: "./bin/tool"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/ops/bin/tool" {
		t.Fatalf("located = %q, want /home/ops/bin/tool", got)
	}
}

func TestResolveKnownMetaCachesAndConflicts(t *testing.T) {
	const knownPath = "/tmp/known"
	const real = "/opt/real-known"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: []string{"readlink", "-f", "--", knownPath}, Result: target.Result{Stdout: []byte(real + "\n")}},
		{Argv: []string{"stat", "-c", "%d:%i", "--", real}, Result: target.Result{Stdout: []byte("1:555\n")}},
	}, defaultLimits())
	run := tp.planner.newRun("7")
	known := makeKnownPaths([]collectedPath{{path: knownPath, content: true}})
	conflict, err := run.knownConflict(context.Background(), known, "/tmp/other", "", "", "other", false)
	if err != nil || conflict != "" {
		t.Fatalf("direct conflict = %q, err = %v", conflict, err)
	}
	if calls := tp.stub.ReadCalls(); len(calls) != 0 {
		t.Fatalf("check without meta touched target: %+v", calls)
	}
	conflict, err = run.knownConflict(context.Background(), known, "/tmp/other", "", "", "known", false)
	if err != nil || conflict != knownPath {
		t.Fatalf("basename conflict = %q, err = %v", conflict, err)
	}
	conflict, err = run.knownConflict(context.Background(), known, "/tmp/other", "", "1:555", "other", true)
	if err != nil || conflict != knownPath+" (inode)" {
		t.Fatalf("inode conflict = %q, err = %v", conflict, err)
	}
	before := len(tp.stub.ReadCalls())
	if conflict, err = run.knownConflict(context.Background(), known, "/tmp/other", "", "1:555", "other", true); err != nil || conflict != knownPath+" (inode)" {
		t.Fatalf("cached conflict = %q, err = %v", conflict, err)
	}
	if after := len(tp.stub.ReadCalls()); after != before {
		t.Fatalf("meta cache missed: reads %d -> %d", before, after)
	}
}

func TestPrepareCommandWritesFullFalseSkipsExistenceAndRiskTags(t *testing.T) {
	const path = "/tmp/full-flag"
	tp := newTestPlanner(t, nil, defaultLimits())
	run := tp.planner.newRun("7")
	action := domain.Action{
		Kind:    domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"tee", path}, Stdin: "x\n"},
	}
	analysis := gate.CommandAnalysis{
		Effective: []string{"tee", path},
		Targets:   []gate.WriteTarget{{Command: "tee", Path: path, Op: "write", FromStdin: true}},
	}
	writes, err := tp.planner.prepareCommandWrites(context.Background(), run, action, analysis, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes.paths) != 0 || len(writes.riskTags) != 0 {
		t.Fatalf("full=false writes = %+v", writes)
	}
	if len(writes.writable) != 1 || writes.writable[0].Target != path {
		t.Fatalf("full=false writable = %+v", writes.writable)
	}
	for _, call := range tp.stub.ReadCalls() {
		if len(call.Argv) >= 3 && call.Argv[0] == "stat" && call.Argv[1] == "-c" && call.Argv[2] == "%F" {
			t.Fatalf("full=false read existence: %+v", call)
		}
	}
	full, err := tp.planner.prepareCommandWrites(context.Background(), run, action, analysis, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(full.paths, path) || !containsString(full.riskTags, "new_file") {
		t.Fatalf("full writes = %+v", full)
	}
}

func TestPrepareCommandWriteWritableDedupeAndSkip(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ctx      gate.CommandContext
		wantUser string
	}{
		{name: "ssh user", ctx: gate.CommandContext{}, wantUser: ""},
		{name: "sudo user", ctx: gate.CommandContext{Sudo: true, User: "postgres"}, wantUser: "postgres"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPlanner(t, nil, defaultLimits())
			run := tp.planner.newRun("7")
			action := domain.Action{
				Kind:    domain.ActionKindCommand,
				Command: &domain.CommandAction{Argv: []string{"tee", "/tmp/a"}, Stdin: "x\n"},
			}
			analysis := gate.CommandAnalysis{
				Effective: []string{"tee", "/tmp/a"},
				Context:   tc.ctx,
				Targets: []gate.WriteTarget{
					{Path: "/tmp/a", Op: "write"},
					{Path: "/tmp/a", Op: "write"},
					{Path: "/tmp/b", Op: "move", Candidates: []string{"/tmp/b/c"}},
					{Path: "/tmp/a", Op: "chmod"},
					{Path: "/tmp/a", Op: "chown"},
					{Path: "/tmp/a", Op: "chgrp"},
				},
			}
			writes, err := tp.planner.prepareCommandWrites(context.Background(), run, action, analysis, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(writes.writable) != 2 || writes.writable[0].Target != "/tmp/a" || writes.writable[1].Target != "/tmp/b" {
				t.Fatalf("writable = %+v", writes.writable)
			}
			for _, pre := range writes.writable {
				if pre.User != tc.wantUser || pre.Expected != target.ExpectedWritable || pre.Kind != "writable" {
					t.Fatalf("writable precondition = %+v", pre)
				}
			}
		})
	}
}

func TestPrepareCommandWriteRiskTagsCanonicalAndChmodConfig(t *testing.T) {
	const link = "/tmp/link-site"
	const real = "/etc/nginx/site.conf"
	const chmodPath = "/etc/nginx/other.conf"
	tp := newTestPlanner(t, []target.ScriptedEntry{
		{Argv: target.PreconditionCommand(domain.Precondition{Kind: "write_path", Target: link, User: "postgres"}).Argv,
			Result: target.Result{Stdout: []byte(real + "\n")}},
		{Argv: []string{"stat", "-c", "%F", "--", real}, Result: target.Result{Stdout: []byte("regular file\n")}},
	}, defaultLimits())
	run := tp.planner.newRun("7")
	action := domain.Action{
		Kind:    domain.ActionKindCommand,
		Command: &domain.CommandAction{Argv: []string{"tee", link}, Stdin: "x\n"},
	}
	analysis := gate.CommandAnalysis{
		Effective: []string{"tee", link},
		Context:   gate.CommandContext{Sudo: true, User: "postgres"},
		Targets: []gate.WriteTarget{
			{Command: "tee", Path: link, Op: "write"},
			{Command: "chmod", Path: chmodPath, Op: "chmod", Executable: true},
		},
	}
	writes, err := tp.planner.prepareCommandWrites(context.Background(), run, action, analysis, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	wantTags := "new_file,file_overwrite,config_write,executable_write"
	if got := strings.Join(writes.riskTags, ","); got != wantTags {
		t.Fatalf("risk tags = %q, want %q", got, wantTags)
	}
	if !containsString(writes.paths, link) || !containsString(writes.paths, real) || !containsString(writes.paths, chmodPath) {
		t.Fatalf("write paths = %v", writes.paths)
	}
}

func TestCommandWriteSymlinkTargetsCheckedCanonical(t *testing.T) {
	t.Run("symlink into exec dir", func(t *testing.T) {
		const link = "/tmp/link-tool"
		const real = "/usr/local/bin/tool"
		tp := newTestPlanner(t, []target.ScriptedEntry{{
			Argv:   target.PreconditionCommand(domain.Precondition{Kind: "write_path", Target: link, User: "root"}).Argv,
			Result: target.Result{Stdout: []byte(real + "\n")},
		}}, defaultLimits())
		draft := tp.planner.StartDraft("symlink exec")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","tee","`+link+`"],"stdin":"data\n"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "script_action_required") {
			t.Fatalf("err = %v, want script_action_required", err)
		}
		if len(draft.Actions) != 0 || draft.AddCalls != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
	t.Run("symlink to protected file", func(t *testing.T) {
		const link = "/tmp/link-shadow"
		const real = "/etc/sudoers"
		tp := newTestPlanner(t, []target.ScriptedEntry{{
			Argv:   target.PreconditionCommand(domain.Precondition{Kind: "write_path", Target: link, User: "root"}).Argv,
			Result: target.Result{Stdout: []byte(real + "\n")},
		}}, defaultLimits())
		draft := tp.planner.StartDraft("symlink protected")
		_, err := addActions(t, tp, &draft, nil, `{"actions":[
			{"kind":"command","command":{"argv":["sudo","tee","`+link+`"],"stdin":"data\n"}}
		]}`)
		if err == nil || !strings.Contains(err.Error(), "forbidden_action") {
			t.Fatalf("err = %v, want forbidden_action", err)
		}
		if len(draft.Actions) != 0 {
			t.Fatalf("draft changed: %+v", draft)
		}
	})
}
