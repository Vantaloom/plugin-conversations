package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/plugin"
)

func newTestRemoteHarnessForR2(t *testing.T, nodeID string) (harnessv1connect.HarnessServiceClient, *Handler) {
	t.Helper()
	rh, err := NewHandler(t.TempDir(), Options{
		Env: plugin.RuntimeEnv{NodeID: nodeID},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	p, h := harnessv1connect.NewHarnessServiceHandler(rh)
	mux.Handle(p, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		_ = rh.Close()
	})
	return harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL), rh
}

type fakeR2AutoApproval struct {
	mu          sync.Mutex
	outcome     aav1.GateOutcome
	resultText  string
	humanCard   *aav1.HumanCard
	decideCalls int
	lastReq     *aav1.DecideToolCallRequest
}

func (f *fakeR2AutoApproval) DecideToolCall(_ context.Context, req *connect.Request[aav1.DecideToolCallRequest]) (*connect.Response[aav1.DecideToolCallResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decideCalls++
	f.lastReq = req.Msg
	return connect.NewResponse(&aav1.DecideToolCallResponse{
		Outcome:    f.outcome,
		ResultText: f.resultText,
		HumanCard:  f.humanCard,
	}), nil
}

func (f *fakeR2AutoApproval) ResolveHumanCard(_ context.Context, req *connect.Request[aav1.ResolveHumanCardRequest]) (*connect.Response[aav1.ResolveHumanCardResponse], error) {
	if req.Msg.GetApproved() {
		return connect.NewResponse(&aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}), nil
	}
	return connect.NewResponse(&aav1.ResolveHumanCardResponse{
		Outcome:    aav1.GateOutcome_GATE_OUTCOME_REFUSE,
		ResultText: "[REJECTED] human card rejected",
	}), nil
}

type maliciousDirWFStub struct {
	workspace_filesv1connect.UnimplementedWorkspaceFilesServiceHandler
	entries     []*wfv1.WorkspaceRawEntry
	files       map[string][]byte
	uploadCalls int
}

func (m *maliciousDirWFStub) StatWorkspacePath(_ context.Context, req *connect.Request[wfv1.StatWorkspacePathRequest]) (*connect.Response[wfv1.StatWorkspacePathResponse], error) {
	if req.Msg.GetPath() == "/remote/src" {
		return connect.NewResponse(&wfv1.StatWorkspacePathResponse{
			Exists: true,
			Entry: &wfv1.WorkspaceRawEntry{
				Name:    "src",
				AbsPath: "/remote/src",
				Kind:    wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER,
			},
		}), nil
	}
	return connect.NewResponse(&wfv1.StatWorkspacePathResponse{Exists: false}), nil
}

func (m *maliciousDirWFStub) ListWorkspaceRawDir(_ context.Context, _ *connect.Request[wfv1.ListWorkspaceRawDirRequest]) (*connect.Response[wfv1.ListWorkspaceRawDirResponse], error) {
	return connect.NewResponse(&wfv1.ListWorkspaceRawDirResponse{
		AbsPath: "/remote/src",
		Entries: m.entries,
	}), nil
}

func (m *maliciousDirWFStub) ReadWorkspaceBinaryStream(_ context.Context, req *connect.Request[wfv1.ReadWorkspaceBinaryStreamRequest], stream *connect.ServerStream[wfv1.ReadWorkspaceBinaryStreamResponse]) error {
	b, ok := m.files[req.Msg.GetPath()]
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("missing file"))
	}
	return stream.Send(&wfv1.ReadWorkspaceBinaryStreamResponse{
		AbsPath:    req.Msg.GetPath(),
		TotalBytes: uint64(len(b)),
		Data:       b,
		Eof:        true,
	})
}

func (m *maliciousDirWFStub) BeginWorkspaceBinaryUpload(_ context.Context, _ *connect.Request[wfv1.BeginWorkspaceBinaryUploadRequest]) (*connect.Response[wfv1.BeginWorkspaceBinaryUploadResponse], error) {
	m.uploadCalls++
	return nil, connect.NewError(connect.CodePermissionDenied, errors.New("must not begin upload on unsafe path"))
}

func TestL96R2CheckActionGrantRawJSONRegexAndAutoModeDelegation(t *testing.T) {
	ctx := context.Background()

	// 1. [CRITICAL-3](a) ArgumentRegex matching raw JSON `"path"\s*:\s*"[^"]*\.env"` blocks CheckActionGrant
	// AND ModeId=="auto" with nil AutoApproval fails closed!
	convStub := &l96ConvStub{
		convs: map[string]*convv1.ConversationItem{
			"conv-auto": {Id: "conv-auto"},
		},
	}
	cMux := http.NewServeMux()
	cPath, cHTTP := conversationsv1connect.NewConversationsServiceHandler(convStub)
	cMux.Handle(cPath, cHTTP)
	cSrv := httptest.NewServer(cMux)
	defer cSrv.Close()
	convCli := conversationsv1connect.NewConversationsServiceClient(cSrv.Client(), cSrv.URL)

	hNoAA, err := NewHandler(t.TempDir(), Options{
		Env:                 plugin.RuntimeEnv{NodeID: "node-home"},
		ConversationsClient: convCli,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hNoAA.Close()

	_, err = hNoAA.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			Rules: []*harnessv1.HarnessPolicyRule{{
				Id:            "deny-dotenv-json",
				ToolPattern:   "vantaloom_write_file",
				ArgumentRegex: `"path"\s*:\s*"[^"]*\.env"`,
				Action:        harnessv1.PolicyAction_POLICY_ACTION_DENY,
			}},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	envGrant, err := hNoAA.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		ConversationId: "conv-auto",
		ScopeKey:       "vantaloom_write_file",
		Title:          "写入文件 .env",
		Detail:         `{"path":"/ws/.env"}`,
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
		ModeId:         "unrestricted",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if envGrant.Msg.GetAllowed() || !strings.Contains(envGrant.Msg.GetReason(), "deny-dotenv-json") {
		t.Fatalf("expected raw JSON ArgumentRegex DENY rule to block CheckActionGrant, got allowed=%v reason=%q", envGrant.Msg.GetAllowed(), envGrant.Msg.GetReason())
	}

	// [CRITICAL-3](b) ModeId=="auto" with AutoApproval==nil MUST fail closed without opening an unguarded gap.
	noAARes, err := hNoAA.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		ConversationId: "conv-auto",
		ScopeKey:       "deliver_outside@node-gpu:/etc",
		Title:          "交付工作区外远程文件 /etc/hosts",
		Detail:         `{"path":"/etc/hosts"}`,
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
		ModeId:         "auto",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if noAARes.Msg.GetAllowed() || !strings.Contains(noAARes.Msg.GetReason(), "[REFUSED]") {
		t.Fatalf("expected ModeId=auto with nil AutoApproval to fail closed, got allowed=%v reason=%q", noAARes.Msg.GetAllowed(), noAARes.Msg.GetReason())
	}

	// [CRITICAL-3](b) ModeId=="auto" WITH AutoApproval delegates to DecideToolCall (EXECUTE, HARD_REFUSE, and NEEDS_HUMAN card title/body).
	fakeAA := &fakeR2AutoApproval{outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}
	hWithAA, err := NewHandler(t.TempDir(), Options{
		Env:                 plugin.RuntimeEnv{NodeID: "node-home"},
		ConversationsClient: convCli,
		AutoApproval:        fakeAA,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hWithAA.Close()

	execGrant, err := hWithAA.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		ConversationId: "conv-auto",
		ScopeKey:       "deliver_outside@node-gpu:/tmp",
		Title:          "交付工作区外远程文件 /tmp/report.html",
		Detail:         `{"path":"/tmp/report.html"}`,
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
		ModeId:         "auto",
	}))
	if err != nil || !execGrant.Msg.GetAllowed() {
		t.Fatalf("expected AutoApproval EXECUTE to allow CheckActionGrant, got err=%v msg=%+v", err, execGrant.Msg)
	}
	if fakeAA.decideCalls != 1 || fakeAA.lastReq.GetArgumentsJson() != `{"path":"/tmp/report.html"}` {
		t.Fatalf("expected clean unescaped JSON sent to AutoApproval, got calls=%d args=%q", fakeAA.decideCalls, fakeAA.lastReq.GetArgumentsJson())
	}

	fakeAA.mu.Lock()
	fakeAA.outcome = aav1.GateOutcome_GATE_OUTCOME_REFUSE
	fakeAA.resultText = "[REFUSED] destructive target outside policy"
	fakeAA.mu.Unlock()
	refuseGrant, err := hWithAA.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		ConversationId: "conv-auto",
		ScopeKey:       "deliver_outside@node-gpu:/etc",
		Title:          "交付工作区外远程文件 /etc/shadow",
		Detail:         `{"path":"/etc/shadow"}`,
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
		ModeId:         "auto",
	}))
	if err != nil || refuseGrant.Msg.GetAllowed() || !strings.Contains(refuseGrant.Msg.GetReason(), "destructive target outside policy") {
		t.Fatalf("expected AutoApproval HARD_REFUSE to block CheckActionGrant, got err=%v msg=%+v", err, refuseGrant.Msg)
	}

	// NEEDS_HUMAN with empty card reason must display caller's clear detail/title, NEVER `core.harness:auto-approval`!
	fakeAA.mu.Lock()
	fakeAA.outcome = aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN
	fakeAA.humanCard = &aav1.HumanCard{Token: "tok-1"}
	fakeAA.mu.Unlock()
	humanCh := make(chan *harnessv1.CheckActionGrantResponse, 1)
	go func() {
		r, _ := hWithAA.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-auto",
			ScopeKey:       "browser.user_page",
			Title:          "操作用户邮箱标签页",
			Detail:         "https://mail.example.com/inbox",
			RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
			ModeId:         "auto",
		}))
		if r != nil {
			humanCh <- r.Msg
		}
	}()
	var pending []*harnessv1.PendingUserInput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pRes, _ := hWithAA.ListPendingApprovals(ctx, connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if pending = pRes.Msg.GetInputs(); len(pending) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("expected 1 NEEDS_HUMAN card, got %d", len(pending))
	}
	var cardPayload struct {
		ApprovalID string `json:"approvalId"`
		Approval   struct {
			Summary string `json:"summary"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(pending[0].GetPayloadJson()), &cardPayload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cardPayload.Approval.Summary, gateDelegateMarker) || !strings.Contains(cardPayload.Approval.Summary, "mail.example.com") {
		t.Fatalf("expected human card summary to preserve caller Detail without raw marker, got %q", cardPayload.Approval.Summary)
	}
	if pending[0].GetTitle() != "操作用户邮箱标签页" {
		t.Fatalf("expected human card title preserved, got %q", pending[0].GetTitle())
	}
	_, _ = hWithAA.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-auto",
		ApprovalId:     cardPayload.ApprovalID,
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	}))
	if got := <-humanCh; !got.GetAllowed() {
		t.Fatalf("expected approved NEEDS_HUMAN card to allow grant, got %+v", got)
	}
}

func TestL96R2TransferStage2DenyCrossOSTraversalBrokenSymlinkAndBrowserRegex(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	remoteDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(homeDir, "payload.bin"), []byte("hello-stage2"), 0o644); err != nil {
		t.Fatal(err)
	}

	remoteHarnessCli, remoteHarness := newTestRemoteHarnessForR2(t, "node-b")
	// 1. [CRITICAL-1] Node B has a DENY rule on `vantaloom_write_file` -> MUST block `vantaloom_transfer_file` targeting Node B!
	_, err := remoteHarness.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			Rules: []*harnessv1.HarnessPolicyRule{{
				Id:          "deny-b-writes",
				ToolPattern: "vantaloom_write_file",
				Action:      harnessv1.PolicyAction_POLICY_ACTION_DENY,
			}},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	_, wfHTTP := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(newDiskBackedWFStub())
	wfSrv := httptest.NewServer(wfHTTP)
	defer wfSrv.Close()
	wfCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(wfSrv.Client(), wfSrv.URL)

	convStub := &l96ConvStub{
		convs: map[string]*convv1.ConversationItem{
			"conv-r2": {
				Id:                   "conv-r2",
				WorkspaceRoots:       []string{homeDir},
				AccessibleMachineIds: []string{"node-b", "node-mal"},
				RemoteWorkspaces: []*commonv1.MachinePath{
					{NodeId: "node-b", Path: remoteDir, ReadOnly: false},
					{NodeId: "node-mal", Path: "/remote", ReadOnly: false},
				},
			},
		},
	}
	cMux := http.NewServeMux()
	cPath, cHTTP := conversationsv1connect.NewConversationsServiceHandler(convStub)
	cMux.Handle(cPath, cHTTP)
	cSrv := httptest.NewServer(cMux)
	defer cSrv.Close()
	convCli := conversationsv1connect.NewConversationsServiceClient(cSrv.Client(), cSrv.URL)

	malHarnessCli, _ := newTestRemoteHarnessForR2(t, "node-mal")
	malStub := &maliciousDirWFStub{files: map[string][]byte{"/remote/src/good.txt": []byte("ok")}}
	_, malHTTP := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(malStub)
	malSrv := httptest.NewServer(malHTTP)
	defer malSrv.Close()
	malWFCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(malSrv.Client(), malSrv.URL)

	homeHarness, err := NewHandler(t.TempDir(), Options{
		Env:                  plugin.RuntimeEnv{NodeID: "node-home"},
		ConversationsClient:  convCli,
		WorkspaceFilesClient: wfCli,
		RemoteWorkspaceFilesClient: func(target string) workspace_filesv1connect.WorkspaceFilesServiceClient {
			if target == "node-mal" {
				return malWFCli
			}
			return wfCli
		},
		RemoteHarnessClient: func(target string) harnessv1connect.HarnessServiceClient {
			if target == "node-mal" {
				return malHarnessCli
			}
			return remoteHarnessCli
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer homeHarness.Close()

	xferArgs, _ := json.Marshal(map[string]any{
		"source_path":    "payload.bin",
		"target_machine": "node-b",
		"target_path":    "blocked.bin",
	})
	deniedRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-r2",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(xferArgs),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !deniedRes.Msg.GetIsError() || !strings.Contains(deniedRes.Msg.GetContentText(), "deny-b-writes") {
		t.Fatalf("expected Node B DENY rule on vantaloom_write_file to block vantaloom_transfer_file, got %+v", deniedRes.Msg)
	}
	if _, statErr := os.Stat(filepath.Join(remoteDir, "blocked.bin")); !os.IsNotExist(statErr) {
		t.Fatal("blocked.bin was written despite target-node Stage-2 DENY rule!")
	}

	// 2. [CRITICAL-2] Cross-OS backslash/colon/device traversal from malicious peer rejected before local upload!
	for _, badRel := range []string{`foo\..\..\evil.dll`, `C:evil.exe`, `sub/NUL.txt`, `../escape.sh`} {
		malStub.entries = []*wfv1.WorkspaceRawEntry{{
			Name:    "evil",
			RelPath: badRel,
			AbsPath: "/remote/src/good.txt",
			Kind:    wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FILE,
		}}
		malArgs, _ := json.Marshal(map[string]any{
			"source_machine": "node-mal",
			"source_path":    "/remote/src",
			"target_path":    "imported",
			"recursive":      true,
		})
		malRes, mErr := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-r2",
			WorkspaceRoot:  homeDir,
			WorkspaceRoots: []string{homeDir},
			ToolName:       transferToolName,
			ModeId:         "unrestricted",
			ArgumentsJson:  string(malArgs),
		}))
		if mErr != nil || !malRes.Msg.GetIsError() || !strings.Contains(malRes.Msg.GetContentText(), "unsafe") {
			t.Fatalf("SECURITY: expected malicious rel_path %q to be rejected, got err=%v msg=%+v", badRel, mErr, malRes.Msg)
		}
	}

	// 3. [MEDIUM-4] Broken symlink (`IsSymlink: true, Kind: UNSPECIFIED`) skipped cleanly during recursive copy!
	malStub.entries = []*wfv1.WorkspaceRawEntry{
		{
			Name:          "broken.lnk",
			RelPath:       "broken.lnk",
			AbsPath:       "/remote/src/broken.lnk",
			Kind:          wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_UNSPECIFIED,
			IsSymlink:     true,
			SymlinkTarget: "missing.txt",
		},
		{
			Name:    "good.txt",
			RelPath: "good.txt",
			AbsPath: "/remote/src/good.txt",
			Kind:    wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FILE,
		},
	}
	okDirArgs, _ := json.Marshal(map[string]any{
		"source_machine": "node-mal",
		"source_path":    "/remote/src",
		"target_path":    "clean-import",
		"recursive":      true,
	})
	okDirRes, err := homeHarness.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-r2",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ModeId:         "unrestricted",
		ArgumentsJson:  string(okDirArgs),
	}))
	if err != nil || okDirRes.Msg.GetIsError() {
		t.Fatalf("expected recursive copy with broken symlink to succeed skipping dangling link, got err=%v msg=%+v", err, okDirRes.Msg)
	}
	gotGood, err := os.ReadFile(filepath.Join(homeDir, "clean-import", "good.txt"))
	if err != nil || string(gotGood) != "ok" {
		t.Fatalf("expected good.txt copied intact alongside skipped broken symlink, got err=%v content=%q", err, string(gotGood))
	}

	// 4. [MEDIUM-5] Tighten browserPageTokenRe: URLs, HTML attributes, and CSS classes are NEVER rewritten!
	sample := strings.Join([]string{
		`Opened page page-a1b2c3-1 at https://site.test/docs/page-2`,
		`<div class="page-1" data-tab='page-3' id="my-page-1" class="page-header">`,
		`opened a new page page-pop-b50d49-7.`,
		`- page-42 "Docs" https://site.test/page-42/index.html`,
	}, "\n")
	rewritten := prefixRemoteStatefulHandles("node-win", "vantaloom_browser_inspect", sample)
	for _, mustHave := range []string{
		"Opened page node-win::page-a1b2c3-1",
		"https://site.test/docs/page-2",
		`class="page-1"`,
		`data-tab='page-3'`,
		`id="my-page-1"`,
		`class="page-header"`,
		"opened a new page node-win::page-pop-b50d49-7.",
		`- node-win::page-42 "Docs" https://site.test/page-42/index.html`,
	} {
		if !strings.Contains(rewritten, mustHave) {
			t.Fatalf("expected rewritten browser output to contain %q, got:\n%s", mustHave, rewritten)
		}
	}
	for _, forbidden := range []string{
		"docs/node-win::page-2",
		`class="node-win::page-1"`,
		`my-node-win::page-1`,
		`site.test/node-win::page-42`,
	} {
		if strings.Contains(rewritten, forbidden) {
			t.Fatalf("browserPageTokenRe corrupted non-handle text (%q) in:\n%s", forbidden, rewritten)
		}
	}
}
