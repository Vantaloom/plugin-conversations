// Binary `vtl` is Vantaloom's pure-Go zero-CGO companion CLI for governed cross-machine execution,
// filesystem operations, session orchestration, interactive terminals, and artifact delivery (`L96 SH-9`).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
)

const usageText = `vtl — Vantaloom Governed Cross-Machine Companion CLI

Usage:
  vtl whoami
  vtl machine list [--json]
  vtl exec [-m <machine>] [-C <cwd>] [-t <sec>] [--bg] [--purpose <text>] [-c <cmd> | [--] <command...>]
  vtl proc output|input|kill [-m <machine>] ...
  vtl fs read|write|edit|ls|glob|grep|stat|cp ...
  vtl session list|events|send|create|fork ...
  vtl terminal list|open|read|write|close ...
  vtl artifact deliver [-m <machine>] [--name <title>] [--mime <mime_type>] [--summary <text>] <path>
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	os.Exit(runCLI(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

func runCLI(
	ctx context.Context,
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usageText)
		return 0
	}

	cli, err := newVtlClientFromEnv(getenv)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2
	}

	sub, rest := args[0], args[1:]
	switch sub {
	case "whoami":
		return cmdWhoami(ctx, cli, rest, stdout, stderr)
	case "machine", "machines":
		return cmdMachine(ctx, cli, rest, stdout, stderr)
	case "exec":
		return cmdExec(ctx, cli, rest, stdout, stderr)
	case "proc", "process":
		return cmdProc(ctx, cli, rest, stdin, stdout, stderr)
	case "fs":
		return cmdFS(ctx, cli, rest, stdin, stdout, stderr)
	case "session", "sessions":
		return cmdSession(ctx, cli, rest, stdout, stderr)
	case "terminal", "term":
		return cmdTerminal(ctx, cli, rest, stdin, stdout, stderr)
	case "artifact", "artifacts":
		return cmdArtifact(ctx, cli, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "vtl: unknown subcommand %q\n\n%s", sub, usageText)
		return 2
	}
}

func cmdWhoami(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	info, err := cli.whoami(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
		return 0
	}
	accessible := "none"
	if len(info.AccessibleMachines) > 0 {
		accessible = strings.Join(info.AccessibleMachines, ", ")
	}
	fmt.Fprintf(stdout, "session_id: %s\nmachine: %s\nos: %s\naccessible_machines: %s\n",
		info.ConversationID, info.MachineID, info.OS, accessible)
	return 0
}

func cmdMachine(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	action := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		rest = args[1:]
	}
	if action != "list" && action != "ls" {
		fmt.Fprintf(stderr, "vtl machine: unsupported action %q (expected 'list')\n", action)
		return 2
	}
	asJSON := false
	for _, a := range rest {
		if a == "--json" {
			asJSON = true
		}
	}
	info, err := cli.whoami(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info.Machines)
		return 0
	}
	for _, m := range info.Machines {
		status := "offline"
		if m.Online {
			status = "online"
		}
		selfTag := ""
		if m.IsSelf {
			selfTag = " (this machine)"
		}
		var mountStrs []string
		for _, mt := range m.Mounts {
			if mt.ReadOnly {
				mountStrs = append(mountStrs, mt.Path+" [ro]")
			} else {
				mountStrs = append(mountStrs, mt.Path)
			}
		}
		mounts := "none"
		if len(mountStrs) > 0 {
			mounts = strings.Join(mountStrs, "; ")
		}
		fmt.Fprintf(stdout, "%s%s · name=%q · os=%s · shell=%q · status=%s · mounts=%s\n",
			m.ID, selfTag, m.Name, m.OS, m.Shell, status, mounts)
	}
	return 0
}
