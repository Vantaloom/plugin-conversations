package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	modelgatewayv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
	"vantaloom.dev/sdk/go/node"
)

const remoteSubagentToolName = "vantaloom_remote_subagent"

// CapabilityHandler exposes `vantaloom_remote_subagent` on `core.harness` so 3rd-party ACP agents
// (`claude-code`, `codex`, `antigravity`, which do not call ACP `_vantaloom/subagent/run` natively)
// can delegate foreground or background sub-agent tasks onto authorized remote machines.
type CapabilityHandler struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	host *Handler
}

func NewCapabilityHandler(host *Handler) *CapabilityHandler {
	return &CapabilityHandler{host: host}
}

func (c *CapabilityHandler) DescribeCapabilities(
	_ context.Context,
	_ *connect.Request[harnessv1.DescribeCapabilitiesRequest],
) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	const owner = "builtin.acp"
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      owner,
		PluginVersion: "3.1.0",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{
				Name:               remoteSubagentToolName,
				Title:              "Spawn Sub-Agent on Authorized Remote Machine",
				Description:        "Delegate a self-contained task to a sub-agent running directly on an authorized remote machine (`machine`). Leave `background: false` (default) to wait for its final report; set `background: true` to launch asynchronously (its report wakes you when finished). Use your native sub-agent tool for local sub-agents.",
				InputSchemaJson:    `{"type":"object","properties":{"machine":{"type":"string","description":"Authorized remote machine ID to spawn the sub-agent on"},"prompt":{"type":"string","description":"Clear, self-contained task brief and expected report"},"description":{"type":"string","description":"Short 3-6 word title shown in the UI"},"background":{"type":"boolean","description":"Set true to run asynchronously in the background"},"model":{"type":"string","description":"Optional sub-agent model alias or ID"},"effort":{"type":"string","description":"Optional reasoning effort"},"folders":{"type":"array","items":{"type":"string"},"description":"Optional workspace folders on the remote machine"}},"required":["machine","prompt"]}`,
				RiskLevel:          harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
				OwnerPluginId:      owner,
				CrossAgent:         true,
				AlwaysLoad:         true,
				RemoteMachinesOnly: true,
			},
		},
	}), nil
}

func (c *CapabilityHandler) InvokeCapabilityTool(
	ctx context.Context,
	req *connect.Request[harnessv1.InvokeCapabilityToolRequest],
) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	msg := req.Msg
	if strings.TrimSpace(msg.GetToolName()) != remoteSubagentToolName {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: fmt.Sprintf("acp-host: unknown capability tool %q", msg.GetToolName()),
			IsError:     true,
		}), nil
	}
	convID := strings.TrimSpace(msg.GetConversationId())
	if convID == "" {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "vantaloom_remote_subagent requires an active conversation_id",
			IsError:     true,
		}), nil
	}
	var args struct {
		Machine     string   `json:"machine"`
		Prompt      string   `json:"prompt"`
		Description string   `json:"description"`
		Background  bool     `json:"background"`
		Model       string   `json:"model"`
		Effort      string   `json:"effort"`
		Folders     []string `json:"folders"`
	}
	raw := strings.TrimSpace(msg.GetArgumentsJson())
	if raw == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: fmt.Sprintf("invalid %s arguments: %v", remoteSubagentToolName, err),
			IsError:     true,
		}), nil
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "prompt is required",
			IsError:     true,
		}), nil
	}
	selfID := c.host.env.EffectiveNodeID()
	targetMachine := strings.TrimSpace(args.Machine)
	if targetMachine == "" || node.IsLocal(targetMachine, selfID) {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "vantaloom_remote_subagent requires an authorized remote machine ID (`machine`); use your native sub-agent tool for local sub-agents",
			IsError:     true,
		}), nil
	}

	template, parentEventID, roots, tErr := c.resolveParentTurnTemplate(ctx, convID, strings.TrimSpace(msg.GetToolCallId()), msg.GetWorkspaceRoots())
	if tErr != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: tErr.Error(),
			IsError:     true,
		}), nil
	}

	res, err := c.host.runSubagent(ctx, subagentSpec{
		parentID:      convID,
		parentEventID: parentEventID,
		template:      template,
		roots:         roots,
		title:         subagentTitle(args.Description, prompt),
		prompt:        prompt,
		background:    args.Background,
		model:         strings.TrimSpace(args.Model),
		effort:        strings.TrimSpace(args.Effort),
		machine:       targetMachine,
		folders:       slices.Clone(args.Folders),
	})
	if err != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: err.Error(),
			IsError:     true,
		}), nil
	}
	outJSON, _ := json.Marshal(res)
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
		ContentText: string(outJSON),
	}), nil
}

func (c *CapabilityHandler) resolveParentTurnTemplate(
	ctx context.Context,
	convID, toolCallID string,
	fallbackRoots []string,
) (*acphostv1.StartTurnRequest, string, []string, error) {
	if sess := c.host.liveSession(convID); sess != nil {
		sess.mu.Lock()
		var parentEventID string
		var tmpl *acphostv1.StartTurnRequest
		if ts := sess.activeTurn; ts != nil {
			if toolCallID != "" {
				if tc := ts.openTools[toolCallID]; tc != nil {
					parentEventID = tc.eventID
				}
			}
			if ts.reqSnap != nil {
				tmpl = ts.reqSnap.CloneVT()
			}
		}
		roots := slices.Clone(sess.workspaceRoots)
		rtID := sess.runtimeID
		modeID := ""
		if sess.activeTurn != nil {
			modeID = sess.activeTurn.modeID
		}
		launchCfg := sess.launchConfigJSON
		sess.mu.Unlock()
		if len(roots) == 0 {
			roots = slices.Clone(fallbackRoots)
		}
		if tmpl != nil {
			return tmpl, parentEventID, roots, nil
		}
		return &acphostv1.StartTurnRequest{
			ConversationId:   convID,
			RuntimeId:        rtID,
			ModeId:           modeID,
			WorkspaceRoots:   roots,
			LaunchConfigJson: launchCfg,
		}, parentEventID, roots, nil
	}

	if c.host.convClient == nil {
		return nil, "", nil, errors.New("conversations service unavailable")
	}
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cRes, err := c.host.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil || cRes.Msg.GetConversation() == nil {
		return nil, "", nil, fmt.Errorf("load parent conversation %s: %w", convID, err)
	}
	item := cRes.Msg.GetConversation()
	roots := slices.Clone(item.GetWorkspaceRoots())
	if len(roots) == 0 {
		roots = slices.Clone(fallbackRoots)
	}
	return &acphostv1.StartTurnRequest{
		ConversationId:   convID,
		RuntimeId:        item.GetRuntime(),
		ModelId:          item.GetActiveModelId(),
		Effort:           item.GetActiveEffort(),
		WorkspaceRoots:   roots,
		LaunchConfigJson: item.GetLaunchConfigJson(),
	}, "", roots, nil
}

// resolveRemoteSubagentModel maps `<homeChannelId>::<modelSlug>` to `<remoteChannelId>::<modelSlug>` when
// the target machine configured the same model slug under a different local channel ID (strictly 1:1 exact slug match, zero blind fallback).
func (h *Handler) resolveRemoteSubagentModel(ctx context.Context, targetNode, childModel string) string {
	idx := strings.Index(childModel, "::")
	if idx <= 0 || idx+2 >= len(childModel) || h.gatewayClient == nil {
		return childModel
	}
	homeChID := strings.TrimSpace(childModel[:idx])
	slug := strings.TrimSpace(childModel[idx+2:])
	if slug == "" {
		return childModel
	}
	gCtx, cancel := context.WithTimeout(node.WithTargetNode(ctx, targetNode), 2500*time.Millisecond)
	defer cancel()
	res, err := h.gatewayClient.ListModelChannels(gCtx, connect.NewRequest(&modelgatewayv1.ListModelChannelsRequest{
		Target: &commonv1.NodeTarget{NodeId: targetNode},
	}))
	if err != nil {
		return childModel
	}
	var matchingChannels []string
	for _, ch := range res.Msg.GetChannels() {
		if ch == nil || !ch.GetEnabled() {
			continue
		}
		hasModel := slices.ContainsFunc(ch.GetUsableModels(), func(um *modelgatewayv1.ChannelUsableModel) bool {
			return strings.EqualFold(strings.TrimSpace(um.GetModelId()), slug)
		})
		if hasModel {
			if ch.GetChannelId() == homeChID {
				return childModel
			}
			matchingChannels = append(matchingChannels, ch.GetChannelId())
		}
	}
	if len(matchingChannels) == 1 {
		return matchingChannels[0] + "::" + slug
	}
	return childModel
}
