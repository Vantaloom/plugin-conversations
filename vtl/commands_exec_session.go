package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

type repeatStrings []string

func (r *repeatStrings) String() string { return strings.Join(*r, ",") }
func (r *repeatStrings) Set(v string) error {
	*r = append(*r, v)
	return nil
}

func needsShellQuoting(arg string) bool {
	if arg == "" {
		return true
	}
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case ' ', '\t', '\n', '\r', '"', '\'', ';', '&', '|', '<', '>', '(', ')', '$', '`', '\\':
			return true
		}
	}
	return false
}

func quoteShellArg(arg string) string {
	if !needsShellQuoting(arg) {
		return arg
	}
	if arg == "" {
		return "''"
	}
	if !strings.Contains(arg, "'") {
		return "'" + arg + "'"
	}
	if !strings.ContainsAny(arg, "\"$`\\") {
		return `"` + arg + `"`
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func cmdExec(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	var machine, cwd, purpose, explicitCmd string
	var hasExplicitCmd bool
	var timeoutSec int
	var bg bool

	var cmdParts []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			cmdParts = append(cmdParts, args[i+1:]...)
			i = len(args)
		case (a == "-m" || a == "--machine") && i+1 < len(args):
			i++
			machine = args[i]
		case strings.HasPrefix(a, "-m="):
			machine = strings.TrimPrefix(a, "-m=")
		case strings.HasPrefix(a, "--machine="):
			machine = strings.TrimPrefix(a, "--machine=")
		case (a == "-C" || a == "--cwd") && i+1 < len(args):
			i++
			cwd = args[i]
		case strings.HasPrefix(a, "-C="):
			cwd = strings.TrimPrefix(a, "-C=")
		case strings.HasPrefix(a, "--cwd="):
			cwd = strings.TrimPrefix(a, "--cwd=")
		case (a == "-c" || a == "--command") && i+1 < len(args):
			i++
			explicitCmd = args[i]
			hasExplicitCmd = true
		case strings.HasPrefix(a, "-c="):
			explicitCmd = strings.TrimPrefix(a, "-c=")
			hasExplicitCmd = true
		case strings.HasPrefix(a, "--command="):
			explicitCmd = strings.TrimPrefix(a, "--command=")
			hasExplicitCmd = true
		case (a == "-t" || a == "--timeout") && i+1 < len(args):
			i++
			_, _ = fmt.Sscanf(args[i], "%d", &timeoutSec)
		case a == "--bg" || a == "--background":
			bg = true
		case a == "--purpose" && i+1 < len(args):
			i++
			purpose = args[i]
		default:
			cmdParts = append(cmdParts, args[i:]...)
			i = len(args)
		}
	}

	var cmdStr string
	switch {
	case hasExplicitCmd:
		if len(cmdParts) > 0 {
			fmt.Fprintln(stderr, "vtl exec: cannot combine -c <command> with trailing positional command arguments")
			return 2
		}
		cmdStr = explicitCmd
	case len(cmdParts) == 1:
		cmdStr = cmdParts[0]
	case len(cmdParts) > 1:
		quoted := make([]string, len(cmdParts))
		for i, part := range cmdParts {
			quoted[i] = quoteShellArg(part)
		}
		cmdStr = strings.Join(quoted, " ")
	}
	if strings.TrimSpace(cmdStr) == "" {
		fmt.Fprintln(stderr, "usage: vtl exec [-m <machine>] [-C <cwd>] [-t <sec>] [--bg] [-c <cmd> | [--] <command...>]")
		return 2
	}
	reqArgs := map[string]any{"command": cmdStr}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	if cwd != "" {
		reqArgs["cwd"] = cwd
	}
	if purpose != "" {
		reqArgs["purpose"] = purpose
	}
	if bg {
		reqArgs["background"] = true
	}
	if timeoutSec > 0 {
		reqArgs["timeout_ms"] = timeoutSec * 1000
	}
	res, err := cli.invoke(ctx, "vantaloom_exec", reqArgs)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if res.IsError {
		return printToolResult(res, stdout, stderr)
	}
	var snap struct {
		ShellID  string `json:"shellId"`
		Running  bool   `json:"running"`
		ExitCode *int   `json:"exitCode"`
		Output   string `json:"output"`
	}
	if json.Unmarshal([]byte(res.ContentText), &snap) == nil && snap.ShellID != "" {
		if bg || snap.Running {
			fmt.Fprintln(stdout, res.ContentText)
			return 0
		}
		if snap.Output != "" {
			if strings.HasSuffix(snap.Output, "\n") {
				fmt.Fprint(stdout, snap.Output)
			} else {
				fmt.Fprintln(stdout, snap.Output)
			}
		}
		if snap.ExitCode != nil && *snap.ExitCode != 0 {
			return *snap.ExitCode
		}
		return 0
	}
	return printToolResult(res, stdout, stderr)
}

func cmdProc(ctx context.Context, cli *vtlClient, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: vtl proc <output|input|kill> [-m <machine>] ...")
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "output", "out":
		fs := flag.NewFlagSet("vtl proc output", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		var offset, waitMs int
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.IntVar(&offset, "offset", 0, "byte offset")
		fs.IntVar(&waitMs, "wait", 0, "wait milliseconds")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl proc output [-m <machine>] [--offset <bytes>] [--wait <ms>] <shell_id>")
			}
			return 2
		}
		reqArgs := map[string]any{"shell_id": pos[0], "from_offset": offset, "wait_ms": waitMs}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_process_output", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "input", "in":
		fs := flag.NewFlagSet("vtl proc input", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		var eof bool
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.BoolVar(&eof, "eof", false, "close stdin after writing")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl proc input [-m <machine>] [--eof] <shell_id> [<text>]")
			}
			return 2
		}
		inputText := ""
		if len(pos) >= 2 {
			inputText = strings.Join(pos[1:], " ")
		} else if !eof {
			b, rErr := io.ReadAll(stdin)
			if rErr != nil {
				fmt.Fprintln(stderr, rErr.Error())
				return 1
			}
			inputText = string(b)
		}
		reqArgs := map[string]any{"shell_id": pos[0], "input": inputText, "close_stdin": eof}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_process_input", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "kill":
		fs := flag.NewFlagSet("vtl proc kill", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl proc kill [-m <machine>] <shell_id>")
			}
			return 2
		}
		reqArgs := map[string]any{"shell_id": pos[0]}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_process_kill", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "vtl proc: unknown action %q\n", op)
		return 2
	}
}

func cmdSession(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: vtl session <list|events|send|create|fork> ...")
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "ls":
		fs := flag.NewFlagSet("vtl session list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine, query, status, cursor string
		var archived bool
		var limit int
		fs.StringVar(&machine, "m", "", "target machine or *")
		fs.StringVar(&machine, "machine", "", "target machine or *")
		fs.StringVar(&query, "q", "", "query")
		fs.StringVar(&status, "status", "", "working|waiting|idle")
		fs.BoolVar(&archived, "archived", false, "include archived")
		fs.IntVar(&limit, "n", 0, "limit")
		fs.StringVar(&cursor, "cursor", "", "cursor")
		if _, err := parseFlagSetAllowInterspersed(fs, rest); err != nil {
			return 2
		}
		reqArgs := map[string]any{"include_archived": archived}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		if query != "" {
			reqArgs["query"] = query
		}
		if status != "" {
			reqArgs["status"] = status
		}
		if limit > 0 {
			reqArgs["limit"] = limit
		}
		if cursor != "" {
			reqArgs["cursor"] = cursor
		}
		res, err := cli.invoke(ctx, "vantaloom_session_list", reqArgs)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "events":
		fs := flag.NewFlagSet("vtl session events", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine, action, roundID, eventID, query string
		var tailRounds, offset, limit int
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.StringVar(&action, "action", "overview", "overview|round|event|search")
		fs.StringVar(&roundID, "round", "", "round_id")
		fs.StringVar(&eventID, "event", "", "event_id")
		fs.StringVar(&query, "q", "", "search query")
		fs.IntVar(&tailRounds, "tail", 0, "tail rounds")
		fs.IntVar(&offset, "offset", 0, "offset")
		fs.IntVar(&limit, "limit", 0, "limit")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil {
			return 2
		}
		reqArgs := map[string]any{"action": action}
		if len(pos) > 0 {
			reqArgs["session_id"] = pos[0]
		}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		if roundID != "" {
			reqArgs["round_id"] = roundID
		}
		if eventID != "" {
			reqArgs["event_id"] = eventID
		}
		if query != "" {
			reqArgs["query"] = query
		}
		if tailRounds > 0 {
			reqArgs["tail_rounds"] = tailRounds
		}
		if offset > 0 {
			reqArgs["offset"] = offset
		}
		if limit > 0 {
			reqArgs["limit"] = limit
		}
		res, invErr := cli.invoke(ctx, "vantaloom_session_events", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "send":
		fs := flag.NewFlagSet("vtl session send", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var machine string
		var notify bool
		fs.StringVar(&machine, "m", "", "target machine")
		fs.StringVar(&machine, "machine", "", "target machine")
		fs.BoolVar(&notify, "notify", false, "notify on response")
		pos, err := parseFlagSetAllowInterspersed(fs, rest)
		if err != nil || len(pos) < 1 {
			if err == nil {
				fmt.Fprintln(stderr, "usage: vtl session send [-m <machine>] [--notify] <session_id> [<message...>]")
			}
			return 2
		}
		reqArgs := map[string]any{"session_id": pos[0], "notify_on_response": notify}
		if len(pos) > 1 {
			reqArgs["message"] = strings.Join(pos[1:], " ")
		}
		if machine != "" {
			reqArgs["machine"] = machine
		}
		res, invErr := cli.invoke(ctx, "vantaloom_session_send", reqArgs)
		if invErr != nil {
			fmt.Fprintln(stderr, invErr.Error())
			return 1
		}
		return printToolResult(res, stdout, stderr)

	case "create":
		return cmdSessionCreate(ctx, cli, rest, stdout, stderr)
	case "fork":
		return cmdSessionFork(ctx, cli, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "vtl session: unknown action %q\n", op)
		return 2
	}
}
