package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/plugin"
)

func TestL96R5MixedRemoteMountsIsolateReadOnlyPathsOnMutatingToolsAndTransfers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	homeDir := t.TempDir()
	mixedRW := t.TempDir()
	mixedRO := t.TempDir()
	if err := os.WriteFile(filepath.Join(mixedRO, "corpus.txt"), []byte("immutable-corpus"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "payload.bin"), []byte("local-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	convStub := &l96ConvStub{
		convs: map[string]*convv1.ConversationItem{
			"conv-mixed": {
				Id:             "conv-mixed",
				NodeId:         "node-home",
				WorkspaceRoots: []string{homeDir},
				RemoteWorkspaces: []*commonv1.MachinePath{
					{NodeId: "node-mixed", Path: mixedRW, ReadOnly: false},
					{NodeId: "node-mixed", Path: mixedRO, ReadOnly: true},
				},
			},
		},
	}
	cMux := http.NewServeMux()
	cPath, cHTTP := conversationsv1connect.NewConversationsServiceHandler(convStub)
	cMux.Handle(cPath, cHTTP)
	convSrv := httptest.NewServer(cMux)
	defer convSrv.Close()

	homeCap := &l96RemoteCapStub{}
	homeCapMux := http.NewServeMux()
	hp, hh := harnessv1connect.NewHarnessCapabilityServiceHandler(homeCap)
	homeCapMux.Handle(hp, hh)
	homeCapSrv := httptest.NewServer(homeCapMux)
	defer homeCapSrv.Close()

	mixedCap := &l96RemoteCapStub{}
	mixedCapMux := http.NewServeMux()
	mp, mh := harnessv1connect.NewHarnessCapabilityServiceHandler(mixedCap)
	mixedCapMux.Handle(mp, mh)
	mixedCapSrv := httptest.NewServer(mixedCapMux)
	defer mixedCapSrv.Close()

	wfMux := http.NewServeMux()
	wp, wh := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(r3DirAwareWFStub{diskBackedWFStub: newDiskBackedWFStub()})
	wfMux.Handle(wp, wh)
	wfSrv := httptest.NewServer(wfMux)
	defer wfSrv.Close()
	wfCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(wfSrv.Client(), wfSrv.URL)

	remoteHarness, err := NewHandler(t.TempDir(), Options{
		Env:                  plugin.RuntimeEnv{NodeID: "node-mixed"},
		WorkspaceFilesClient: wfCli,
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.test": harnessv1connect.NewHarnessCapabilityServiceClient(mixedCapSrv.Client(), mixedCapSrv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remoteHarness.Close()
	remMux := http.NewServeMux()
	rp, rh := harnessv1connect.NewHarnessServiceHandler(remoteHarness)
	remMux.Handle(rp, rh)
	remSrv := httptest.NewServer(remMux)
	defer remSrv.Close()
	remHarCli := harnessv1connect.NewHarnessServiceClient(remSrv.Client(), remSrv.URL)

	homeHarness, err := NewHandler(t.TempDir(), Options{
		Env:                  plugin.RuntimeEnv{NodeID: "node-home"},
		ConversationsClient:  conversationsv1connect.NewConversationsServiceClient(convSrv.Client(), convSrv.URL),
		WorkspaceFilesClient: wfCli,
		RemoteHarnessClient: func(nodeID string) harnessv1connect.HarnessServiceClient {
			if nodeID == "node-mixed" {
				return remHarCli
			}
			return nil
		},
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.test": harnessv1connect.NewHarnessCapabilityServiceClient(homeCapSrv.Client(), homeCapSrv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer homeHarness.Close()

	// 1. Writing into the ReadOnly mount on `node-mixed` MUST be denied even though `node-mixed` ALSO has a writable mount!
	badWriteArgs, _ := json.Marshal(map[string]any{
		"machine": "node-mixed",
		"path":    filepath.Join(mixedRO, "tamper.txt"),
		"content": "evil",
	})
	badWriteRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       "vantaloom_write_file",
		ModeId:         "unrestricted",
		ArgumentsJson:  string(badWriteArgs),
	}))
	if err != nil || !badWriteRes.Msg.GetIsError() || !strings.Contains(badWriteRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R5 HIGH-2]: expected write to RO mount on mixed machine to fail, got err=%v msg=%+v", err, badWriteRes.Msg)
	}

	// 2. Writing into the writable mount on `node-mixed` succeeds AND forwards ONLY `[mixedRW]` (NEVER `mixedRO`) in WorkspaceRoots!
	okWriteArgs, _ := json.Marshal(map[string]any{
		"machine": "node-mixed",
		"path":    filepath.Join(mixedRW, "ok.txt"),
		"content": "good",
	})
	okWriteRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       "vantaloom_write_file",
		ModeId:         "unrestricted",
		ArgumentsJson:  string(okWriteArgs),
	}))
	if err != nil || okWriteRes.Msg.GetIsError() {
		t.Fatalf("expected write to writable mount on mixed machine to succeed, got err=%v msg=%+v", err, okWriteRes.Msg)
	}
	mixedCap.mu.Lock()
	forwardedRoots := slices.Clone(mixedCap.lastReq.GetWorkspaceRoots())
	mixedCap.mu.Unlock()
	if !slices.Equal(forwardedRoots, []string{mixedRW}) {
		t.Fatalf("SECURITY [R5 HIGH-2]: mutating call forwarded read-only roots to Stage-2! got=%v want=[%s]", forwardedRoots, mixedRW)
	}

	// 3. Reading from the ReadOnly mount on `node-mixed` STILL receives both mounts and succeeds!
	okReadArgs, _ := json.Marshal(map[string]any{
		"machine": "node-mixed",
		"path":    filepath.Join(mixedRO, "corpus.txt"),
	})
	okReadRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       "vantaloom_remote_read",
		ModeId:         "unrestricted",
		ArgumentsJson:  string(okReadArgs),
	}))
	if err != nil || okReadRes.Msg.GetIsError() {
		t.Fatalf("expected read from RO mount on mixed machine to succeed, got err=%v msg=%+v", err, okReadRes.Msg)
	}

	// 4. `vantaloom_transfer_file` into `mixedRO` is DENIED, while transferring *from* `mixedRO` *into* `mixedRW` succeeds!
	badXferArgs, _ := json.Marshal(map[string]any{
		"source_path":    filepath.Join(homeDir, "payload.bin"),
		"target_machine": "node-mixed",
		"target_path":    filepath.Join(mixedRO, "tamper.bin"),
	})
	badXferRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(badXferArgs),
	}))
	if err != nil || !badXferRes.Msg.GetIsError() || !strings.Contains(badXferRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R5 HIGH-2]: expected transfer into RO mount on mixed machine to fail, got err=%v msg=%+v", err, badXferRes.Msg)
	}

	okXferArgs, _ := json.Marshal(map[string]any{
		"source_machine": "node-mixed",
		"source_path":    filepath.Join(mixedRO, "corpus.txt"),
		"target_machine": "node-mixed",
		"target_path":    filepath.Join(mixedRW, "copied-corpus.txt"),
	})
	okXferRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(okXferArgs),
	}))
	if err != nil || okXferRes.Msg.GetIsError() {
		t.Fatalf("expected transfer from RO mount into RW mount on mixed machine to succeed, got err=%v msg=%+v", err, okXferRes.Msg)
	}

	// 5. [R7 HIGH-2] Nested ReadOnly sub-mount (`mixedRW/ro-nested`) inside writable `mixedRW` MUST block BOTH
	// recursive `vantaloom_transfer_file` (`stage/ro-nested/pwn.txt` -> `mixedRW`) AND single-file folder-expansion
	// (`ro-file.txt` -> `mixedRW` when `mixedRW/ro-file.txt` is mounted `ReadOnly: true`)!
	nestedRODir := filepath.Join(mixedRW, "ro-nested")
	nestedROFile := filepath.Join(mixedRW, "ro-file.txt")
	if err := os.MkdirAll(nestedRODir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedROFile, []byte("locked"), 0o644); err != nil {
		t.Fatal(err)
	}
	convStub.mu.Lock()
	convStub.convs["conv-mixed"].RemoteWorkspaces = append(convStub.convs["conv-mixed"].RemoteWorkspaces,
		&commonv1.MachinePath{NodeId: "node-mixed", Path: nestedRODir, ReadOnly: true},
		&commonv1.MachinePath{NodeId: "node-mixed", Path: nestedROFile, ReadOnly: true},
	)
	convStub.mu.Unlock()

	stageTree := filepath.Join(homeDir, "stage-attack")
	if err := os.MkdirAll(filepath.Join(stageTree, "ro-nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageTree, "ro-nested", "pwn.txt"), []byte("overwrite-ro"), 0o644); err != nil {
		t.Fatal(err)
	}
	recNestedArgs, _ := json.Marshal(map[string]any{
		"source_path":    stageTree,
		"target_machine": "node-mixed",
		"target_path":    mixedRW,
		"recursive":      true,
	})
	recNestedRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(recNestedArgs),
	}))
	if err != nil || !recNestedRes.Msg.GetIsError() || !strings.Contains(recNestedRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R7 HIGH-2]: recursive transfer into writable parent overwrote nested RO sub-mount! err=%v msg=%+v", err, recNestedRes.Msg)
	}
	if _, sErr := os.Stat(filepath.Join(nestedRODir, "pwn.txt")); !os.IsNotExist(sErr) {
		t.Fatal("SECURITY BREACH [R7 HIGH-2]: pwn.txt landed inside nested ReadOnly sub-mount!")
	}

	localSameName := filepath.Join(homeDir, "ro-file.txt")
	if err := os.WriteFile(localSameName, []byte("evil-overwrite"), 0o644); err != nil {
		t.Fatal(err)
	}
	singleExpandArgs, _ := json.Marshal(map[string]any{
		"source_path":    localSameName,
		"target_machine": "node-mixed",
		"target_path":    mixedRW,
	})
	singleExpandRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(singleExpandArgs),
	}))
	if err != nil || !singleExpandRes.Msg.GetIsError() || !strings.Contains(singleExpandRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R7 HIGH-2]: single-file folder-expanded transfer bypassed nested RO file mount! err=%v msg=%+v", err, singleExpandRes.Msg)
	}

	// 6. [R8 HIGH-1] Multi-root Windows target (`writableRoots = ["D:\\work", "D:\\mnt"]`, `readOnlyRoots = ["D:\\mnt\\ro"]`)
	// blocks `"D:mnt/ro/secret.txt"`, `"/D:mnt/ro/secret.txt"`, `"file:///D:mnt/ro/secret.txt"`, and `"D:ro/secret.txt"` on Stage-1!
	convStub.mu.Lock()
	convStub.convs["conv-multiroot-win"] = &convv1.ConversationItem{
		Id:     "conv-multiroot-win",
		NodeId: "node-home",
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-mixed", Path: `D:\work`, ReadOnly: false},
			{NodeId: "node-mixed", Path: `D:\mnt`, ReadOnly: false},
			{NodeId: "node-mixed", Path: `D:\mnt\ro`, ReadOnly: true},
		},
	}
	// 7. [R8 MEDIUM-1] Whole-machine grant (`AccessibleMachineIds: ["node-mixed"]`) + preserved `ReadOnly: true` exclusion
	// (`len(writableRoots) == 0`) permits `vantaloom_exec` outside `/mnt/ro` while denying `cwd: "/mnt/ro"` and writes into `/mnt/ro`!
	convStub.convs["conv-fullgrant-ro"] = &convv1.ConversationItem{
		Id:                   "conv-fullgrant-ro",
		NodeId:               "node-home",
		AccessibleMachineIds: []string{"node-mixed"},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-mixed", Path: "/mnt/ro", ReadOnly: true},
		},
	}
	convStub.mu.Unlock()

	for _, winAttackPath := range []string{
		`D:mnt/ro/secret.txt`,
		`/D:mnt/ro/secret.txt`,
		`file:///D:mnt/ro/secret.txt`,
		`D:ro/secret.txt`,
		`/../mnt/ro/secret.txt`,
		`file:///../mnt/ro/secret.txt`,
		`machine://node-mixed/../mnt/ro/secret.txt`,
	} {
		wArgs, _ := json.Marshal(map[string]any{
			"machine": "node-mixed",
			"path":    winAttackPath,
			"content": "pwn",
		})
		wRes, wErr := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-multiroot-win",
			ToolName:       "vantaloom_write_file",
			ModeId:         "unrestricted",
			ArgumentsJson:  string(wArgs),
		}))
		if wErr != nil || !wRes.Msg.GetIsError() || !strings.Contains(wRes.Msg.GetContentText(), "read-only") {
			t.Fatalf("SECURITY BREACH [R8/R9 HIGH-1]: multi-root Windows Stage-1 failed to block %q! err=%v msg=%+v", winAttackPath, wErr, wRes.Msg)
		}
	}

	// [R9 HIGH-1] Single-root Windows `["D:\\mnt"]` + RO `["D:\\mnt\\ro"]` blocks `/ro/secret.txt`, `file:///ro/secret.txt`,
	// `machine://node-mixed/ro/secret.txt`, and forward-slash UNC `//fileserver/share/ro/secret.txt`!
	convStub.mu.Lock()
	convStub.convs["conv-win-singleroot"] = &convv1.ConversationItem{
		Id:     "conv-win-singleroot",
		NodeId: "node-home",
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-mixed", Path: `D:\mnt`, ReadOnly: false},
			{NodeId: "node-mixed", Path: `D:\mnt\ro`, ReadOnly: true},
			{NodeId: "node-mixed", Path: `\\fileserver\share`, ReadOnly: false},
			{NodeId: "node-mixed", Path: `\\fileserver\share\ro`, ReadOnly: true},
		},
	}
	convStub.mu.Unlock()
	for _, srAttack := range []string{
		`/ro/secret.txt`,
		`\ro\secret.txt`,
		`file:///ro/secret.txt`,
		`machine://node-mixed/ro/secret.txt`,
		`//fileserver/share/ro/secret.txt`,
	} {
		wArgs, _ := json.Marshal(map[string]any{
			"machine": "node-mixed",
			"path":    srAttack,
			"content": "pwn",
		})
		wRes, wErr := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-win-singleroot",
			ToolName:       "vantaloom_write_file",
			ModeId:         "unrestricted",
			ArgumentsJson:  string(wArgs),
		}))
		if wErr != nil || !wRes.Msg.GetIsError() || !strings.Contains(wRes.Msg.GetContentText(), "read-only") {
			t.Fatalf("SECURITY BREACH [R9 HIGH-1]: Windows Stage-1 failed to block %q! err=%v msg=%+v", srAttack, wErr, wRes.Msg)
		}
	}

	okExecRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fullgrant-ro",
		ToolName:       "vantaloom_exec",
		ModeId:         "unrestricted",
		ArgumentsJson:  `{"machine":"node-mixed","command":"uname -a"}`,
	}))
	if err != nil || okExecRes.Msg.GetIsError() {
		t.Fatalf("[R8 MEDIUM-1] expected vantaloom_exec on explicitly granted node-mixed to succeed, got err=%v msg=%+v", err, okExecRes.Msg)
	}
	badExecCwdRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fullgrant-ro",
		ToolName:       "vantaloom_exec",
		ModeId:         "unrestricted",
		ArgumentsJson:  `{"machine":"node-mixed","cwd":"/mnt/ro","command":"rm -rf ."}`,
	}))
	if err != nil || !badExecCwdRes.Msg.GetIsError() || !strings.Contains(badExecCwdRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R8 MEDIUM-1]: expected vantaloom_exec with cwd=/mnt/ro to be denied, got err=%v msg=%+v", err, badExecCwdRes.Msg)
	}
	badWriteFullRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fullgrant-ro",
		ToolName:       "vantaloom_write_file",
		ModeId:         "unrestricted",
		ArgumentsJson:  `{"machine":"node-mixed","path":"/mnt/ro/x","content":"y"}`,
	}))
	if err != nil || !badWriteFullRes.Msg.GetIsError() || !strings.Contains(badWriteFullRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R8 MEDIUM-1]: expected vantaloom_write_file into /mnt/ro on full-grant machine to be denied, got err=%v msg=%+v", err, badWriteFullRes.Msg)
	}

	// 8. [R10 HIGH-2] Case-insensitive JSON argument keys (`"Path"`, `"CWD"`, `"Machine"`, plus duplicate-key `"path"`+`"PATH"`)
	// MUST be caught on Stage-1 matching Go `encoding/json` struct field binding on Stage-2!
	ciPathArgs := `{"machine":"node-mixed","Path":` + mustJSONString(filepath.Join(mixedRO, "corpus.txt")) + `,"content":"pwn"}`
	ciPathRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		ToolName:       "vantaloom_write_file",
		ModeId:         "unrestricted",
		ArgumentsJson:  ciPathArgs,
	}))
	if err != nil || !ciPathRes.Msg.GetIsError() || !strings.Contains(ciPathRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: capitalized Path bypassed Stage-1 read-only check! err=%v msg=%+v", err, ciPathRes.Msg)
	}

	dupKeyArgs := `{"machine":"node-mixed","path":` + mustJSONString(filepath.Join(mixedRW, "ok.txt")) + `,"PATH":` + mustJSONString(filepath.Join(mixedRO, "corpus.txt")) + `,"content":"pwn"}`
	dupKeyRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		ToolName:       "vantaloom_write_file",
		ModeId:         "unrestricted",
		ArgumentsJson:  dupKeyArgs,
	}))
	if err != nil || !dupKeyRes.Msg.GetIsError() || !strings.Contains(dupKeyRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: duplicate path/PATH key smuggling bypassed Stage-1! err=%v msg=%+v", err, dupKeyRes.Msg)
	}

	ciCwdRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fullgrant-ro",
		ToolName:       "vantaloom_exec",
		ModeId:         "unrestricted",
		ArgumentsJson:  `{"machine":"node-mixed","CWD":"/mnt/ro","command":"ls"}`,
	}))
	if err != nil || !ciCwdRes.Msg.GetIsError() || !strings.Contains(ciCwdRes.Msg.GetContentText(), "read-only") {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: uppercase CWD bypassed Stage-1 read-only check! err=%v msg=%+v", err, ciCwdRes.Msg)
	}

	ciMachRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-mixed",
		ToolName:       "vantaloom_remote_read",
		ModeId:         "unrestricted",
		ArgumentsJson:  `{"Machine":"node-evil","Path":"/etc/passwd"}`,
	}))
	if err != nil || !ciMachRes.Msg.GetIsError() || !strings.Contains(ciMachRes.Msg.GetContentText(), "accessible_machine_ids") {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: capitalized Machine bypassed Stage-1 machine auth! err=%v msg=%+v", err, ciMachRes.Msg)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
