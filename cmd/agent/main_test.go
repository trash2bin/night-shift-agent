// main_test.go: разбор argv[0] для прямого вызова контрактных команд в контейнере.
package main

import (
	"reflect"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

func TestInvocationArgsDirectCommands(t *testing.T) {
	for _, mode := range []string{"ask", "status", "approve", "reject", "reply", "watch"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"/usr/local/bin/" + mode, "7", "text"}
			inv, err := config.ParseArgs(invocationArgs(args))
			if err != nil {
				t.Fatalf("ParseArgs: %v", err)
			}
			if inv.Mode != mode {
				t.Fatalf("mode = %q, want %q", inv.Mode, mode)
			}
			if want := []string{"7", "text"}; !reflect.DeepEqual(inv.Args, want) {
				t.Fatalf("args = %v, want %v", inv.Args, want)
			}
		})
	}
}

func TestInvocationArgsAgentFormUnchanged(t *testing.T) {
	inv, err := config.ParseArgs(invocationArgs([]string{"/usr/local/bin/agent", "ask", "hello"}))
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if inv.Mode != "ask" || !reflect.DeepEqual(inv.Args, []string{"hello"}) {
		t.Fatalf("invocation = %+v", inv)
	}
}

func TestInvocationArgsUnknownDirectNameFails(t *testing.T) {
	if _, err := config.ParseArgs(invocationArgs([]string{"/usr/local/bin/unknown"})); err == nil {
		t.Fatal("expected an error for an unknown direct command")
	}
}
