package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSplitMachinePathSpecWindowsAndRemote(t *testing.T) {
	cases := []struct {
		in          string
		wantMachine string
		wantPath    string
	}{
		{`D:\Projects\Vantaloom-ui\README.md`, "", `D:\Projects\Vantaloom-ui\README.md`},
		{`C:/Users/dev/notes.txt`, "", `C:/Users/dev/notes.txt`},
		{`C:foo.txt`, "", `C:foo.txt`},
		{`file.txt:stream`, "", `file.txt:stream`},
		{`10:00.log`, "", `10:00.log`},
		{`/workspace/app/main.go`, "", `/workspace/app/main.go`},
		{`node-gpu-1:/workspace/app/main.go`, "node-gpu-1", `/workspace/app/main.go`},
		{`node-gpu-1:relative/sub.py`, "node-gpu-1", `relative/sub.py`},
		{`gpu_box:/var/log/app.log`, "gpu_box", `/var/log/app.log`},
		{`node-win-2:D:\repo\main.go`, "node-win-2", `D:\repo\main.go`},
		{`machine://node-gpu-1/workspace/app/main.go`, "node-gpu-1", `/workspace/app/main.go`},
		{`machine://node-win-2/D:/repo/main.go`, "node-win-2", `D:/repo/main.go`},
	}
	for _, tc := range cases {
		gotM, gotP := splitMachinePathSpec(tc.in)
		if gotM != tc.wantMachine || gotP != tc.wantPath {
			t.Errorf("splitMachinePathSpec(%q) = (%q, %q), want (%q, %q)", tc.in, gotM, gotP, tc.wantMachine, tc.wantPath)
		}
	}
}

func TestVtlCLIEndToEndLoopbackSubcommandsAndRevocation(t *testing.T) {
	const validToken = "tok-sess-12345"
	var mu sync.Mutex
	revoked := false
	rawPayload := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{0x00, 0x7f, 0xff, 0x0a, 0x0d}, 25000)...)
	files := map[string][]byte{
		"node-a::/src/hello.txt": []byte("hello\r\nacross machines\r\n"),
		"node-a::/src/image.png": rawPayload,
	}
	var calls []invokeRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isRevoked := revoked
		mu.Unlock()
		if isRevoked || r.Header.Get("Authorization") != "Bearer "+validToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/vtl/v1/whoami":
			_ = json.NewEncoder(w).Encode(whoamiResponse{
				ConversationID:     "conv-cli-1",
				MachineID:          "node-home",
				OS:                 "windows",
				AccessibleMachines: []string{"node-a", "node-b"},
				Machines: []machineInfo{
					{ID: "node-home", Name: "Workstation", OS: "windows", Shell: "pwsh", Online: true, IsSelf: true},
					{ID: "node-a", Name: "Linux A", OS: "linux", Shell: "bash", Online: true, Mounts: []machineMount{{Path: "/src"}}},
					{ID: "node-b", Name: "Linux B", OS: "linux", Shell: "bash", Online: true, Mounts: []machineMount{{Path: "/dst"}}},
				},
			})
		case "/vtl/v1/fs/stat":
			var req struct {
				Machine       string `json:"machine"`
				Path          string `json:"path"`
				ComputeSHA256 bool   `json:"computeSha256"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			data, ok := files[req.Machine+"::"+req.Path]
			mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(fsStatResponse{Exists: false})
				return
			}
			var sha string
			if req.ComputeSHA256 {
				sum := sha256.Sum256(data)
				sha = hex.EncodeToString(sum[:])
			}
			_ = json.NewEncoder(w).Encode(fsStatResponse{
				Exists: true,
				Entry: &fsEntry{
					Name:      "image.png",
					AbsPath:   req.Path,
					Type:      "file",
					SizeBytes: uint64(len(data)),
					Mode:      0o755,
				},
				SHA256Hex: sha,
			})
		case "/vtl/v1/fs/ls":
			var req struct {
				Machine string `json:"machine"`
				Path    string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(fsLsResponse{
				AbsPath: req.Path,
				Entries: []fsEntry{
					{Name: ".env", RelPath: ".env", Type: "file", SizeBytes: 42, Mode: 0o600},
					{Name: "bin", RelPath: "bin", Type: "directory", SizeBytes: 0, Mode: 0o755},
				},
			})
		case "/vtl/v1/fs/read":
			var req struct {
				Machine string `json:"machine"`
				Path    string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			data, ok := files[req.Machine+"::"+req.Path]
			mu.Unlock()
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		case "/vtl/v1/fs/write":
			var meta fsWriteMeta
			rawMeta, _ := base64.StdEncoding.DecodeString(r.Header.Get(headerVtlFSMetaB64))
			_ = json.Unmarshal(rawMeta, &meta)
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			sha := hex.EncodeToString(sum[:])
			mu.Lock()
			files[meta.Machine+"::"+meta.Path] = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(fsWriteResponse{
				ContentText: "wrote binary stream",
				AbsPath:     meta.Path,
				SizeBytes:   uint64(len(body)),
				SHA256Hex:   sha,
			})
		case "/vtl/v1/invoke":
			var req invokeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			calls = append(calls, req)
			mu.Unlock()

			machine, _ := req.Arguments["machine"].(string)
			switch req.ToolName {
			case "vantaloom_whoami":
				_ = json.NewEncoder(w).Encode(invokeResponse{ContentText: "session_id: conv-cli-1\nmachine: node-home\naccessible_machines: node-a, node-b"})
			case "vantaloom_exec":
				cmd, _ := req.Arguments["command"].(string)
				zero := 0
				snapBytes, _ := json.Marshal(map[string]any{
					"shellId":  machine + "::sh-1",
					"running":  false,
					"exitCode": &zero,
					"output":   "ran on " + machine + ": " + cmd + "\n",
				})
				_ = json.NewEncoder(w).Encode(invokeResponse{ContentText: string(snapBytes)})
			case "vantaloom_transfer_file":
				srcM, _ := req.Arguments["source_machine"].(string)
				srcP, _ := req.Arguments["source_path"].(string)
				dstM, _ := req.Arguments["target_machine"].(string)
				dstP, _ := req.Arguments["target_path"].(string)
				mu.Lock()
				blob := append([]byte(nil), files[srcM+"::"+srcP]...)
				files[dstM+"::"+dstP] = blob
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(invokeResponse{ContentText: "transferred binary file intact"})
			default:
				_ = json.NewEncoder(w).Encode(invokeResponse{ContentText: "ok:" + req.ToolName})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env := func(k string) string {
		switch k {
		case "VTL_SESSION_URL":
			return srv.URL
		case "VTL_SESSION_TOKEN":
			return validToken
		default:
			return ""
		}
	}
	runWithStdin := func(stdin io.Reader, args ...string) (int, []byte, string) {
		var out, errBuf bytes.Buffer
		code := runCLI(context.Background(), args, env, stdin, &out, &errBuf)
		return code, out.Bytes(), errBuf.String()
	}
	run := func(args ...string) (int, string, string) {
		code, out, errStr := runWithStdin(strings.NewReader(""), args...)
		return code, string(out), errStr
	}

	// 1. whoami & machine list
	if code, out, errStr := run("whoami"); code != 0 || !strings.Contains(out, "conv-cli-1") {
		t.Fatalf("whoami: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("machine", "list"); code != 0 || !strings.Contains(out, "node-a") || !strings.Contains(out, "Linux B") {
		t.Fatalf("machine list: code=%d out=%q err=%q", code, out, errStr)
	}

	// 2. exec: multi-arg quoting of spaces/metachars + `-c` verbatim command!
	if code, out, errStr := run("exec", "-m", "node-a", "-C", "/src", "--", "python", "-c", "print('hello; world')"); code != 0 ||
		strings.TrimSpace(out) != `ran on node-a: python -c "print('hello; world')"` {
		t.Fatalf("exec quoting: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("exec", "-m", "node-a", "-c", "ls -la | head -n 5"); code != 0 ||
		strings.TrimSpace(out) != "ran on node-a: ls -la | head -n 5" {
		t.Fatalf("exec -c: code=%d out=%q err=%q", code, out, errStr)
	}

	// 3. Raw binary stat / ls / read --raw / write / cp (>100 KiB PNG with \x00 & CRLF, zero pre-read calls!)
	if code, out, errStr := run("fs", "stat", "-m", "node-a", "--sha256", "/src/image.png"); code != 0 || !strings.Contains(out, "0755") {
		t.Fatalf("fs stat: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("fs", "ls", "-m", "node-a", "/src"); code != 0 || !strings.Contains(out, ".env") || !strings.Contains(out, "bin") {
		t.Fatalf("fs ls: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, rawOut, errStr := runWithStdin(strings.NewReader(""), "fs", "read", "--raw", "-m", "node-a", "/src/image.png"); code != 0 || !bytes.Equal(rawOut, rawPayload) {
		t.Fatalf("fs read --raw corrupted binary bytes: code=%d got=%d want=%d err=%q", code, len(rawOut), len(rawPayload), errStr)
	}
	if code, _, errStr := runWithStdin(bytes.NewReader(rawPayload), "fs", "write", "-m", "node-b", "/dst/streamed.png"); code != 0 {
		t.Fatalf("fs write binary stdin: code=%d err=%q", code, errStr)
	}
	if !bytes.Equal(files["node-b::/dst/streamed.png"], rawPayload) {
		t.Fatalf("streamed binary mismatch")
	}
	if code, out, errStr := run("fs", "cp", "node-a:/src/image.png", "node-b:/dst/copied.png"); code != 0 || !strings.Contains(out, "transferred") {
		t.Fatalf("fs cp: code=%d out=%q err=%q", code, out, errStr)
	}
	if !bytes.Equal(files["node-b::/dst/copied.png"], rawPayload) {
		t.Fatalf("copied binary mismatch")
	}
	mu.Lock()
	for _, c := range calls {
		if c.ToolName == "vantaloom_read_file" {
			t.Fatalf("unexpected fake pre-read vantaloom_read_file call during write/cp: %+v", c)
		}
	}
	mu.Unlock()

	// 4. proc input --eof (`close_stdin`) & artifact deliver `--name` -> `title`, `--mime` -> `mime_type`
	if code, _, errStr := run("proc", "input", "-m", "node-a", "--eof", "sh-1"); code != 0 {
		t.Fatalf("proc input --eof failed: code=%d err=%q", code, errStr)
	}
	if code, _, errStr := run("artifact", "deliver", "-m", "node-b", "--name", "Report PDF", "--mime", "application/pdf", "/dst/copied.png"); code != 0 {
		t.Fatalf("artifact deliver failed: code=%d err=%q", code, errStr)
	}
	mu.Lock()
	var sawCloseStdin, sawArtifactFields bool
	for _, c := range calls {
		if c.ToolName == "vantaloom_process_input" && c.Arguments["close_stdin"] == true {
			if _, hasDeadEOF := c.Arguments["eof"]; !hasDeadEOF {
				sawCloseStdin = true
			}
		}
		if c.ToolName == "vantaloom_deliver_artifact" && c.Arguments["title"] == "Report PDF" && c.Arguments["mime_type"] == "application/pdf" {
			sawArtifactFields = true
		}
	}
	mu.Unlock()
	if !sawCloseStdin {
		t.Fatalf("expected vantaloom_process_input with close_stdin=true")
	}
	if !sawArtifactFields {
		t.Fatalf("expected vantaloom_deliver_artifact with title & mime_type")
	}

	// 5. Revoking token immediately causes HTTP 401 failure!
	mu.Lock()
	revoked = true
	mu.Unlock()
	if code, _, errStr := run("whoami", "--json"); code == 0 || !strings.Contains(errStr, "401") {
		t.Fatalf("expected 401 after revocation, got code=%d err=%q", code, errStr)
	}
}
