// event_test.go: проверка схемы Event и правил валидации полей.
package journal

import (
	"testing"
	"time"
)

func fixedTs() time.Time {
	return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
}

func TestEventValidateSchema(t *testing.T) {
	valid := []Event{
		{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeTask, Content: "state=investigating"},
		{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypePlan, Content: "{}"},
		{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypeApproval, Content: "{}"},
		{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypeRejection, Content: "{}"},
		{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeQuestion, Content: "why"},
		{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypeReply, Content: "answer"},
		{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeCommand, Content: "ls", ExitCode: new(0)},
		{Ts: fixedTs(), Task: "7", Actor: ActorVerify, Type: TypeCommand, Content: "ls", ExitCode: new(1)},
		{Ts: fixedTs(), Task: "0", Actor: ActorWatcher, Type: TypeCommand, Content: "ss -ltnH", ExitCode: new(0)},
		{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeCommand, Content: "backup delete /x", ExitCode: new(0)},
		{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeCommand, Content: "stat -c %F /x", ExitCode: new(0), Preflight: true},
		{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeTask, Content: "state=investigating", Text: "Удали тестовых пользователей"},
		{Ts: fixedTs(), Task: "7", Actor: ActorVerify, Type: TypeVerify, Content: "{}"},
		{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeResult, Content: "{}"},
	}
	for i, ev := range valid {
		if err := ev.Validate(); err != nil {
			t.Errorf("valid event %d rejected: %v", i, err)
		}
	}

	invalid := []struct {
		name string
		ev   Event
	}{
		{"zero ts", Event{Task: "7", Actor: ActorSystem, Type: TypeTask, Content: "state=done"}},
		{"empty task", Event{Ts: fixedTs(), Task: "", Actor: ActorSystem, Type: TypeTask, Content: "x"}},
		{"non-decimal task", Event{Ts: fixedTs(), Task: "t7", Actor: ActorSystem, Type: TypeTask, Content: "x"}},
		{"unknown actor", Event{Ts: fixedTs(), Task: "7", Actor: "agent", Type: TypeTask, Content: "x"}},
		{"unknown type", Event{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: "event", Content: "x"}},
		{"wrong actor task", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeTask, Content: "x"}},
		{"wrong actor plan", Event{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypePlan, Content: "x"}},
		{"wrong actor approval", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeApproval, Content: "x"}},
		{"wrong actor question", Event{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypeQuestion, Content: "x"}},
		{"wrong actor command", Event{Ts: fixedTs(), Task: "7", Actor: ActorHuman, Type: TypeCommand, Content: "ls", ExitCode: new(0)}},
		{"wrong actor verify", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeVerify, Content: "x"}},
		{"wrong actor result", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeResult, Content: "x"}},
		{"command without exit_code", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeCommand, Content: "ls"}},
		{"exit_code on task", Event{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeTask, Content: "x", ExitCode: new(0)}},
		{"output on plan", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypePlan, Content: "{}", Output: "digest"}},
		{"output_file on verify", Event{Ts: fixedTs(), Task: "7", Actor: ActorVerify, Type: TypeVerify, Content: "{}", OutputFile: "/tmp/x"}},
		{"text on plan", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypePlan, Content: "{}", Text: "x"}},
		{"text on command", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypeCommand, Content: "ls", ExitCode: new(0), Text: "x"}},
		{"preflight on task", Event{Ts: fixedTs(), Task: "7", Actor: ActorSystem, Type: TypeTask, Content: "state=done", Preflight: true}},
		{"preflight on plan", Event{Ts: fixedTs(), Task: "7", Actor: ActorOps, Type: TypePlan, Content: "{}", Preflight: true}},
	}
	for _, tc := range invalid {
		if err := tc.ev.Validate(); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
	}
}

func TestLineBreaks(t *testing.T) {
	cases := map[string]string{
		"one line":           "one line",
		"a\nb":               "a b",
		"a\r\nb":             "a b",
		"a\n\nb":             "a  b",
		"trailing newline\n": "trailing newline ",
		"":                   "",
	}
	for in, want := range cases {
		if got := lineBreaks.Replace(in); got != want {
			t.Errorf("lineBreaks.Replace(%q) = %q, want %q", in, got, want)
		}
	}
}
