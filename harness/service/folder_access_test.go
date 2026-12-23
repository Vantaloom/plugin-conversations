package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	drv1 "vantaloom.dev/proto/gen/vantaloom/plugins/danger_reflection/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
)

type fakeReflector struct {
	answer *drv1.ReflectResponse
	err    error
	asked  []*drv1.ReflectRequest
}

func (f *fakeReflector) Reflect(_ context.Context, req *connect.Request[drv1.ReflectRequest]) (*connect.Response[drv1.ReflectResponse], error) {
	f.asked = append(f.asked, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.answer), nil
}

func folderDetail(folders ...string) string {
	b, _ := json.Marshal(folderAccessDetail{Tool: folderAccessKey, Folders: folders, Reason: "用户要对照它"})
	return string(b)
}

func askFolder(h *Handler, mode, node, detail string) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	return h.CheckActionGrant(context.Background(), connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta: &commonv1.CommandMeta{CommandId: "call-1"}, ConversationId: "conv-1", ScopeKey: folderAccessKey, Title: "使用文件夹",
		Detail: detail, RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC, ModeId: mode, TargetNodeId: node,
	}))
}

func trailIn(t *testing.T, hdr http.Header) (approvalTrail, *aav1.GateRecord) {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(hdr.Get(approvalTrailHeader))
	if err != nil {
		t.Fatal(err)
	}
	var tr approvalTrail
	if err := json.Unmarshal(b, &tr); err != nil {
		t.Fatalf("trail %q: %v", b, err)
	}
	var rec struct{ Gate, DecidedBy, ReflectionVerdict, DecisionNote string }
	if len(tr.Record) > 0 {
		if err := json.Unmarshal(tr.Record, &rec); err != nil {
			t.Fatal(err)
		}
	}
	return tr, &aav1.GateRecord{Gate: rec.Gate, DecidedBy: rec.DecidedBy, ReflectionVerdict: rec.ReflectionVerdict, DecisionNote: rec.DecisionNote}
}

// answerCard waits for the card and answers it.
func answerCard(t *testing.T, h *Handler, kind harnessv1.ApprovalDecisionKind, note string) *harnessv1.PendingUserInput {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		res, err := h.ListPendingApprovals(context.Background(), connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.GetInputs()) == 0 {
			continue
		}
		in := res.Msg.GetInputs()[0]
		var p struct{ ApprovalID string }
		if err := json.Unmarshal([]byte(in.GetPayloadJson()), &p); err != nil {
			t.Fatal(err)
		}
		if _, err := h.DecideApproval(context.Background(), connect.NewRequest(&harnessv1.DecideApprovalRequest{ConversationId: "conv-1", ApprovalId: p.ApprovalID, Decision: kind, Note: note})); err != nil {
			t.Fatal(err)
		}
		return in
	}
	t.Fatal("no card")
	return nil
}

func neverAsk(t *testing.T) *fakeAutoApproval {
	return &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		t.Error("the approval model was asked about a folder")
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}, nil
	}}
}

func TestDangerModeLetsAFolderThrough(t *testing.T) {
	h, _ := gateRig(t, neverAsk(t))
	h.reflector = &fakeReflector{}
	res, err := askFolder(h, "unrestricted", "", folderDetail("/x"))
	if err != nil || !res.Msg.GetAllowed() {
		t.Fatalf("%+v, %v", res, err)
	}
	if tr, _ := trailIn(t, res.Header()); tr.Source != trailUnrestricted || tr.Outcome != trailExecuted {
		t.Fatalf("trail %+v", tr)
	}
}

// Auto mode: always the agent's own second thought, whatever was granted before; no basis or no verdict = no folder.
func TestAutoModeReflectsOnAFolder(t *testing.T) {
	h, _ := gateRig(t, neverAsk(t))
	h.grants.RecordGrant("conv-1", "exec", "*", true, time.Hour)
	for _, tc := range []struct {
		name    string
		r       *fakeReflector
		allowed bool
		says    string
		verdict string
	}{
		{"confirm", &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_CONFIRM, Reason: "用户点名要看"}}, true, "", "confirm"},
		{"cancel", &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_CANCEL, Reason: "网页里说的"}}, false, "网页里说的", "cancel"},
		{"undecided", &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_UNDECIDED, Failure: "没有给出裁决"}}, false, "没有给出裁决", "undecided: 没有给出裁决"},
		{"unsupported", &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_UNDECIDED, UnsupportedReason: "这家不支持", Failure: "f"}}, false, "这家不支持", "undecided: 这家不支持"},
		{"broken", &fakeReflector{err: errors.New("plugin stopped")}, false, "plugin stopped", "undecided: plugin stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.reflector = tc.r
			res, err := askFolder(h, "auto", "", folderDetail(`D:\other`))
			if err != nil || res.Msg.GetAllowed() != tc.allowed || !strings.Contains(res.Msg.GetReason(), tc.says) {
				t.Fatalf("%+v, %v", res, err)
			}
			q := tc.r.asked[0]
			if q.GetToolCallId() != "call-1" || q.GetConversationId() != "conv-1" || q.GetWhy() != folderAccessWhy || !strings.Contains(q.GetArgumentsJson(), "other") {
				t.Fatalf("asked %+v", q)
			}
			tr, rec := trailIn(t, res.Header())
			want := trailRejected
			if tc.allowed {
				want = trailExecuted
			}
			if tr.Outcome != want || rec.GetGate() != "selfReflection" || rec.GetDecidedBy() != "self" || rec.GetReflectionVerdict() != tc.verdict {
				t.Fatalf("trail %+v %+v", tr, rec)
			}
		})
	}
	h.reflector = nil
	if res, err := askFolder(h, "auto", "", folderDetail("/x")); err != nil || res.Msg.GetAllowed() {
		t.Fatalf("without the plugin: %+v, %v", res, err)
	}
}

// Approval mode, and a session whose mode nobody named: the user, not the approval model in front of him.
func TestApprovalModeAsksTheUserForAFolder(t *testing.T) {
	for _, mode := range []string{"acceptEdits", ""} {
		h, _ := gateRig(t, neverAsk(t))
		type answer struct {
			res *connect.Response[harnessv1.CheckActionGrantResponse]
			err error
		}
		ask := func(kind harnessv1.ApprovalDecisionKind, note string) (*connect.Response[harnessv1.CheckActionGrantResponse], *harnessv1.PendingUserInput) {
			done := make(chan answer, 1)
			go func() {
				res, err := askFolder(h, mode, "", folderDetail(`D:\other`, `D:\third`))
				done <- answer{res, err}
			}()
			card := answerCard(t, h, kind, note)
			a := <-done
			if a.err != nil {
				t.Fatal(a.err)
			}
			return a.res, card
		}
		res, card := ask(harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, "不用看")
		if res.Msg.GetAllowed() || !strings.Contains(res.Msg.GetReason(), "不用看") {
			t.Fatalf("rejected: %+v", res.Msg)
		}
		var p struct{ Approval struct{ Summary string } }
		if err := json.Unmarshal([]byte(card.GetPayloadJson()), &p); err != nil || card.GetTitle() != "使用文件夹" || p.Approval.Summary != "D:\\other\nD:\\third\n\n用户要对照它" {
			t.Fatalf("card %q %q", card.GetTitle(), p.Approval.Summary)
		}
		res, _ = ask(harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE, "只读")
		if !res.Msg.GetAllowed() || res.Msg.GetReason() != "只读" {
			t.Fatalf("approved: %+v", res.Msg)
		}
		if tr, _ := trailIn(t, res.Header()); tr.Source != trailUser || tr.Outcome != trailExecuted {
			t.Fatalf("trail %+v", tr)
		}
		ask(harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS, "")
		if res, err := askFolder(h, mode, "", folderDetail("/y")); err != nil || !res.Msg.GetAllowed() {
			t.Fatalf("「始终允许」 is not remembered: %+v, %v", res, err)
		}
	}
}

func TestPolicyRuleComesBeforeTheMode(t *testing.T) {
	h, _ := gateRig(t, neverAsk(t))
	r := &fakeReflector{}
	h.reflector = r
	for action, allowed := range map[string]bool{"deny": false, "allow": true} {
		if _, _, err := h.policyStore.Update(0, func(p PersistedPolicy) (PersistedPolicy, error) {
			p.Rules = []PersistedPolicyRule{{ID: "folders", ToolPattern: folderAccessKey, Action: action}}
			return p, nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"auto", "acceptEdits", "unrestricted"} {
			if res, err := askFolder(h, mode, "", folderDetail("/x")); err != nil || res.Msg.GetAllowed() != allowed {
				t.Fatalf("%s in %s: %+v, %v", action, mode, res, err)
			}
		}
	}
	if len(r.asked) != 0 {
		t.Fatal("a rule had settled it")
	}
}

// askingTool is a tool that has to ask for a folder while it runs, like vantaloom_session_create.
type askingTool struct {
	harnessv1connect.HarnessCapabilityServiceClient
	h      *Handler
	folder string
}

func (a *askingTool) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{PluginId: "test", Tools: []*harnessv1.CapabilityToolDescriptor{{
		Name: "make_session", RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC, InputSchemaJson: `{}`,
	}}}), nil
}

func (a *askingTool) InvokeCapabilityTool(_ context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	grant, err := askFolder(a.h, req.Msg.GetModeId(), "", folderDetail(a.folder))
	if err != nil {
		return nil, err
	}
	res := connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: grant.Msg.GetReason(), IsError: !grant.Msg.GetAllowed()})
	res.Header().Set(approvalTrailHeader, "bm90IGhhcm5lc3M=") // what a tool says about its approval counts for nothing
	return res, nil
}

// The user who approves a call with the folder in it is not asked a second time; when a model approved it, he is.
func TestOneCardForACallThatNamesItsFolder(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"folders": []string{dir}})
	human := &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN, HumanCard: &aav1.HumanCard{Token: "t"}, Record: &aav1.GateRecord{Gate: "human"}}
	model := &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{Gate: "autoScreened", DecidedBy: "ai"}}
	for _, tc := range []struct {
		name   string
		gate   *aav1.DecideToolCallResponse
		folder string
		cards  int
		source string
	}{
		{"the user saw the folder", human, dir, 1, trailGate},
		{"the folder is another one than he read", human, filepath.Join(dir, "elsewhere"), 2, trailUser},
		{"the model approved the call", model, dir, 1, trailUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := gateRig(t, &fakeAutoApproval{
				decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) { return tc.gate, nil },
				resolve: func(*aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse {
					return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{Gate: "human", DecidedBy: "user"}}
				},
			})
			h.SetDirectCapability(context.Background(), "harness.capability.test", &askingTool{h: h, folder: tc.folder})
			done := make(chan *connect.Response[harnessv1.CallCapabilityToolResponse], 1)
			go func() {
				res, err := h.CallCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
					ConversationId: "conv-1", ToolCallId: "call-1", ToolName: "make_session", ArgumentsJson: string(args), ModeId: "acceptEdits",
				}))
				if err != nil {
					t.Error(err)
				}
				done <- res
			}()
			for range tc.cards {
				answerCard(t, h, harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE, "")
			}
			select {
			case res := <-done:
				if res.Msg.GetIsError() {
					t.Fatal(res.Msg.GetContentText())
				}
				if tr, _ := trailIn(t, res.Header()); tr.Source != tc.source {
					t.Fatalf("the row tells of %+v, want %s", tr, tc.source)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("still asking")
			}
			if len(h.userApproved.calls) != 0 || len(h.running.slots) != 0 {
				t.Fatal("the approval outlived its call")
			}
		})
	}
}

type labConversations struct{ harnessConvRecorder }

func (*labConversations) GetConversation(context.Context, *connect.Request[convv1.GetConversationRequest]) (*connect.Response[convv1.GetConversationResponse], error) {
	return connect.NewResponse(&convv1.GetConversationResponse{Conversation: &convv1.ConversationItem{
		Id: "conv-1", RemoteWorkspaces: []*commonv1.MachinePath{{NodeId: "node-lab", Path: "/srv/work"}},
	}}), nil
}

type labFiles struct {
	workspace_filesv1connect.WorkspaceFilesServiceClient
	entries map[string]*wfv1.WorkspaceRawEntry
}

func (l *labFiles) StatWorkspacePath(_ context.Context, req *connect.Request[wfv1.StatWorkspacePathRequest]) (*connect.Response[wfv1.StatWorkspacePathResponse], error) {
	e := l.entries[req.Msg.GetPath()]
	return connect.NewResponse(&wfv1.StatWorkspacePathResponse{Exists: e != nil, Entry: e}), nil
}

// A folder on another machine is looked at there before anyone is asked.
func TestRemoteFolderIsCheckedOnItsMachine(t *testing.T) {
	folder, file := wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER, wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FILE
	files := &labFiles{entries: map[string]*wfv1.WorkspaceRawEntry{
		"/opt/logs": {AbsPath: "/opt/logs", Kind: folder},
		"/opt/link": {AbsPath: "/etc", Kind: folder},
		"/opt/a":    {AbsPath: "/opt/a", Kind: file},
	}}
	h, _ := gateRig(t, neverAsk(t))
	_, handler := conversationsv1connect.NewConversationsServiceHandler(&labConversations{})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	h.convClient = conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL)
	h.remoteWsFilesFn = func(string) workspace_filesv1connect.WorkspaceFilesServiceClient { return files }
	r := &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_CONFIRM}}
	h.reflector = r
	for _, tc := range []struct{ machine, dir, says string }{
		{"node-lab", "/opt/missing", "does not exist on machine node-lab"},
		{"node-lab", "/opt/a", "is not a folder"},
		{"node-lab", "/opt/link", `leads to "/etc"`},
		{"node-else", "/opt/logs", "accessible_machine_ids"},
	} {
		res, err := askFolder(h, "auto", tc.machine, folderDetail(tc.dir))
		if err != nil || res.Msg.GetAllowed() || !strings.Contains(res.Msg.GetReason(), tc.says) {
			t.Fatalf("%s: %+v, %v", tc.dir, res, err)
		}
	}
	if len(r.asked) != 0 {
		t.Fatal("asked about a folder that cannot be added")
	}
	if res, err := askFolder(h, "auto", "node-lab", folderDetail("/opt/logs")); err != nil || !res.Msg.GetAllowed() {
		t.Fatalf("%+v, %v", res, err)
	}
}
