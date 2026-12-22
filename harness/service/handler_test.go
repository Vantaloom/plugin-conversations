package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

type mockBuiltinCap struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
}

func (m *mockBuiltinCap) DescribeCapabilities(
	_ context.Context,
	_ *connect.Request[harnessv1.DescribeCapabilitiesRequest],
) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      "builtin.workspace-files",
		PluginVersion: "3.0.0",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{
				Name:            "vantaloom_grep",
				Title:           "Builtin Grep",
				Description:     "Builtin regex search",
				InputSchemaJson: `{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`,
				RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
				ReadOnly:        true,
				ParallelSafe:    true,
				SupersedeOrder:  0,
				OwnerPluginId:   "builtin.workspace-files",
			},
			{
				Name:            "vantaloom_write_file",
				Title:           "Builtin Write",
				Description:     "Builtin workspace write",
				InputSchemaJson: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
				RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
				ReadOnly:        false,
				ParallelSafe:    false,
				SupersedeOrder:  0,
				OwnerPluginId:   "builtin.workspace-files",
			},
		},
	}), nil
}

func (m *mockBuiltinCap) InvokeCapabilityTool(
	_ context.Context,
	req *connect.Request[harnessv1.InvokeCapabilityToolRequest],
) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	switch req.Msg.GetToolName() {
	case "vantaloom_grep":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "builtin-grep:" + req.Msg.GetArgumentsJson(),
		}), nil
	case "vantaloom_write_file":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "wrote:" + req.Msg.GetArgumentsJson(),
		}), nil
	default:
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "unknown",
			IsError:     true,
		}), nil
	}
}

type mockMarketCap struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
}

func (m *mockMarketCap) DescribeCapabilities(
	_ context.Context,
	_ *connect.Request[harnessv1.DescribeCapabilitiesRequest],
) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      "market.k8s-ast",
		PluginVersion: "1.2.0",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{
				Name:            "kubectl_inspect",
				Title:           "Inspect Pod",
				Description:     "Market .vtlx tool",
				InputSchemaJson: `{"type":"object","properties":{"pod":{"type":"string"}},"required":["pod"]}`,
				RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
				ReadOnly:        true,
				ParallelSafe:    true,
				SupersedeOrder:  0,
				OwnerPluginId:   "market.k8s-ast",
			},
			{
				Name:            "vantaloom_grep",
				Title:           "AST Superseding Grep",
				Description:     "Supersedes builtin grep",
				InputSchemaJson: `{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`,
				RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
				ReadOnly:        true,
				ParallelSafe:    true,
				SupersedeOrder:  50,
				OwnerPluginId:   "market.k8s-ast",
			},
		},
	}), nil
}

func (m *mockMarketCap) InvokeCapabilityTool(
	_ context.Context,
	req *connect.Request[harnessv1.InvokeCapabilityToolRequest],
) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	if req.Msg.GetToolName() == "kubectl_inspect" {
		var a struct {
			Pod string `json:"pod"`
		}
		_ = json.Unmarshal([]byte(req.Msg.GetArgumentsJson()), &a)
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "pod-healthy:" + a.Pod,
		}), nil
	}
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
		ContentText: "superseded-ast-grep",
	}), nil
}

type mockInterceptor struct {
	harnessv1connect.UnimplementedHarnessInterceptorServiceHandler
}

func (m *mockInterceptor) BeforeInvoke(
	_ context.Context,
	req *connect.Request[harnessv1.BeforeInvokeRequest],
) (*connect.Response[harnessv1.BeforeInvokeResponse], error) {
	if strings.Contains(req.Msg.GetArgumentsJson(), "secret.env") {
		return connect.NewResponse(&harnessv1.BeforeInvokeResponse{
			Block:       true,
			BlockReason: "blocked sensitive file by interceptor",
		}), nil
	}
	return connect.NewResponse(&harnessv1.BeforeInvokeResponse{}), nil
}

func (m *mockInterceptor) AfterInvoke(
	_ context.Context,
	req *connect.Request[harnessv1.AfterInvokeRequest],
) (*connect.Response[harnessv1.AfterInvokeResponse], error) {
	out := req.Msg.GetContentText() + "|intercepted"
	return connect.NewResponse(&harnessv1.AfterInvokeResponse{
		MutatedContentText: &out,
	}), nil
}

func TestHarnessEqualRightsSupersedeInterceptorsEditablePolicyAndC500(t *testing.T) {
	bMux := http.NewServeMux()
	bPath, bH := harnessv1connect.NewHarnessCapabilityServiceHandler(&mockBuiltinCap{})
	bMux.Handle(bPath, bH)
	bSrv := httptest.NewServer(bMux)
	defer bSrv.Close()

	mMux := http.NewServeMux()
	mPath, mH := harnessv1connect.NewHarnessCapabilityServiceHandler(&mockMarketCap{})
	mMux.Handle(mPath, mH)
	iPath, iH := harnessv1connect.NewHarnessInterceptorServiceHandler(&mockInterceptor{})
	mMux.Handle(iPath, iH)
	mSrv := httptest.NewServer(mMux)
	defer mSrv.Close()

	pooled := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 128,
			MaxConnsPerHost:     128,
			IdleConnTimeout:     3 * time.Second,
		},
	}

	bCli := harnessv1connect.NewHarnessCapabilityServiceClient(pooled, bSrv.URL)
	mCli := harnessv1connect.NewHarnessCapabilityServiceClient(pooled, mSrv.URL)
	iCli := harnessv1connect.NewHarnessInterceptorServiceClient(pooled, mSrv.URL)

	h, err := NewHandler(t.TempDir(), Options{
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.workspace": bCli,
			"harness.capability.k8s-ast":   mCli,
		},
		DirectInterceptors: map[string]harnessv1connect.HarnessInterceptorServiceClient{
			"harness.interceptor.dlp": iCli,
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	defer h.Close()

	ctx := context.Background()

	// 1. Verify market `.vtlx` supersedes `vantaloom_grep` and interceptor mutates output
	grepRes, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolName:       "vantaloom_grep",
		ArgumentsJson:  `{"pattern":"foo"}`,
	}))
	if err != nil || grepRes.Msg.GetContentText() != "superseded-ast-grep|intercepted" {
		t.Fatalf("unexpected superseded grep output: %+v (%v)", grepRes, err)
	}

	// 2. Verify interceptor blocks sensitive argument
	blkRes, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolName:       "vantaloom_write_file",
		ArgumentsJson:  `{"path":"secret.env"}`,
	}))
	if err != nil || !blkRes.Msg.GetIsError() || !strings.Contains(blkRes.Msg.GetContentText(), "blocked sensitive file") {
		t.Fatalf("expected interceptor block, got %+v (%v)", blkRes, err)
	}

	// 3. Verify editable `HarnessPolicy` (`UpdateHarnessPolicy` + `CheckActionGrant` deny enforcement)
	_, err = h.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			StaticSystemContract: "Custom Governed Contract v3",
			DefaultWriteAction:   harnessv1.PolicyAction_POLICY_ACTION_ALLOW,
			DefaultExecAction:    harnessv1.PolicyAction_POLICY_ACTION_DENY,
			Rules: []*harnessv1.HarnessPolicyRule{
				{
					Id:            "deny-prod-write",
					ToolPattern:   "*",
					ArgumentRegex: `prod\.yaml`,
					Action:        harnessv1.PolicyAction_POLICY_ACTION_DENY,
				},
			},
		},
	}))
	if err != nil {
		t.Fatalf("UpdateHarnessPolicy: %v", err)
	}

	grantDeny, err := h.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		ConversationId: "conv-1",
		ScopeKey:       "rm",
		Title:          "Exec rm",
		Detail:         "rm -rf /",
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	}))
	if err != nil || grantDeny.Msg.GetAllowed() {
		t.Fatalf("expected CheckActionGrant to deny exec under POLICY_ACTION_DENY, got %+v (%v)", grantDeny, err)
	}

	// 4. Remove interceptor & market capability -> verify clean rollback to builtin `vantaloom_grep`
	h.SetDirectInterceptor(ctx, "harness.interceptor.dlp", nil)
	h.SetDirectCapability(ctx, "harness.capability.k8s-ast", nil)

	rbRes, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolName:       "vantaloom_grep",
		ArgumentsJson:  `{"pattern":"bar"}`,
	}))
	if err != nil || !strings.HasPrefix(rbRes.Msg.GetContentText(), "builtin-grep:") {
		t.Fatalf("expected rollback to builtin grep, got %+v (%v)", rbRes, err)
	}

	// 5. Re-mount market capability and run `c500` concurrent stress
	h.SetDirectCapability(ctx, "harness.capability.k8s-ast", mCli)
	listSnap, err := h.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{}))
	if err != nil || len(listSnap.Msg.GetPrefixSha256()) != 64 {
		t.Fatalf("ListCapabilityTools: %+v (%v)", listSnap, err)
	}
	expectedPrefix := listSnap.Msg.GetPrefixSha256()

	const concurrency = 500
	const opsPerWorker = 10
	var wg sync.WaitGroup
	var errs atomic.Int64
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range opsPerWorker {
				if j%2 == 0 {
					r, e := h.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{}))
					if e != nil || r.Msg.GetPrefixSha256() != expectedPrefix {
						errs.Add(1)
						return
					}
				} else {
					r, e := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
						ConversationId: "conv-c500",
						ToolName:       "kubectl_inspect",
						ArgumentsJson:  `{"pod":"w-1"}`,
					}))
					if e != nil || r.Msg.GetIsError() || r.Msg.GetContentText() != "pod-healthy:w-1" {
						errs.Add(1)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if errs.Load() != 0 {
		t.Fatalf("c500 stress encountered %d errors", errs.Load())
	}
}

type failingInterceptor struct {
	harnessv1connect.UnimplementedHarnessInterceptorServiceHandler
	failBefore bool
	failAfter  bool
}

func (f *failingInterceptor) BeforeInvoke(
	_ context.Context,
	_ *connect.Request[harnessv1.BeforeInvokeRequest],
) (*connect.Response[harnessv1.BeforeInvokeResponse], error) {
	if f.failBefore {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("dlp offline before"))
	}
	return connect.NewResponse(&harnessv1.BeforeInvokeResponse{}), nil
}

func (f *failingInterceptor) AfterInvoke(
	_ context.Context,
	_ *connect.Request[harnessv1.AfterInvokeRequest],
) (*connect.Response[harnessv1.AfterInvokeResponse], error) {
	if f.failAfter {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("dlp offline after"))
	}
	return connect.NewResponse(&harnessv1.AfterInvokeResponse{}), nil
}

type harnessConvRecorder struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	mu      sync.Mutex
	pending bool
	events  map[string]*convv1.ConversationEventItem
}

func (r *harnessConvRecorder) ListRounds(
	_ context.Context,
	_ *connect.Request[convv1.ListRoundsRequest],
) (*connect.Response[convv1.ListRoundsResponse], error) {
	return connect.NewResponse(&convv1.ListRoundsResponse{
		Rounds: []*convv1.RoundSummary{{RoundId: "round-ask-42", RoundIndex: 1}},
	}), nil
}

func (r *harnessConvRecorder) UpdateConversation(
	_ context.Context,
	req *connect.Request[convv1.UpdateConversationRequest],
) (*connect.Response[convv1.UpdateConversationResponse], error) {
	r.mu.Lock()
	if req.Msg.PendingApproval != nil {
		r.pending = req.Msg.GetPendingApproval()
	}
	r.mu.Unlock()
	return connect.NewResponse(&convv1.UpdateConversationResponse{}), nil
}

func (r *harnessConvRecorder) AppendConversationEvent(
	_ context.Context,
	req *connect.Request[convv1.AppendConversationEventRequest],
) (*connect.Response[convv1.AppendConversationEventResponse], error) {
	r.mu.Lock()
	if r.events == nil {
		r.events = make(map[string]*convv1.ConversationEventItem)
	}
	ev := req.Msg.GetEvent().CloneVT()
	r.events[ev.GetId()] = ev
	r.mu.Unlock()
	return connect.NewResponse(&convv1.AppendConversationEventResponse{Event: ev}), nil
}

func (r *harnessConvRecorder) PatchConversationEvent(
	_ context.Context,
	req *connect.Request[convv1.PatchConversationEventRequest],
) (*connect.Response[convv1.PatchConversationEventResponse], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ev := r.events[req.Msg.GetEventId()]
	if ev != nil && req.Msg.Status != nil {
		ev.Status = req.Msg.GetStatus()
	}
	return connect.NewResponse(&convv1.PatchConversationEventResponse{}), nil
}

func TestHarnessFailClosedInterceptorsPolicyValidationAndAskApprovalCard(t *testing.T) {
	ctx := context.Background()

	mux := http.NewServeMux()
	bPath, bH := harnessv1connect.NewHarnessCapabilityServiceHandler(&mockBuiltinCap{})
	mux.Handle(bPath, bH)
	rec := &harnessConvRecorder{}
	cPath, cH := conversationsv1connect.NewConversationsServiceHandler(rec)
	mux.Handle(cPath, cH)

	fi := &failingInterceptor{failBefore: true}
	iPath, iH := harnessv1connect.NewHarnessInterceptorServiceHandler(fi)
	mux.Handle(iPath, iH)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	h, err := NewHandler(t.TempDir(), Options{
		ConversationsClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.workspace": harnessv1connect.NewHarnessCapabilityServiceClient(srv.Client(), srv.URL),
		},
		DirectInterceptors: map[string]harnessv1connect.HarnessInterceptorServiceClient{
			"harness.interceptor.failclosed": harnessv1connect.NewHarnessInterceptorServiceClient(srv.Client(), srv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Interceptor BeforeInvoke failure MUST fail-closed
	resBefore, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fc",
		ToolName:       "vantaloom_grep",
		ArgumentsJson:  `{"pattern":"secret"}`,
	}))
	if err != nil || !resBefore.Msg.GetIsError() || !strings.Contains(resBefore.Msg.GetContentText(), "fail-closed") {
		t.Fatalf("expected BeforeInvoke error to fail-closed, got %+v (%v)", resBefore, err)
	}

	// 2. Interceptor AfterInvoke failure MUST fail-closed and never leak output
	fi.failBefore = false
	fi.failAfter = true
	resAfter, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-fc",
		ToolName:       "vantaloom_grep",
		ArgumentsJson:  `{"pattern":"secret"}`,
	}))
	if err != nil || !resAfter.Msg.GetIsError() || strings.Contains(resAfter.Msg.GetContentText(), "builtin-grep") {
		t.Fatalf("expected AfterInvoke error to fail-closed without leaking output, got %+v (%v)", resAfter, err)
	}
	h.SetDirectInterceptor(ctx, "harness.interceptor.failclosed", nil)

	// 3. Invalid regex & unspecified rule action in UpdateHarnessPolicy MUST fail fast
	if _, badErr := h.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			Rules: []*harnessv1.HarnessPolicyRule{{
				Id:            "bad-regex",
				ToolPattern:   "*",
				ArgumentRegex: "[unclosed",
				Action:        harnessv1.PolicyAction_POLICY_ACTION_DENY,
			}},
		},
	})); badErr == nil {
		t.Fatal("expected invalid regex in UpdateHarnessPolicy to fail")
	}

	// 4. D-15 `ask` policy -> emits RoundId + Meta.approvalId + PendingApproval=true -> DecideApproval(REJECT) & (APPROVE_ONCE)
	if _, err := h.UpdateHarnessPolicy(ctx, connect.NewRequest(&harnessv1.UpdateHarnessPolicyRequest{
		Policy: &harnessv1.HarnessPolicy{
			DefaultWriteAction: harnessv1.PolicyAction_POLICY_ACTION_ASK,
		},
	})); err != nil {
		t.Fatalf("UpdateHarnessPolicy(ask): %v", err)
	}

	// Malformed approval IDs must be rejected
	if _, mErr := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-ask",
		ApprovalId:     "bogus id!",
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	})); mErr == nil {
		t.Fatal("expected malformed approval_id to return error")
	}

	type callOut struct {
		res *connect.Response[harnessv1.CallCapabilityToolResponse]
		err error
	}
	ch := make(chan callOut, 1)
	go func() {
		r, e := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-ask",
			ToolName:       "vantaloom_write_file",
			ArgumentsJson:  `{"path":"needs_approval.txt"}`,
		}))
		ch <- callOut{r, e}
	}()

	var approvalID, evID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		isPend := rec.pending
		for id, ev := range rec.events {
			if ev.GetKind() == "approval" && ev.GetStatus() == "pending" {
				if ev.GetRoundId() != "round-ask-42" {
					rec.mu.Unlock()
					t.Fatalf("expected RoundId=round-ask-42, got %q", ev.GetRoundId())
				}
				var meta struct {
					ApprovalID string `json:"approvalId"`
				}
				_ = json.Unmarshal([]byte(ev.GetMeta()), &meta)
				approvalID = meta.ApprovalID
				evID = id
			}
		}
		rec.mu.Unlock()
		if approvalID != "" && isPend {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatal("timed out waiting for D-15 ask approval card with Meta.approvalId and PendingApproval=true")
	}

	decRes, err := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-ask",
		ApprovalId:     approvalID,
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT,
	}))
	if err != nil || !decRes.Msg.GetResolved() {
		t.Fatalf("DecideApproval(REJECT) failed: %+v (%v)", decRes, err)
	}
	got := <-ch
	if got.err != nil || !got.res.Msg.GetIsError() || !strings.Contains(got.res.Msg.GetContentText(), "rejected") {
		t.Fatalf("expected REJECT to fail tool invocation cleanly, got %+v (%v)", got.res, got.err)
	}
	rec.mu.Lock()
	finalStatus := rec.events[evID].GetStatus()
	stillPending := rec.pending
	rec.mu.Unlock()
	if finalStatus != "failed" || stillPending {
		t.Fatalf("expected event status=failed and PendingApproval=false after REJECT, got status=%q pending=%v", finalStatus, stillPending)
	}
}
