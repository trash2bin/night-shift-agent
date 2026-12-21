package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/trash2bin/night-shift-agent/internal/channel/cli"
	"github.com/trash2bin/night-shift-agent/internal/config"
	"github.com/trash2bin/night-shift-agent/internal/logging"
	"github.com/trash2bin/night-shift-agent/internal/sandbox"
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
	inv, err := config.ParseArgs(invocationArgs(os.Args))
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent: %v\n", err)
		os.Exit(2)
	}
	if inv.Mode == "help" {
		fmt.Print(usageText)
		return
	}
	switch inv.Mode {
	case "sandbox-child":
		os.Exit(sandbox.ChildMain(inv.Args))
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		cfgPath := config.ResolveConfigPath(inv.ConfigPath, os.LookupEnv)
		if err := runServe(ctx, cfgPath, logging.Default()); err != nil {
			fmt.Fprintf(os.Stderr, "agent: %v\n", err)
			os.Exit(1)
		}
		return
	}
	cfgPath := config.ResolveConfigPath(inv.ConfigPath, os.LookupEnv)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent: %v\n", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := cli.New(cfg.ControlSocket).Run(ctx, inv.Mode, inv.Args, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "agent: %v\n", err)
		os.Exit(1)
	}
}

func invocationArgs(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	mode := filepath.Base(argv[0])
	switch mode {
	case "ask", "status", "approve", "reject", "reply", "watch":
		out := make([]string, 0, len(argv))
		out = append(out, mode)
		out = append(out, argv[1:]...)
		return out
	default:
		return argv[1:]
	}
}
