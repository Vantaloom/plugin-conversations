package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func cmdFS(ctx context.Context, cli *vtlClient, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: vtl fs <read|write|edit|ls|glob|grep|stat|cp> [flags] ...")
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "read", "cat":
		return cmdFSRead(ctx, cli, rest, stdout, stderr)
	case "write":
		return cmdFSWrite(ctx, cli, rest, stdin, stdout, stderr)
	case "edit":
		return cmdFSEdit(ctx, cli, rest, stdout, stderr)
	case "ls", "list":
		return cmdFSLs(ctx, cli, rest, stdout, stderr)
	case "glob":
		return cmdFSGlob(ctx, cli, rest, stdout, stderr)
	case "grep":
		return cmdFSGrep(ctx, cli, rest, stdout, stderr)
	case "stat":
		return cmdFSStat(ctx, cli, rest, stdout, stderr)
	case "cp", "copy":
		return cmdFSCp(ctx, cli, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "vtl fs: unknown operation %q\n", op)
		return 2
	}
}

// parseFlagSetAllowInterspersed pulls flags cleanly even when callers put positional args before `-m <machine>`.
func parseFlagSetAllowInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs []string
	var posArgs []string
	takesValue := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
			takesValue["-"+f.Name] = true
			takesValue["--"+f.Name] = true
		}
	})
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flagArgs = append(flagArgs, a)
			if !strings.Contains(a, "=") && takesValue[a] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return append(fs.Args(), posArgs...), nil
}

func cmdFSRead(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs read", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine string
	var line, offset, limit, maxBytes int
	var raw bool
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.IntVar(&line, "line", 0, "1-based start line (text mode)")
	fs.IntVar(&offset, "offset", 0, "1-based start line (text mode) or byte offset (--raw)")
	fs.IntVar(&limit, "limit", 0, "max lines (text mode)")
	fs.IntVar(&maxBytes, "max-bytes", 0, "max bytes to stream (--raw)")
	fs.BoolVar(&raw, "raw", false, "stream raw unmodified binary/text bytes")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs read [-m <machine>] [--line <n>] [--limit <n>] [--raw] <path>")
		}
		return 2
	}
	m, p := splitMachinePathSpec(pos[0])
	if machine == "" {
		machine = m
	}
	if raw {
		if err := cli.fsStreamRead(ctx, machine, p, uint64(max(0, offset)), uint64(max(0, maxBytes)), stdout); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return 0
	}
	reqArgs := map[string]any{"path": p}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	startLine := line
	if startLine <= 0 && offset > 0 {
		startLine = offset
	}
	if startLine > 0 {
		reqArgs["line"] = startLine
	}
	if limit > 0 {
		reqArgs["limit"] = limit
	}
	res, invErr := cli.invoke(ctx, "vantaloom_read_file", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdFSWrite(ctx context.Context, cli *vtlClient, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs write", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, content, fromFile, modeStr string
	var hasContent bool
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.Func("content", "inline content to write", func(v string) error {
		content = v
		hasContent = true
		return nil
	})
	fs.StringVar(&fromFile, "from-file", "", "stream raw content from local file")
	fs.StringVar(&modeStr, "mode", "", "optional octal file permissions (e.g. 0755)")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs write [-m <machine>] [--mode <octal>] [--content <text> | --from-file <file>] <path>")
		}
		return 2
	}
	m, p := splitMachinePathSpec(pos[0])
	if machine == "" {
		machine = m
	}
	meta := fsWriteMeta{Machine: machine, Path: p}
	if strings.TrimSpace(modeStr) != "" {
		parsedMode, pErr := strconv.ParseUint(strings.TrimSpace(modeStr), 8, 32)
		if pErr != nil {
			fmt.Fprintf(stderr, "vtl fs write: invalid octal --mode %q: %v\n", modeStr, pErr)
			return 2
		}
		meta.Mode = uint32(parsedMode & 0o777)
	}

	var srcReader io.Reader
	if fromFile != "" {
		f, oErr := os.Open(fromFile)
		if oErr != nil {
			fmt.Fprintf(stderr, "vtl fs write: %v\n", oErr)
			return 1
		}
		defer f.Close()
		if st, sErr := f.Stat(); sErr == nil {
			meta.ExpectedSizeBytes = uint64(max(0, st.Size()))
			if meta.Mode == 0 {
				meta.Mode = uint32(st.Mode().Perm())
			}
		}
		srcReader = f
	} else if hasContent {
		meta.ExpectedSizeBytes = uint64(len(content))
		srcReader = strings.NewReader(content)
	} else if len(pos) >= 2 {
		meta.ExpectedSizeBytes = uint64(len(pos[1]))
		srcReader = strings.NewReader(pos[1])
	} else {
		srcReader = stdin
	}

	res, wErr := cli.fsStreamWrite(ctx, meta, srcReader)
	if wErr != nil {
		fmt.Fprintln(stderr, wErr.Error())
		return 1
	}
	return printToolResult(invokeResponse{
		ContentText: res.ContentText,
		IsError:     res.IsError,
		Changes:     res.Changes,
	}, stdout, stderr)
}

func cmdFSEdit(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs edit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, oldStr, newStr string
	var replaceAll bool
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.StringVar(&oldStr, "old", "", "exact text to replace")
	fs.StringVar(&newStr, "new", "", "replacement text")
	fs.BoolVar(&replaceAll, "all", false, "replace all occurrences")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 || oldStr == "" {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs edit [-m <machine>] --old <old> --new <new> [--all] <path>")
		}
		return 2
	}
	m, p := splitMachinePathSpec(pos[0])
	if machine == "" {
		machine = m
	}
	reqArgs := map[string]any{
		"path":        p,
		"old_string":  oldStr,
		"new_string":  newStr,
		"replace_all": replaceAll,
	}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	res, invErr := cli.invoke(ctx, "vantaloom_edit_file", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdFSLs(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine string
	var recursive, asJSON bool
	var maxEntries int
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.BoolVar(&recursive, "R", false, "recursive directory listing")
	fs.BoolVar(&recursive, "r", false, "recursive directory listing")
	fs.BoolVar(&recursive, "recursive", false, "recursive directory listing")
	fs.IntVar(&maxEntries, "max", 0, "max entries")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil {
		return 2
	}
	dir := ""
	if len(pos) > 0 {
		m, p := splitMachinePathSpec(pos[0])
		if machine == "" {
			machine = m
		}
		dir = p
	}
	res, lErr := cli.fsLs(ctx, machine, dir, recursive, uint32(max(0, maxEntries)))
	if lErr != nil {
		fmt.Fprintln(stderr, lErr.Error())
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	for _, e := range res.Entries {
		name := e.RelPath
		if name == "" {
			name = e.Name
		}
		if e.Type == "directory" && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		if e.IsSymlink && e.SymlinkTarget != "" {
			name += " -> " + e.SymlinkTarget
		}
		fmt.Fprintf(stdout, "%s\t0%03o\t%d\t%s\n", e.Type, e.Mode&0o777, e.SizeBytes, name)
	}
	if res.Truncated {
		fmt.Fprintln(stderr, "warning: directory listing truncated at max entries")
	}
	return 0
}
