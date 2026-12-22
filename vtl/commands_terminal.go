package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
)

func cmdSessionCreate(ctx context.Context, cli *vtlClient, rest []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl session create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, title, agent, model string
	var folders, grantMachines repeatStrings
	var notify bool
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.StringVar(&title, "title", "", "session title")
	fs.StringVar(&agent, "agent", "", "agent runtime id")
	fs.StringVar(&model, "model", "", "active model id")
	fs.Var(&folders, "folder", "workspace folder (repeatable)")
	fs.Var(&grantMachines, "grant-machine", "accessible machine id (repeatable)")
	fs.BoolVar(&notify, "notify", false, "notify on response")
	pos, err := parseFlagSetAllowInterspersed(fs, rest)
	if err != nil {
		return 2
	}
	reqArgs := map[string]any{"notify_on_response": notify}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	if title != "" {
		reqArgs["title"] = title
	}
	if agent != "" {
		reqArgs["agent"] = agent
	}
	if model != "" {
		reqArgs["model"] = model
	}
	if len(folders) > 0 {
		reqArgs["folders"] = []string(folders)
	}
	if len(grantMachines) > 0 {
		reqArgs["accessible_machines"] = []string(grantMachines)
	}
	if len(pos) > 0 {
		reqArgs["message"] = strings.Join(pos, " ")
	}
	res, invErr := cli.invoke(ctx, "vantaloom_session_create", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdSessionFork(ctx context.Context, cli *vtlClient, rest []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl session fork", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, targetMachine, title string
	var keepLast int
	fs.StringVar(&machine, "m", "", "source machine")
	fs.StringVar(&machine, "machine", "", "source machine")
	fs.StringVar(&targetMachine, "target-machine", "", "destination machine")
	fs.StringVar(&title, "title", "", "new title")
	fs.IntVar(&keepLast, "keep-last", 0, "keep last N rounds")
	pos, err := parseFlagSetAllowInterspersed(fs, rest)
	if err != nil {
		return 2
	}
	reqArgs := map[string]any{}
	if len(pos) > 0 {
		reqArgs["session_id"] = pos[0]
	}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	if targetMachine != "" {
		reqArgs["target_machine"] = targetMachine
	}
	if title != "" {
		reqArgs["title"] = title
	}
	if keepLast > 0 {
		reqArgs["keep_last_n_rounds"] = keepLast
	}
	res, invErr := cli.invoke(ctx, "vantaloom_session_fork", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdTerminal(ctx context.Context, cli *vtlClient, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: vtl terminal <list|open|read|write|close> ...")
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "ls":
		fs := flag.NewFlagSet("vtl terminal list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		if _, err := parseFlagSetAllowInterspersed(fs, rest); err != nil {
			return 2
		}
		reqArgs := map[string]any{}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, err := cli.invoke(ctx, "vantaloom_terminal_list", reqArgs)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "open":
		fs := flag.NewFlagSet("vtl terminal open", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine, cwd, shell, name, command string
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.StringVar(&cwd, "C", "", "working directory")
		fs.StringVar(&shell, "shell", "", "shell id")
		fs.StringVar(&name, "name", "", "tab title")
		fs.StringVar(&command, "cmd", "", "startup command")
		if _, err := parseFlagSetAllowInterspersed(fs, rest); err != nil {
			return 2
		}
		reqArgs := map[string]any{}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		if cwd != "" {
			reqArgs["cwd"] = cwd
		}
		if shell != "" {
			reqArgs["shell"] = shell
		}
		if name != "" {
			reqArgs["name"] = name
		}
		if command != "" {
			reqArgs["command"] = command
		}
		res, err := cli.invoke(ctx, "vantaloom_terminal_open", reqArgs)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "read":
		fs := flag.NewFlagSet("vtl terminal read", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine, mode string
		var waitMs int
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.StringVar(&mode, "mode", "new", "new|screen|history")
		fs.IntVar(&waitMs, "wait", 0, "wait ms")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl terminal read [-m <machine>] [--mode <new|screen|history>] <terminal_id>")
			}
			return 2
		}
		reqArgs := map[string]any{"terminal_id": pos[0], "mode": mode, "wait_ms": waitMs}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_terminal_read", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "write":
		fs := flag.NewFlagSet("vtl terminal write", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		var submit bool
		var waitMs int
		var keys repeatStrings
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.BoolVar(&submit, "submit", false, "press Enter")
		fs.IntVar(&waitMs, "wait", 0, "wait ms")
		fs.Var(&keys, "key", "key name (repeatable)")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl terminal write [-m <machine>] [--submit] [--key <k>...] <terminal_id> [<input>]")
			}
			return 2
		}
		inputText := ""
		if len(pos) >= 2 {
			inputText = strings.Join(pos[1:], " ")
		} else if len(keys) == 0 && !submit {
			b, rErr := io.ReadAll(stdin)
			if rErr != nil {
				fmt.Fprintln(stderr, rErr.Error())
				return 1
			}
			inputText = string(b)
		}
		reqArgs := map[string]any{"terminal_id": pos[0], "input": inputText, "submit": submit}
		if len(keys) > 0 {
			reqArgs["keys"] = []string(keys)
		}
		if waitMs > 0 {
			reqArgs["wait_ms"] = waitMs
		}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_terminal_write", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "close":
		fs := flag.NewFlagSet("vtl terminal close", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl terminal close [-m <machine>] <terminal_id>")
			}
			return 2
		}
		reqArgs := map[string]any{"terminal_id": pos[0]}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_terminal_close", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "vtl terminal: unknown action %q\n", op)
		return 2
	}
}

func cmdArtifact(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "deliver" {
		fmt.Fprintln(stderr, "usage: vtl artifact deliver [-m <machine>] [--name <title>] [--mime <mime_type>] [--summary <text>] <path>")
		return 2
	}
	fs := flag.NewFlagSet("vtl artifact deliver", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, title, mimeType, summary string
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.StringVar(&title, "name", "", "artifact title")
	fs.StringVar(&title, "title", "", "artifact title")
	fs.StringVar(&mimeType, "mime", "", "artifact MIME type")
	fs.StringVar(&mimeType, "mime-type", "", "artifact MIME type")
	fs.StringVar(&summary, "summary", "", "artifact summary")
	pos, err := parseFlagSetAllowInterspersed(fs, args[1:])
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl artifact deliver [-m <machine>] [--name <title>] [--mime <mime_type>] [--summary <text>] <path>")
		}
		return 2
	}
	m, p := splitMachinePathSpec(pos[0])
	if machine == "" {
		machine = m
	}
	reqArgs := map[string]any{"path": p}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	if title != "" {
		reqArgs["title"] = title
	}
	if mimeType != "" {
		reqArgs["mime_type"] = mimeType
	}
	if summary != "" {
		reqArgs["summary"] = summary
	}
	res, invErr := cli.invoke(ctx, "vantaloom_deliver_artifact", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}
