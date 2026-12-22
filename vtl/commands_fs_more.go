package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

func cmdFSGlob(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs glob", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, dir string
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.StringVar(&dir, "C", "", "optional subdirectory")
	fs.StringVar(&dir, "dir", "", "optional subdirectory")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs glob [-m <machine>] [-C <dir>] <pattern>")
		}
		return 2
	}
	reqArgs := map[string]any{"pattern": pos[0]}
	if dir != "" {
		reqArgs["dir"] = dir
	}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	res, invErr := cli.invoke(ctx, "vantaloom_glob", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdFSGrep(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs grep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine, include string
	var ignoreCase bool
	var contextLines, maxResults int
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.StringVar(&include, "glob", "", "filename glob filter")
	fs.StringVar(&include, "include", "", "filename glob filter")
	fs.BoolVar(&ignoreCase, "i", false, "case-insensitive")
	fs.IntVar(&contextLines, "C", 0, "context lines")
	fs.IntVar(&maxResults, "max", 0, "max results")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs grep [-m <machine>] [-i] [--glob <filter>] <pattern> [<path>]")
		}
		return 2
	}
	reqArgs := map[string]any{"pattern": pos[0]}
	if len(pos) >= 2 {
		m, p := splitMachinePathSpec(pos[1])
		if machine == "" {
			machine = m
		}
		reqArgs["path"] = p
	}
	if include != "" {
		reqArgs["include"] = include
	}
	if ignoreCase {
		reqArgs["case_insensitive"] = true
	}
	if contextLines > 0 {
		reqArgs["context_lines"] = contextLines
	}
	if maxResults > 0 {
		reqArgs["max_results"] = maxResults
	}
	if machine != "" {
		reqArgs["machine"] = machine
	}
	res, invErr := cli.invoke(ctx, "vantaloom_grep", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

func cmdFSStat(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs stat", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var machine string
	var computeSHA, asJSON bool
	fs.StringVar(&machine, "m", "", "target machine")
	fs.StringVar(&machine, "machine", "", "target machine")
	fs.BoolVar(&computeSHA, "sha256", false, "compute streaming SHA-256 digest")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) < 1 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs stat [-m <machine>] [--sha256] [--json] <path>")
		}
		return 2
	}
	m, p := splitMachinePathSpec(pos[0])
	if machine == "" {
		machine = m
	}
	res, sErr := cli.fsStat(ctx, machine, p, computeSHA)
	if sErr != nil {
		fmt.Fprintln(stderr, sErr.Error())
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		if !res.Exists {
			return 1
		}
		return 0
	}
	if !res.Exists || res.Entry == nil {
		fmt.Fprintf(stderr, "vtl fs stat: %s: no such file or directory\n", p)
		return 1
	}
	e := res.Entry
	fmt.Fprintf(stdout, "path: %s\ntype: %s\nbytes: %d\nmode: 0%03o\nmtime_ms: %d\n",
		e.AbsPath, e.Type, e.SizeBytes, e.Mode&0o777, e.MtimeUnixMs)
	if e.IsSymlink && e.SymlinkTarget != "" {
		fmt.Fprintf(stdout, "target: %s\n", e.SymlinkTarget)
	}
	if res.SHA256Hex != "" {
		fmt.Fprintf(stdout, "sha256: %s\n", res.SHA256Hex)
	}
	return 0
}

func cmdFSCp(ctx context.Context, cli *vtlClient, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vtl fs cp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var recursive bool
	fs.BoolVar(&recursive, "r", false, "recursive directory copy")
	fs.BoolVar(&recursive, "R", false, "recursive directory copy")
	fs.BoolVar(&recursive, "recursive", false, "recursive directory copy")
	pos, err := parseFlagSetAllowInterspersed(fs, args)
	if err != nil || len(pos) != 2 {
		if err == nil {
			fmt.Fprintln(stderr, "usage: vtl fs cp [-r] [srcMachine:]<src> [dstMachine:]<dst>")
		}
		return 2
	}
	srcMachine, srcPath := splitMachinePathSpec(pos[0])
	dstMachine, dstPath := splitMachinePathSpec(pos[1])
	if srcPath == "" || dstPath == "" {
		fmt.Fprintln(stderr, "vtl fs cp: source and destination paths must not be empty")
		return 2
	}

	reqArgs := map[string]any{
		"source_path": srcPath,
		"target_path": dstPath,
	}
	if srcMachine != "" {
		reqArgs["source_machine"] = srcMachine
	}
	if dstMachine != "" {
		reqArgs["target_machine"] = dstMachine
	}
	if recursive {
		reqArgs["recursive"] = true
	}
	res, invErr := cli.invoke(ctx, "vantaloom_transfer_file", reqArgs)
	if invErr != nil {
		fmt.Fprintln(stderr, invErr.Error())
		return 1
	}
	return printToolResult(res, stdout, stderr)
}

// splitMachinePathSpec splits `[machine:]path` or `machine://<machine>/<path>` safely:
// ONLY splits `<prefix>:<path>` when `<prefix>` is at least 2 chars of `[a-zA-Z0-9_-]` AND either:
//   - `<prefix>` starts with `node-` (canonical Vantaloom node ID), OR
//   - `<path>` starts with `/`, `\`, or `<Drive>:\` / `<Drive>:/` (explicit absolute path).
//
// This guarantees Windows drive-relative `C:foo.txt`, NTFS ADS `file.txt:stream`, and colon filenames `10:00.log`
// are NEVER misparsed as `<machine>:<path>`.
func splitMachinePathSpec(spec string) (machine, path string) {
	trimmed := strings.TrimSpace(spec)
	if strings.HasPrefix(strings.ToLower(trimmed), "machine://") {
		rest := trimmed[len("machine://"):]
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return rest, "/"
		}
		host := rest[:slash]
		p := rest[slash+1:]
		if len(p) >= 2 && isAlpha(p[0]) && p[1] == ':' {
			return host, p
		}
		return host, "/" + p
	}
	colon := strings.IndexByte(trimmed, ':')
	if colon < 2 {
		return "", trimmed
	}
	prefix := trimmed[:colon]
	rest := trimmed[colon+1:]
	if rest == "" || !isMachineTokenChars(prefix) {
		return "", trimmed
	}
	if strings.HasPrefix(strings.ToLower(prefix), "node-") && len(prefix) >= 6 {
		return prefix, rest
	}
	if rest[0] == '/' || rest[0] == '\\' || (len(rest) >= 3 && isAlpha(rest[0]) && rest[1] == ':' && (rest[2] == '\\' || rest[2] == '/')) {
		return prefix, rest
	}
	return "", trimmed
}

func isMachineTokenChars(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !isAlpha(b) && !(b >= '0' && b <= '9') && b != '-' && b != '_' {
			return false
		}
	}
	return len(s) >= 2
}

func isAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
