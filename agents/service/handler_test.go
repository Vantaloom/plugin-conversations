package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/proc"
	"vantaloom.dev/sdk/go/security"
)

// ── In-memory Conversations Recorder ─────────────────────────────────────────

type memConvRecorder struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler

	mu              sync.Mutex
	running         map[string]bool
	pendingApproval map[string]bool
	eventsByConv    map[string][]*conversationsv1.ConversationEventItem
	eventByID       map[string]*conversationsv1.ConversationEventItem
	patchCount      atomic.Uint64
	beforePatch     func(context.Context, *conversationsv1.PatchConversationEventRequest)
	truncations     []string // "<conversation>@<round>" per TruncateAfterRound call
	// activeSettings: the last turn settings written per conversation ([model, mode, effort]).
	activeSettings map[string][3]string
}

func newMemConvRecorder() *memConvRecorder {
	return &memConvRecorder{
		running:         make(map[string]bool),
		pendingApproval: make(map[string]bool),
		eventsByConv:    make(map[string][]*conversationsv1.ConversationEventItem),
		eventByID:       make(map[string]*conversationsv1.ConversationEventItem),
	}
}

func (m *memConvRecorder) UpdateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateConversationRequest],
) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	m.mu.Lock()
	cid := req.Msg.GetConversationId()
	if req.Msg.Running != nil {
		m.running[cid] = req.Msg.GetRunning()
	}
	if req.Msg.PendingApproval != nil {
		m.pendingApproval[cid] = req.Msg.GetPendingApproval()
	}
	if req.Msg.ActiveModeId != nil {
		if m.activeSettings == nil {
			m.activeSettings = map[string][3]string{}
		}
		m.activeSettings[cid] = [3]string{req.Msg.GetActiveModelId(), req.Msg.GetActiveModeId(), req.Msg.GetActiveEffort()}
	}
	r := m.running[cid]
	pa := m.pendingApproval[cid]
	m.mu.Unlock()
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{
		Conversation: &conversationsv1.ConversationItem{
			Id:              cid,
			Running:         r,
			PendingApproval: pa,
		},
	}), nil
}

func (m *memConvRecorder) AppendConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.AppendConversationEventRequest],
) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	m.mu.Lock()
	cid := req.Msg.GetConversationId()
	ev := &conversationsv1.ConversationEventItem{
		Id:          req.Msg.GetEvent().GetId(),
		RoundId:     req.Msg.GetEvent().GetRoundId(),
		RunId:       req.Msg.GetEvent().GetRunId(),
		Kind:        req.Msg.GetEvent().GetKind(),
		ActionLabel: req.Msg.GetEvent().GetActionLabel(),
		Title:       req.Msg.GetEvent().GetTitle(),
		Detail:      req.Msg.GetEvent().GetDetail(),
		Status:      req.Msg.GetEvent().GetStatus(),
		Meta:        req.Msg.GetEvent().GetMeta(),
		PayloadJson: req.Msg.GetEvent().GetPayloadJson(),
		IsStreaming: req.Msg.GetEvent().GetIsStreaming(),
		ToolPhase:   req.Msg.GetEvent().GetToolPhase(),
		WakeAnchor:  req.Msg.GetEvent().GetWakeAnchor(),
	}
	m.eventsByConv[cid] = append(m.eventsByConv[cid], ev)
	m.eventByID[ev.Id] = ev
	ret := ev.CloneVT()
	m.mu.Unlock()
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{Event: ret}), nil
}

func (m *memConvRecorder) PatchConversationEvent(
	ctx context.Context,
	req *connect.Request[conversationsv1.PatchConversationEventRequest],
) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	if m.beforePatch != nil {
		m.beforePatch(ctx, req.Msg)
	}
	m.patchCount.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, ok := m.eventByID[req.Msg.GetEventId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("event not found: %s", req.Msg.GetEventId()))
	}
	if req.Msg.Title != nil {
		ev.Title = req.Msg.GetTitle()
	}
	if req.Msg.Detail != nil {
		ev.Detail = req.Msg.GetDetail()
	}
	if req.Msg.Status != nil {
		ev.Status = req.Msg.GetStatus()
	}
	if req.Msg.ToolPhase != nil {
		ev.ToolPhase = req.Msg.GetToolPhase()
	}
	if req.Msg.PayloadJson != nil {
		ev.PayloadJson = req.Msg.GetPayloadJson()
	}
	if req.Msg.IsStreaming != nil {
		ev.IsStreaming = req.Msg.GetIsStreaming()
	}
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{Event: ev.CloneVT()}), nil
}

func (m *memConvRecorder) snapshotEvents(cid string) []*conversationsv1.ConversationEventItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.eventsByConv[cid]
	out := make([]*conversationsv1.ConversationEventItem, 0, len(src))
	for _, e := range src {
		out = append(out, e.CloneVT())
	}
	return out
}

func (m *memConvRecorder) isRunning(cid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running[cid]
}

// ── Test HarnessService Stub (exercises real `sdk/go/harness.Registry` + `EditGuard` + Policy Deny) ──

type testHarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
	reg          *harness.Registry
	eg           *harness.EditGuard
	denyWrites   atomic.Bool
	marketCancel func()
}

func newTestHarnessStub() *testHarnessStub {
	reg := harness.NewRegistry()
	eg := harness.NewEditGuard()

	reg.ContributeTool(harness.ToolDefinition{
		Name:          "vantaloom_read_file",
		Title:         "Read File",
		Description:   "Read workspace file",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		RiskLevel:     security.RiskReadOnly,
		ReadOnly:      true,
		ParallelSafe:  true,
		OwnerPluginID: "builtin.workspace-files",
		Handler: func(_ context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
			var p struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(req.Arguments, &p)
			abs, err := harness.ResolveSafePath(p.Path, req.WorkspaceRoot, req.WorkspaceRoots)
			if err != nil {
				return harness.InvokeResponse{}, err
			}
			txt, err := eg.ReadFile(req.ConversationID, abs, nil, nil)
			if err != nil {
				return harness.InvokeResponse{}, err
			}
			return harness.InvokeResponse{ContentText: txt}, nil
		},
	})
	reg.ContributeTool(harness.ToolDefinition{
		Name:          "vantaloom_write_file",
		Title:         "Write File",
		Description:   "Write workspace file",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`),
		RiskLevel:     security.RiskWorkspaceWrite,
		OwnerPluginID: "builtin.workspace-files",
		Handler: func(_ context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
			var p struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(req.Arguments, &p)
			abs, err := harness.ResolveSafePath(p.Path, req.WorkspaceRoot, req.WorkspaceRoots)
			if err != nil {
				return harness.InvokeResponse{}, err
			}
			if _, _, err := eg.WriteFile(req.ConversationID, abs, p.Content, false); err != nil {
				return harness.InvokeResponse{}, err
			}
			return harness.InvokeResponse{ContentText: "ok"}, nil
		},
	})
	reg.ContributeTool(harness.ToolDefinition{
		Name:          "vantaloom_edit_file",
		Title:         "Edit File",
		Description:   "Edit workspace file",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"}},"required":["path","old_string","new_string"]}`),
		RiskLevel:     security.RiskWorkspaceWrite,
		OwnerPluginID: "builtin.workspace-files",
		Handler: func(_ context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
			var p struct {
				Path      string `json:"path"`
				OldString string `json:"old_string"`
				NewString string `json:"new_string"`
			}
			_ = json.Unmarshal(req.Arguments, &p)
			abs, err := harness.ResolveSafePath(p.Path, req.WorkspaceRoot, req.WorkspaceRoots)
			if err != nil {
				return harness.InvokeResponse{}, err
			}
			if _, _, err := eg.ApplyEdits(req.ConversationID, abs, []harness.EditOperation{{
				OldString: p.OldString,
				NewString: p.NewString,
			}}); err != nil {
				return harness.InvokeResponse{}, err
			}
			return harness.InvokeResponse{ContentText: "edited"}, nil
		},
	})
	reg.ContributeTool(harness.ToolDefinition{
		Name:          "vantaloom_grep",
		Title:         "Builtin Grep",
		Description:   "Builtin grep",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`),
		RiskLevel:     security.RiskReadOnly,
		ReadOnly:      true,
		ParallelSafe:  true,
		OwnerPluginID: "builtin.workspace-files",
		Handler: func(_ context.Context, _ harness.InvokeRequest) (harness.InvokeResponse, error) {
			return harness.InvokeResponse{ContentText: "builtin-grep-hit"}, nil
		},
	})

	dispK8s := reg.ContributeTool(harness.ToolDefinition{
		Name:          "kubectl_inspect",
		Title:         "Inspect Pod",
		Description:   "Market .vtlx tool",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"pod":{"type":"string"}},"required":["pod"]}`),
		RiskLevel:     security.RiskReadOnly,
		ReadOnly:      true,
		ParallelSafe:  true,
		OwnerPluginID: "market.k8s-and-ast",
		Handler: func(_ context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
			var a struct {
				Pod string `json:"pod"`
			}
			_ = json.Unmarshal(req.Arguments, &a)
			return harness.InvokeResponse{ContentText: "pod-healthy:" + a.Pod}, nil
		},
	})
	dispGrep := reg.ContributeTool(harness.ToolDefinition{
		Name:           "vantaloom_grep",
		Title:          "AST Superseding Grep",
		Description:    "Market superseding grep",
		InputSchema:    json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`),
		RiskLevel:      security.RiskReadOnly,
		ReadOnly:       true,
		ParallelSafe:   true,
		SupersedeOrder: 50,
		OwnerPluginID:  "market.k8s-and-ast",
		Handler: func(_ context.Context, _ harness.InvokeRequest) (harness.InvokeResponse, error) {
			return harness.InvokeResponse{ContentText: "superseded-ast-grep-hit"}, nil
		},
	})

	return &testHarnessStub{
		reg: reg,
		eg:  eg,
		marketCancel: func() {
			dispK8s()
			dispGrep()
		},
	}
}

func (s *testHarnessStub) ListCapabilityTools(
	_ context.Context,
	_ *connect.Request[harnessv1.ListCapabilityToolsRequest],
) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	defs := s.reg.Tools()
	out := make([]*harnessv1.CapabilityToolDescriptor, 0, len(defs))
	for _, d := range defs {
		out = append(out, &harnessv1.CapabilityToolDescriptor{
			Name:            d.Name,
			Title:           d.Title,
			Description:     d.Description,
			InputSchemaJson: string(d.InputSchema),
			ReadOnly:        d.ReadOnly,
			ParallelSafe:    d.ParallelSafe,
			SupersedeOrder:  int32(d.SupersedeOrder),
			OwnerPluginId:   d.OwnerPluginID,
		})
	}
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{
		PrefixSha256:         s.reg.ComputeImmutablePrefixHash(FallbackStaticHarnessContract),
		StaticSystemContract: FallbackStaticHarnessContract,
		Tools:                out,
	}), nil
}

func (s *testHarnessStub) CallCapabilityTool(
	ctx context.Context,
	req *connect.Request[harnessv1.CallCapabilityToolRequest],
) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	res, err := s.reg.Invoke(ctx, harness.InvokeRequest{
		ConversationID: req.Msg.GetConversationId(),
		ACPSessionID:   req.Msg.GetSessionId(),
		ToolCallID:     req.Msg.GetToolCallId(),
		WorkspaceRoot:  req.Msg.GetWorkspaceRoot(),
		WorkspaceRoots: req.Msg.GetWorkspaceRoots(),
		ToolName:       req.Msg.GetToolName(),
		Arguments:      json.RawMessage(req.Msg.GetArgumentsJson()),
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{
		ContentText: res.ContentText,
		IsError:     res.IsError,
	}), nil
}

func (s *testHarnessStub) CheckActionGrant(
	_ context.Context,
	req *connect.Request[harnessv1.CheckActionGrantRequest],
) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	if s.denyWrites.Load() && req.Msg.GetRiskLevel() == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE {
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: false,
			Reason:  "policy-denied-write",
		}), nil
	}
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

func (s *testHarnessStub) DecideApproval(
	_ context.Context,
	_ *connect.Request[harnessv1.DecideApprovalRequest],
) (*connect.Response[harnessv1.DecideApprovalResponse], error) {
	return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: true}), nil
}

// ── Real OS Subprocess Compliant ACP Agent (`TestHelperACPServerProcess`) ───────

func TestHelperACPServerProcess(t *testing.T) {
	mode := os.Getenv("VTL_TEST_ACP_HELPER_MODE")
	if mode == "" {
		return
	}

	peer := acp.NewPeer(os.Stdin, os.Stdout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu              sync.Mutex
		lastProviderURL string
		disableBuiltIn  bool
		sysPromptMode   string
		mcpServers      []acp.McpServerSpec
		cwd             string
	)

	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		mcpCaps := &acp.McpCapabilities{HTTP: true}
		if mode == "l1_mcp_over_acp" || mode == "stream_10k" || mode == "cancel_dangling" || mode == "crash_mid_approval" {
			mcpCaps.ACP = true
		}
		return acp.InitializeResult{
			ProtocolVersion: acp.V1ProtocolVersion(),
			AgentInfo:       acp.PeerInfo{Name: "real-helper-acp", Version: "2026.12"},
			AgentCapabilities: &acp.AgentCapabilities{
				LoadSession:     true,
				McpCapabilities: mcpCaps,
				Providers:       json.RawMessage(`{}`),
				SessionCapabilities: map[string]any{
					"close":                 map[string]any{},
					"additionalDirectories": map[string]any{},
				},
			},
		}, nil
	})

	peer.Handle(acp.MethodProvidersSet, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.ProviderSetParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		lastProviderURL = p.BaseURL + "|" + p.APIType
		mu.Unlock()
		return map[string]any{}, nil
	})

	peer.Handle(acp.MethodSessionNew, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionNewParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		cwd = p.Cwd
		mcpServers = p.McpServers
		if p.SystemPrompt != nil {
			sysPromptMode = p.SystemPrompt.Mode
		}
		if v, ok := p.Meta["disableBuiltInTools"].(bool); ok {
			disableBuiltIn = v
		}
		mu.Unlock()
		return acp.SessionNewResult{SessionID: "sess-real-01"}, nil
	})

	peer.Handle(acp.MethodSessionClose, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})

	peer.Handle(acp.MethodSessionPrompt, func(reqCtx context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)

		mu.Lock()
		curMCP := append([]acp.McpServerSpec(nil), mcpServers...)
		curCwd := cwd
		prov := lastProviderURL
		stripped := disableBuiltIn
		spMode := sysPromptMode
		mu.Unlock()

		switch mode {
		case "l1_mcp_over_acp":
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "agent_thought_chunk",
					"content":       acp.TextBlock("Verifying stateless MCP-over-ACP and equal-rights .vtlx capabilities..."),
				},
			})

			serverID := curMCP[0].ServerID
			var disc struct {
				Result struct {
					ProtocolVersion string `json:"protocolVersion"`
				} `json:"result"`
			}
			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID: serverID,
				Method:   "server/discover",
				Params:   json.RawMessage(`{"protocolVersions":["2026-07-28"]}`),
			}, &disc); err != nil {
				return nil, err
			}

			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID:   serverID,
				SessionID:  p.SessionID,
				ToolCallID: "tc_read_1",
				Method:     "tools/call",
				Params:     json.RawMessage(`{"name":"vantaloom_read_file","arguments":{"path":"hello.txt"}}`),
			}, nil); err != nil {
				return nil, err
			}
			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID:   serverID,
				SessionID:  p.SessionID,
				ToolCallID: "tc_edit_1",
				Method:     "tools/call",
				Params:     json.RawMessage(`{"name":"vantaloom_edit_file","arguments":{"path":"hello.txt","old_string":"before","new_string":"after-mcp-over-acp"}}`),
			}, nil); err != nil {
				return nil, err
			}

			var k8sOut, grepOut struct {
				Result struct {
					Content []acp.ContentBlock `json:"content"`
				} `json:"result"`
			}
			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID: serverID,
				Method:   "tools/call",
				Params:   json.RawMessage(`{"name":"kubectl_inspect","arguments":{"pod":"api-0"}}`),
			}, &k8sOut); err != nil {
				return nil, err
			}
			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID: serverID,
				Method:   "tools/call",
				Params:   json.RawMessage(`{"name":"vantaloom_grep","arguments":{"pattern":"after"}}`),
			}, &grepOut); err != nil {
				return nil, err
			}

			summary := fmt.Sprintf("discover=%s|stripped=%v|sp=%s|gw=%s|k8s=%s|grep=%s",
				disc.Result.ProtocolVersion,
				stripped,
				spMode,
				prov,
				k8sOut.Result.Content[0].Text,
				grepOut.Result.Content[0].Text,
			)
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       acp.TextBlock(summary),
				},
			})
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil

		case "http_mcp_and_v1_approval":
			targetAbs := filepath.Join(curCwd, "via_http.txt")
			var permRes acp.RequestPermissionResult
			if err := peer.Call(reqCtx, acp.MethodSessionRequestPermission, acp.RequestPermissionParams{
				SessionID: p.SessionID,
				ToolCall: acp.PermissionToolCall{
					ToolCallID: "perm_1",
					Title:      "Write via_http.txt and run echo",
					Kind:       "execute",
					Locations:  []acp.ToolCallLocation{{Path: targetAbs, Line: 1}},
				},
				Options: []acp.PermissionOption{
					{OptionID: "allow-1", Kind: "allow_once", Label: "Allow Once"},
					{OptionID: "reject-1", Kind: "reject_once", Label: "Reject"},
				},
			}, &permRes); err != nil {
				return nil, err
			}
			if permRes.Outcome.Outcome != "selected" || permRes.Outcome.OptionID != "allow-1" {
				_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       acp.TextBlock("permission-rejected"),
					},
				})
				return acp.SessionPromptResult{StopReason: "end_turn"}, nil
			}

			httpSrv := curMCP[0]
			reqBody, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params": map[string]any{
					"name": "vantaloom_write_file",
					"arguments": map[string]any{
						"path":    "via_http.txt",
						"content": "line1\nline2-from-http-mcp\nline3\n",
					},
				},
			})
			hReq, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, httpSrv.URL, bytes.NewReader(reqBody))
			hReq.Header.Set("Content-Type", "application/json")
			hReq.Header.Set(httpSrv.Headers[0].Name, httpSrv.Headers[0].Value)
			hResp, err := http.DefaultClient.Do(hReq)
			if err != nil {
				return nil, err
			}
			_ = hResp.Body.Close()

			eofLine := 0x7fffffff
			one := 1
			two := 2
			var eofRes, line2Res acp.FsReadTextFileResult
			if err := peer.Call(reqCtx, acp.MethodFsReadTextFile, acp.FsReadTextFileParams{
				SessionID: p.SessionID,
				Path:      targetAbs,
				Line:      &eofLine,
				Limit:     &one,
			}, &eofRes); err != nil {
				return nil, err
			}
			if err := peer.Call(reqCtx, acp.MethodFsReadTextFile, acp.FsReadTextFileParams{
				SessionID: p.SessionID,
				Path:      targetAbs,
				Line:      &two,
				Limit:     &one,
			}, &line2Res); err != nil {
				return nil, err
			}

			var tCreate acp.TerminalCreateResult
			if err := peer.Call(reqCtx, acp.MethodTerminalCreate, acp.TerminalCreateParams{
				SessionID: p.SessionID,
				Command:   "echo terminal-v1-ok",
				Cwd:       curCwd,
			}, &tCreate); err != nil {
				return nil, err
			}
			_ = peer.Call(reqCtx, acp.MethodTerminalWaitForExit, acp.TerminalIDParams{
				SessionID:  p.SessionID,
				TerminalID: tCreate.TerminalID,
			}, nil)
			var tOut acp.TerminalOutputResult
			_ = peer.Call(reqCtx, acp.MethodTerminalOutput, acp.TerminalIDParams{
				SessionID:  p.SessionID,
				TerminalID: tCreate.TerminalID,
			}, &tOut)
			_ = peer.Call(reqCtx, acp.MethodTerminalRelease, acp.TerminalIDParams{
				SessionID:  p.SessionID,
				TerminalID: tCreate.TerminalID,
			}, nil)

			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"session_id": p.SessionID,
				"update": map[string]any{
					"session_update": "tool_call",
					"tool_call_id":   "l3_patch_1",
					"title":          "apply_patch via_http.txt",
					"kind":           "edit",
					"status":         "completed",
					"raw_input": map[string]any{
						"patch": "*** Begin Patch\n*** Update File: via_http.txt\n@@ -1,1 +1,1 @@\n-line1\n+line1-patched\n*** End Patch",
					},
				},
			})

			msg := fmt.Sprintf("eofEmpty=%v|line2=%s|term=%v",
				eofRes.Content == "",
				strings.TrimSpace(line2Res.Content),
				strings.Contains(tOut.Output, "terminal-v1-ok"),
			)
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       acp.TextBlock(msg),
				},
			})
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil

		case "v1_write_denied":
			targetAbs := filepath.Join(curCwd, "forbidden.txt")
			err := peer.Call(reqCtx, acp.MethodFsWriteTextFile, acp.FsWriteTextFileParams{
				SessionID: p.SessionID,
				Path:      targetAbs,
				Content:   "should-not-exist",
			}, &acp.FsWriteTextFileResult{})
			msg := "write-unexpectedly-succeeded"
			if err != nil {
				msg = "write-blocked:" + err.Error()
			}
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       acp.TextBlock(msg),
				},
			})
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil

		case "stderr_per_turn":
			var text strings.Builder
			for _, b := range p.Prompt {
				text.WriteString(b.Text)
			}
			mark := "turn-one"
			if strings.Contains(text.String(), "second") {
				mark = "turn-two"
			}
			fmt.Fprintf(os.Stderr, "stderr-during-%s\n", mark)
			time.Sleep(300 * time.Millisecond) // let the host read the line before the answer
			if mark == "turn-two" {
				return nil, errors.New("upstream broke")
			}
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")}})
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil

		case "stream_10k":
			for i := range 10000 {
				_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       acp.TextBlock("x"),
					},
				})
				if i%2000 == 0 {
					time.Sleep(5 * time.Millisecond)
				}
			}
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil

		case "cancel_dangling":
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "dangling_1",
					"title":         "Long running tool",
					"kind":          "execute",
					"status":        "in_progress",
				},
			})
			<-reqCtx.Done()
			return nil, reqCtx.Err()

		case "crash_mid_approval":
			var sleepBin string
			var sleepArgs []string
			if runtime.GOOS == "windows" {
				if pwsh, ok := proc.ResolveExecutable("pwsh.exe"); ok {
					sleepBin = pwsh
					sleepArgs = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 30"}
				} else {
					sleepBin = "ping.exe"
					sleepArgs = []string{"-n", "30", "127.0.0.1"}
				}
			} else {
				sleepBin = "/bin/sleep"
				sleepArgs = []string{"30"}
			}
			grandMP, err := proc.Start(context.Background(), proc.Spec{
				Path: sleepBin,
				Args: sleepArgs,
				Dir:  curCwd,
			})
			if err == nil {
				_ = os.WriteFile(filepath.Join(curCwd, "grandchild.pid"), []byte(strconv.Itoa(grandMP.PID())), 0o644)
			}
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "crash_tool_1",
					"title":         "Dangerous op before crash",
					"kind":          "execute",
					"status":        "in_progress",
				},
			})
			go func() {
				time.Sleep(120 * time.Millisecond)
				os.Exit(137)
			}()
			var dummy acp.RequestPermissionResult
			_ = peer.Call(reqCtx, acp.MethodSessionRequestPermission, acp.RequestPermissionParams{
				SessionID: p.SessionID,
				ToolCall:  acp.PermissionToolCall{ToolCallID: "crash_perm_1", Title: "Will crash while waiting", Kind: "execute"},
				Options:   []acp.PermissionOption{{OptionID: "a", Kind: "allow_once"}},
			}, &dummy)
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil
		}

		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")}})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})

	_ = peer.Serve(ctx)
	os.Exit(0)
}

func setupTestHost(t *testing.T) (*Handler, *memConvRecorder, *testHarnessStub, func()) {
	t.Helper()
	rec := newMemConvRecorder()
	hStub := newTestHarnessStub()

	mux := http.NewServeMux()
	convPath, convHandler := conversationsv1connect.NewConversationsServiceHandler(rec)
	mux.Handle(convPath, convHandler)

	harPath, harHandler := harnessv1connect.NewHarnessServiceHandler(hStub)
	mux.Handle(harPath, harHandler)

	adPath, adHandler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID:                "builtin.acp-claude-code",
		RuntimeID:               "claude-code",
		DisplayName:             "Claude Code",
		GovernanceTier:          acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_L1_STRIPPABLE,
		CandidateBins:           []string{"claude-agent-acp"},
		SupportsMcpOverACP:      true,
		SupportsGatewayOverride: true,
		// Resolve nothing on this machine: scanning the real PATH makes DescribeAdapter depend on what happens to be
		// installed here and, on a loaded machine, outlast acp-host's 3s probe. Every turn here runs a CustomCommand.
		ResolveExecutable: func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return "", false },
	}))
	mux.Handle(adPath, adHandler)

	srv := httptest.NewServer(mux)
	pooledHC := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 128,
			IdleConnTimeout:     3 * time.Second,
			DisableCompression:  true,
		},
	}

	convCli := conversationsv1connect.NewConversationsServiceClient(pooledHC, srv.URL)
	harCli := harnessv1connect.NewHarnessServiceClient(pooledHC, srv.URL)
	adCli := acp_hostv1connect.NewAcpAdapterServiceClient(pooledHC, srv.URL)

	dataDir := t.TempDir()
	h, err := NewHandler(dataDir, Options{
		SessionFiles:  testSessionFiles(t),
		ConvClient:    convCli,
		HarnessClient: harCli,
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"claude-code": adCli,
		},
	})
	if err != nil {
		srv.Close()
		t.Fatalf("NewHandler: %v", err)
	}
	cleanup := func() {
		_ = h.Close()
		srv.Close()
	}
	return h, rec, hStub, cleanup
}

// agentTestTimeout bounds a test's waits on its helper agent processes. It is generous (a loaded machine slows
// process start-up and every pipe round trip by orders of magnitude) yet well inside go test's own -timeout, so a
// stuck turn fails its own test with the step that stuck instead of stalling the package until it is killed.
const agentTestTimeout = 3 * time.Minute

func agentTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), agentTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

func helperCommand(mode string) *acphostv1.CustomRuntimeCommand {
	return &acphostv1.CustomRuntimeCommand{
		Path: os.Args[0],
		Args: []string{"-test.run=^TestHelperACPServerProcess$"},
		Env: map[string]string{
			"VTL_TEST_ACP_HELPER_MODE": mode,
		},
	}
}

func TestRealACPSubprocessBidirectionalEqualRightsAndRuntimeOverrides(t *testing.T) {
	h, rec, hStub, cleanup := setupTestHost(t)
	defer cleanup()

	ctx := agentTestContext(t)

	// 1. Verify `ListAgentRuntimes` does NOT fabricate phantom `vantaloom` when `!hasVantaloomAdapter`, discovering only `acp.adapter.claude-code`
	rtRes, err := h.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{}))
	if err != nil || len(rtRes.Msg.GetRuntimes()) != 1 || rtRes.Msg.GetRuntimes()[0].GetId() != "claude-code" {
		t.Fatalf("unexpected ListAgentRuntimes: %+v (err=%v)", rtRes, err)
	}
	if rtRes.Msg.GetRuntimes()[0].GetAdapterPluginId() != "builtin.acp-claude-code" {
		t.Fatalf("expected AdapterPluginId=builtin.acp-claude-code, got %q", rtRes.Msg.GetRuntimes()[0].GetAdapterPluginId())
	}

	// 2. Verify user-editable `UpsertRuntimeOverride` registers a custom ACP client & `DeleteRuntimeOverride` removes it!
	_, err = h.UpsertRuntimeOverride(ctx, connect.NewRequest(&acphostv1.UpsertRuntimeOverrideRequest{
		OverrideConfig: &acphostv1.RuntimeOverrideConfig{
			RuntimeId:          "my-custom-acp",
			DisplayName:        "My Custom ACP Agent",
			ExecutablePath:     os.Args[0],
			DefaultArgs:        []string{"-test.run=^TestHelperACPServerProcess$"},
			IsCustomClient:     true,
			SupportsMcpOverAcp: true,
		},
	}))
	if err != nil {
		t.Fatalf("UpsertRuntimeOverride: %v", err)
	}
	rtRes2, err := h.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{ForceRefresh: true}))
	if err != nil || len(rtRes2.Msg.GetRuntimes()) != 2 || !rtRes2.Msg.GetRuntimes()[1].GetIsCustomClient() || !rtRes2.Msg.GetRuntimes()[1].GetInstalled() {
		t.Fatalf("expected custom ACP client in ListAgentRuntimes, got %+v (%v)", rtRes2, err)
	}
	_, err = h.DeleteRuntimeOverride(ctx, connect.NewRequest(&acphostv1.DeleteRuntimeOverrideRequest{RuntimeId: "my-custom-acp"}))
	if err != nil {
		t.Fatalf("DeleteRuntimeOverride: %v", err)
	}

	// 3. Tier L1 stripped native tools + stateless MCP-over-ACP + `.vtlx` Supersede + M12 `providers/set`
	ws := t.TempDir()
	helloFile := filepath.Join(ws, "hello.txt")
	if err := os.WriteFile(helloFile, []byte("hello before world\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-l1",
		RoundId:           "round-1",
		RuntimeId:         "claude-code",
		PromptText:        "Run L1 MCP-over-ACP test",
		WorkspaceRoots:    []string{ws},
		StripNativeTools:  true,
		GatewayBaseUrl:    "http://127.0.0.1:8790/v3/llm-proxy",
		GatewayApiType:    "anthropic",
		CustomCommand:     helperCommand("l1_mcp_over_acp"),
		WaitUntilComplete: true,
	}))
	if err != nil {
		t.Fatalf("StartTurn L1 failed: %v", err)
	}
	if res.Msg.GetStopReason() != "end_turn" || len(res.Msg.GetPrefixSha256()) != 64 {
		t.Fatalf("unexpected StartTurn response: %+v", res.Msg)
	}

	diskBytes, err := os.ReadFile(helloFile)
	if err != nil || string(diskBytes) != "hello after-mcp-over-acp world\n" {
		t.Fatalf("expected file edited via MCP-over-ACP EditGuard, got %q (err=%v)", string(diskBytes), err)
	}

	evs := rec.snapshotEvents("conv-l1")
	var replyText string
	for _, e := range evs {
		if e.Kind == "assistant" {
			replyText = e.Title
		}
	}
	for _, sub := range []string{
		"discover=2026-07-28",
		"stripped=true",
		"sp=append",
		"gw=http://127.0.0.1:8790/v3/llm-proxy|anthropic",
		"k8s=pod-healthy:api-0",
		"grep=superseded-ast-grep-hit",
	} {
		if !strings.Contains(replyText, sub) {
			t.Fatalf("assistant reply %q missing expected %q", replyText, sub)
		}
	}

	// 4. Verify strict D-15 `CheckActionGrant` enforcement blocks `fs/write_text_file` when denied by `core.harness`!
	hStub.denyWrites.Store(true)
	_, err = h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-denied",
		RoundId:           "round-denied",
		RuntimeId:         "claude-code",
		PromptText:        "Attempt forbidden v1 write",
		WorkspaceRoots:    []string{ws},
		CustomCommand:     helperCommand("v1_write_denied"),
		WaitUntilComplete: true,
	}))
	if err != nil {
		t.Fatalf("StartTurn v1_write_denied failed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(ws, "forbidden.txt")); !os.IsNotExist(statErr) {
		t.Fatal("expected forbidden.txt write to be blocked by HarnessService.CheckActionGrant!")
	}
	hStub.denyWrites.Store(false)
}

func TestRealACPSubprocessHTTPMCPApprovalV1DelegationAndL3Diff(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()

	ctx := agentTestContext(t)
	ws := t.TempDir()
	_, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-http",
		RoundId:           "round-http-1",
		RuntimeId:         "claude-code",
		PromptText:        "Run HTTP MCP + Approval + v1 fs/terminal + L3 patch",
		WorkspaceRoots:    []string{ws},
		CustomCommand:     helperCommand("http_mcp_and_v1_approval"),
		WaitUntilComplete: false,
	}))
	if err != nil {
		t.Fatalf("StartTurn HTTP failed: %v", err)
	}

	var approvalID string
	approvalDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(approvalDeadline) {
		for _, e := range rec.snapshotEvents("conv-http") {
			if e.Kind == "approval" && e.Status == "pending" {
				var meta struct {
					ApprovalID string `json:"approvalId"`
				}
				_ = json.Unmarshal([]byte(e.Meta), &meta)
				approvalID = meta.ApprovalID
				break
			}
		}
		if approvalID != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatal("timed out waiting for pending approval event")
	}

	decRes, err := h.DecideAcpApproval(ctx, connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
		ConversationId: "conv-http",
		ApprovalId:     approvalID,
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	}))
	if err != nil || !decRes.Msg.GetResolved() {
		t.Fatalf("DecideAcpApproval failed: res=%+v err=%v", decRes, err)
	}

	// Its own deadline: the turn after the approval must not live on what the approval wait left over.
	var reply string
	var hasReconstructedChange bool
	replyDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(replyDeadline) {
		evs := rec.snapshotEvents("conv-http")
		for _, e := range evs {
			if e.Kind == "assistant" {
				reply = e.Title
			}
			if e.Kind == "change" && strings.Contains(e.PayloadJson, "via_http.txt") {
				hasReconstructedChange = true
			}
		}
		if reply != "" && !rec.isRunning("conv-http") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if reply != "eofEmpty=true|line2=line2-from-http-mcp|term=true" {
		t.Fatalf("unexpected HTTP MCP + v1 reply: %q", reply)
	}
	if !hasReconstructedChange {
		t.Fatal("expected Tier L3 Codex apply_patch raw_input to reconstruct `kind: change` file diff payload")
	}

	auditFile := filepath.Join(h.dataDir, "acp-host", "audit.ndjson")
	seqCount, err := security.VerifyFile(auditFile)
	if err != nil || seqCount < 1 {
		t.Fatalf("AuditLedger verification failed: count=%d err=%v", seqCount, err)
	}
}

func TestStreaming10kCoalescingCancelAndCrashZeroOrphans(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()

	ctx := agentTestContext(t)
	ws := t.TempDir()

	// 1. 10,000 streaming chunks coalescing benchmark
	rec.patchCount.Store(0)
	_, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-10k",
		RoundId:           "r-10k",
		RuntimeId:         "codex",
		PromptText:        "Stream 10k chunks",
		WorkspaceRoots:    []string{ws},
		CustomCommand:     helperCommand("stream_10k"),
		WaitUntilComplete: true,
	}))
	if err != nil {
		t.Fatalf("10k stream turn failed: %v", err)
	}
	var gotLen int
	for _, e := range rec.snapshotEvents("conv-10k") {
		if e.Kind == "assistant" {
			gotLen = len(e.Title)
		}
	}
	if gotLen != 10000 {
		t.Fatalf("expected exact 10000 streamed chars, got %d", gotLen)
	}
	patches := rec.patchCount.Load()
	if patches >= 1000 {
		t.Fatalf("expected 35ms streaming coalescer to reduce 10k chunks to << 1000 patches, got %d", patches)
	}

	// 2. Mid-turn CancelTurn (`W-09` dangling tool convergence)
	_, err = h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-cancel",
		RoundId:           "r-cancel",
		RuntimeId:         "codex",
		PromptText:        "Start dangling tool",
		WorkspaceRoots:    []string{ws},
		CustomCommand:     helperCommand("cancel_dangling"),
		WaitUntilComplete: false,
	}))
	if err != nil {
		t.Fatalf("StartTurn cancel_dangling: %v", err)
	}
	startedDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(startedDeadline) {
		if len(rec.snapshotEvents("conv-cancel")) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cRes, err := h.CancelTurn(ctx, connect.NewRequest(&acphostv1.CancelTurnRequest{
		ConversationId: "conv-cancel",
	}))
	if err != nil || !cRes.Msg.GetCancelled() {
		t.Fatalf("CancelTurn failed: %+v (%v)", cRes, err)
	}
	stoppedDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(stoppedDeadline) {
		if !rec.isRunning("conv-cancel") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The user's stop: the dangling call ends as stopped (status done, phase stopped) — nothing failed.
	var toolConverged bool
	for _, e := range rec.snapshotEvents("conv-cancel") {
		if e.Kind == "tool" && e.Status == "done" && e.ToolPhase == toolPhaseStopped {
			toolConverged = true
		}
	}
	if !toolConverged {
		t.Fatal("expected W-09 dangling tool_call to converge to stopped on CancelTurn")
	}

	// 3. Child ACP process crash mid-approval + grandchild process tree reaping (`0` orphans!)
	crashDir := t.TempDir()
	_, err = h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-crash",
		RoundId:           "r-crash",
		RuntimeId:         "claude-code",
		PromptText:        "Crash while waiting for approval",
		WorkspaceRoots:    []string{crashDir},
		CustomCommand:     helperCommand("crash_mid_approval"),
		WaitUntilComplete: false,
	}))
	if err != nil {
		t.Fatalf("StartTurn crash_mid_approval: %v", err)
	}

	time.Sleep(150 * time.Millisecond)
	crashDeadline := time.Now().Add(time.Minute)
	for time.Now().Before(crashDeadline) {
		evs := rec.snapshotEvents("conv-crash")
		hasFailedApproval := false
		for _, e := range evs {
			if e.Kind == "approval" && e.Status == "failed" {
				hasFailedApproval = true
			}
		}
		if hasFailedApproval && !rec.isRunning("conv-crash") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if rec.isRunning("conv-crash") {
		t.Fatal("conversation remained stuck in running=true after child ACP crash")
	}

	pidBytes, err := os.ReadFile(filepath.Join(crashDir, "grandchild.pid"))
	if err == nil {
		grandPID, _ := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
		if grandPID > 0 {
			reapDeadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(reapDeadline) {
				if !isPIDAliveTest(grandPID) {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
			if isPIDAliveTest(grandPID) {
				t.Fatalf("orphan grandchild process PID %d survived ACP parent crash!", grandPID)
			}
		}
	}
}

func TestFailClosedVaultProxyHarnessAndUnboundWorkspaceIsolation(t *testing.T) {
	// 1. Corrupt master.key MUST fail fast rather than regenerating and silently losing secrets
	corruptDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(corruptDir, "acp-host"), 0o700)
	_ = os.WriteFile(filepath.Join(corruptDir, "acp-host", "master.key"), []byte("not-32-bytes"), 0o600)
	if _, err := NewHandler(corruptDir, Options{}); err == nil {
		t.Fatal("expected NewHandler to fail fast on corrupt master.key")
	}

	// 2. Configured ProxyId with nil proxyClient MUST abort rather than leaking real host IP
	hNoProxy, err := NewHandler(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hNoProxy.Close() }()

	if _, pErr := hNoProxy.resolveOutboundProxyURL(context.Background(), "corp-socks-1"); pErr == nil {
		t.Fatal("expected resolveOutboundProxyURL to fail closed when proxyClient is nil")
	}
	if allowed, _, gErr := hNoProxy.checkActionGrant(
		context.Background(),
		"conv-1",
		"rm",
		"rm",
		"rm -rf",
		harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	); allowed || gErr == nil {
		t.Fatal("expected checkActionGrant to fail closed when harnessClient is nil")
	}

	// 3. Unbound workspace (len(roots) == 0) MUST NOT expose h.dataDir and MUST append [Workspace Status] notice
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	_, err = h.StartTurn(agentTestContext(t), connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-unbound",
		RoundId:           "r-unbound",
		RuntimeId:         "claude-code",
		PromptText:        "hello without workspace",
		WorkspaceRoots:    nil,
		CustomCommand:     helperCommand("default"),
		WaitUntilComplete: true,
	}))
	if err != nil {
		t.Fatalf("StartTurn unbound failed: %v", err)
	}
	h.sessMu.Lock()
	sess := h.sessions["conv-unbound"]
	h.sessMu.Unlock()
	if sess == nil {
		t.Fatal("expected active session for conv-unbound")
	}
	// No folder selected: the conversation's scratchpad is its only root and the working directory.
	scratch := h.scratchpadOf("conv-unbound")
	if scratch == "" || sess.workspaceRoot != scratch || len(sess.workspaceRoots) != 1 || sess.workspaceRoots[0] != scratch {
		t.Fatalf("expected the scratchpad %q as the only root, got %q / %+v", scratch, sess.workspaceRoot, sess.workspaceRoots)
	}
	if filepath.Clean(sess.processCwd) != scratch || !strings.HasSuffix(scratch, "scratchpad") {
		t.Fatalf("expected the scratchpad as working directory, got %q", sess.processCwd)
	}
	cleanDataDir := strings.ToLower(filepath.Clean(h.dataDir))
	if strings.HasPrefix(strings.ToLower(scratch), cleanDataDir+string(filepath.Separator)) {
		t.Fatalf("the scratchpad comes from session-files, not acp-host's own data dir: %q", scratch)
	}
}

// mountBuiltinAdapter mounts an adapter describing the Vantaloom agent (kind BUILTIN, sub-agents run by the host, no
// official subscription) — the host reads "Vantaloom's own agent" from the descriptor, not from the runtime id (B1).
func mountBuiltinAdapter(t *testing.T, h *Handler) {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID:                "builtin.acp-vantaloom",
		RuntimeID:               "vantaloom",
		DisplayName:             "Vantaloom",
		RuntimeKind:             acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_BUILTIN,
		DispatchesHostSubagents: true,
		ResolveExecutable:       func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return "", false },
	}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h.SetDirectAdapter("vantaloom", acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL))
}
