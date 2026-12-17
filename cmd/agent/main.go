package main

import (
	"fmt"
	"os"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

const usageText = `usage: agent [--config <path>] <mode> [args...]

modes:
  serve                  run the task service daemon
  ask <text>             create a task
  status [<id>]          show task status
  approve <id> [<note>]  approve the pending plan
  reject <id> <reason>   reject the pending plan
  reply <id> <text>      answer the pending question
  watch <id>             follow task events

flags:
  --config <path>        JSON service config (default: $AGENT_CONFIG or /etc/agent/config.json)
  --sandbox-child        internal sandbox launcher
  -h, --help             show this help
`

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "-h" || os.Args[1] == "--help") {
		fmt.Print(usageText)
		return
	}
	inv, err := config.ParseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent: %v\n", err)
		os.Exit(2)
	}
	if inv.Mode == "help" {
		fmt.Print(usageText)
		return
	}
	fmt.Fprintf(os.Stderr, "agent: mode %q is not implemented yet\n", inv.Mode)
	os.Exit(2)
}
