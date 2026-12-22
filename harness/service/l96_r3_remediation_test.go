package service

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

type r3DirAwareWFStub struct {
	*diskBackedWFStub
}

func (d r3DirAwareWFStub) BeginWorkspaceBinaryUpload(ctx context.Context, req *connect.Request[wfv1.BeginWorkspaceBinaryUploadRequest]) (*connect.Response[wfv1.BeginWorkspaceBinaryUploadResponse], error) {
	if req.Msg.GetMode()&uint32(os.ModeDir) != 0 {
		abs, err := harness.ResolveSafePath(req.Msg.GetPath(), req.Msg.GetWorkspaceRoot(), req.Msg.GetWorkspaceRoots())
		if err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		}
		perm := fs.FileMode(req.Msg.GetMode() & 0o777)
		if perm == 0 {
			perm = 0o755
		}
		if err := os.MkdirAll(abs, perm); err != nil {
			return nil, err
		}
		return connect.NewResponse(&wfv1.BeginWorkspaceBinaryUploadResponse{UploadId: "", AbsPath: abs}), nil
	}
	return d.diskBackedWFStub.BeginWorkspaceBinaryUpload(ctx, req)
}

type r3AliasCapStub struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	called []string
}

func (s *r3AliasCapStub) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	ro := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	rw := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      "test.r3-aliases",
		PluginVersion: "1.0.0",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_read_file", RiskLevel: ro, ReadOnly: true},
			{Name: "vantaloom_remote_read", RiskLevel: ro, ReadOnly: true, RemoteMachinesOnly: true},
			{Name: "vantaloom_deliver_artifact", RiskLevel: ro, ReadOnly: true, CrossAgent: true},
			{Name: "vantaloom_grep", RiskLevel: ro, ReadOnly: true},
			{Name: "vantaloom_remote_search", RiskLevel: ro, ReadOnly: true, RemoteMachinesOnly: true},
			{Name: "vantaloom_write_file", RiskLevel: rw},
			{Name: "vantaloom_remote_write", RiskLevel: rw, RemoteMachinesOnly: true},
			{Name: "vantaloom_edit_file", RiskLevel: rw},
			{Name: "vantaloom_remote_edit", RiskLevel: rw, RemoteMachinesOnly: true},
		},
	}), nil
}

func (s *r3AliasCapStub) InvokeCapabilityTool(_ context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	s.called = append(s.called, req.Msg.GetToolName())
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: "ran:" + req.Msg.GetToolName()}), nil
}

func TestL96R3ReadOnlyPolicyRulesBackfillAliasesAndEmptyDirectoryTransfer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	capStub := &r3AliasCapStub{}
	capMux := http.NewServeMux()
	cp, ch := harnessv1connect.NewHarnessCapabilityServiceHandler(capStub)
	capMux.Handle(cp, ch)
	capSrv := httptest.NewServer(capMux)
	defer capSrv.Close()

	wsRoot := t.TempDir()
	wfMux := http.NewServeMux()
	wp, wh := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(r3DirAwareWFStub{diskBackedWFStub: newDiskBackedWFStub()})
	wfMux.Handle(wp, wh)
	wfSrv := httptest.NewServer(wfMux)
	defer wfSrv.Close()

	h, err := NewHandler(t.TempDir(), Options{
		Env:                  plugin.RuntimeEnv{NodeID: "node-home"},
		WorkspaceFilesClient: workspace_filesv1connect.NewWorkspaceFilesServiceClient(wfSrv.Client(), wfSrv.URL),
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.r3": harnessv1connect.NewHarnessCapabilityServiceClient(capSrv.Client(), capSrv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. [HIGH-2] Configure DENY rules on canonical tools (`vantaloom_read_file`, `vantaloom_grep`, `vantaloom_write_file`, `vantaloom_edit_file`).
	_, err = h.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			Rules: []*harnessv1.HarnessPolicyRule{
				{Id: "deny-read-dotenv", ToolPattern: "vantaloom_read_file", ArgumentRegex: `\.env`, Action: harnessv1.PolicyAction_POLICY_ACTION_DENY},
				{Id: "deny-grep-secrets", ToolPattern: "vantaloom_grep", ArgumentRegex: `PRIVATE_KEY`, Action: harnessv1.PolicyAction_POLICY_ACTION_DENY},
				{Id: "deny-write-lock", ToolPattern: "vantaloom_write_file", ArgumentRegex: `package-lock\.json`, Action: harnessv1.PolicyAction_POLICY_ACTION_DENY},
				{Id: "deny-edit-lock", ToolPattern: "vantaloom_edit_file", ArgumentRegex: `go\.sum`, Action: harnessv1.PolicyAction_POLICY_ACTION_DENY},
			},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		tool   string
		args   string
		ruleID string
	}{
		{"vantaloom_read_file", `{"path":"/ws/.env"}`, "deny-read-dotenv"},
		{"vantaloom_remote_read", `{"path":"/ws/.env"}`, "deny-read-dotenv"},
		{"vantaloom_deliver_artifact", `{"path":"/ws/.env"}`, "deny-read-dotenv"},
		{"vantaloom_grep", `{"pattern":"PRIVATE_KEY"}`, "deny-grep-secrets"},
		{"vantaloom_remote_search", `{"pattern":"PRIVATE_KEY"}`, "deny-grep-secrets"},
		{"vantaloom_remote_write", `{"path":"package-lock.json","content":"{}"}`, "deny-write-lock"},
		{"vantaloom_remote_edit", `{"path":"go.sum","old_string":"a","new_string":"b"}`, "deny-edit-lock"},
	}
	for _, tc := range cases {
		res, cErr := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-r3-pol",
			WorkspaceRoot:  wsRoot,
			WorkspaceRoots: []string{wsRoot},
			ToolName:       tc.tool,
			ModeId:         "unrestricted",
			ArgumentsJson:  tc.args,
		}))
		if cErr != nil {
			t.Fatalf("%s RPC error: %v", tc.tool, cErr)
		}
		if !res.Msg.GetIsError() || !strings.Contains(res.Msg.GetContentText(), tc.ruleID) {
			t.Fatalf("SECURITY [HIGH-2]: expected %s(%s) to be blocked by %s, got: %+v", tc.tool, tc.args, tc.ruleID, res.Msg)
		}
	}
	if len(capStub.called) != 0 {
		t.Fatalf("SECURITY [HIGH-2]: denied tool handler executed! called=%v", capStub.called)
	}

	// Non-matching ReadOnly call still executes without approval prompts.
	okRead, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-r3-pol",
		WorkspaceRoot:  wsRoot,
		WorkspaceRoots: []string{wsRoot},
		ToolName:       "vantaloom_read_file",
		ModeId:         "approval",
		ArgumentsJson:  `{"path":"/ws/README.md"}`,
	}))
	if err != nil || okRead.Msg.GetIsError() || okRead.Msg.GetContentText() != "ran:vantaloom_read_file" {
		t.Fatalf("expected non-denied ReadOnly tool to run normally, got err=%v msg=%+v", err, okRead.Msg)
	}

	// 2. [MEDIUM-3] Recursive `vantaloom_transfer_file` preserves BOTH a completely empty root directory AND nested empty subdirectories!
	if err := os.MkdirAll(filepath.Join(wsRoot, "completely-empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsRoot, "src-tree", "empty-leaf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsRoot, "src-tree", "non-empty", "nested-empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "src-tree", "non-empty", "hello.txt"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, pair := range [][2]string{{"completely-empty", "copied-empty"}, {"src-tree", "copied-tree"}} {
		args, _ := json.Marshal(map[string]any{
			"source_path": pair[0],
			"target_path": pair[1],
			"recursive":   true,
		})
		xRes, xErr := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-r3-empty-dirs",
			WorkspaceRoot:  wsRoot,
			WorkspaceRoots: []string{wsRoot},
			ToolName:       transferToolName,
			ModeId:         "unrestricted",
			ArgumentsJson:  string(args),
		}))
		if xErr != nil || xRes.Msg.GetIsError() {
			t.Fatalf("recursive transfer %s -> %s failed: err=%v msg=%s", pair[0], pair[1], xErr, xRes.Msg.GetContentText())
		}
	}

	for _, mustDir := range []string{
		filepath.Join(wsRoot, "copied-empty"),
		filepath.Join(wsRoot, "copied-tree", "empty-leaf"),
		filepath.Join(wsRoot, "copied-tree", "non-empty", "nested-empty"),
	} {
		st, sErr := os.Stat(mustDir)
		if sErr != nil || !st.IsDir() {
			t.Fatalf("[MEDIUM-3] expected empty directory %s preserved on target, got err=%v st=%v", mustDir, sErr, st)
		}
	}
	if got, rErr := os.ReadFile(filepath.Join(wsRoot, "copied-tree", "non-empty", "hello.txt")); rErr != nil || string(got) != "kept\n" {
		t.Fatalf("expected file inside tree copied intact, got err=%v content=%q", rErr, string(got))
	}

	// 3. [R4 HIGH-3] Home-node `vantaloom_read_file` DENY rule on `\.env` MUST ALSO block `vantaloom_transfer_file`
	// from reading/exfiltrating `.env` to another path!
	if err := os.WriteFile(filepath.Join(wsRoot, ".env"), []byte("SUPER_SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exfilArgs, _ := json.Marshal(map[string]any{
		"source_path": ".env",
		"target_path": "exfil-copy.txt",
	})
	exfilRes, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-r4-exfil",
		WorkspaceRoot:  wsRoot,
		WorkspaceRoots: []string{wsRoot},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(exfilArgs),
	}))
	if err != nil {
		t.Fatalf("CallCapabilityTool(vantaloom_transfer_file .env) RPC error: %v", err)
	}
	if !exfilRes.Msg.GetIsError() || !strings.Contains(exfilRes.Msg.GetContentText(), "deny-read-dotenv") {
		t.Fatalf("SECURITY BREACH [R4 HIGH-3]: expected vantaloom_transfer_file reading .env to be blocked by deny-read-dotenv, got: %+v", exfilRes.Msg)
	}
	if _, sErr := os.Stat(filepath.Join(wsRoot, "exfil-copy.txt")); !os.IsNotExist(sErr) {
		t.Fatal("SECURITY BREACH [R4 HIGH-3]: exfil-copy.txt was written despite vantaloom_read_file DENY rule!")
	}
}
