package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

// browserPageTokenRe matches canonical Vantaloom browser page IDs (`page-<digits>`, `page-<6hex>-<digits>`,
// `page-pop-<digits>`, `page-pop-<6hex>-<digits>`). Boundary checks in `rewriteBrowserPageTokens` ensure URLs
// (`https://site.test/docs/page-2`), HTML attributes (`class="page-1"`), and CSS classes (`my-page-1`) are untouched.
var browserPageTokenRe = regexp.MustCompile(`page-(?:pop-)?(?:[0-9a-f]{1,6}-)?[0-9]+`)

func (h *Handler) remoteHarnessClientFor(targetNode string) harnessv1connect.HarnessServiceClient {
	if h.remoteHarnessFn != nil {
		return h.remoteHarnessFn(targetNode)
	}
	return h.remoteHarness
}

func (h *Handler) invokeRemoteStage2(ctx context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
	targetNode := node.NormalizeID(req.TargetNodeID)
	cli := h.remoteHarnessClientFor(targetNode)
	if cli == nil {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("harness: remote harness transport is not configured for machine %q", targetNode),
			IsError:     true,
		}, nil
	}

	rCtx := node.WithTargetNode(ctx, targetNode)
	stage2Req := connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		Meta: &commonv1.CommandMeta{
			CommandId:    req.ToolCallID,
			TargetNodeId: targetNode,
		},
		ConversationId:  req.ConversationID,
		SessionId:       req.ACPSessionID,
		ToolCallId:      req.ToolCallID,
		WorkspaceRoot:   req.WorkspaceRoot,
		WorkspaceRoots:  slices.Clone(req.WorkspaceRoots),
		ToolName:        req.ToolName,
		ArgumentsJson:   string(stripMachineForTarget(req.Arguments)),
		PreAuthorized:   true,
		RoundId:         req.RoundID,
		ModeId:          req.ModeID,
		AgentKind:       req.AgentKind,
		AgentNativeAuto: req.AgentNativeAuto,
		CallerNodeId:    h.selfNodeID(),
		TargetNodeId:    targetNode,
		ReadOnlyMount:   req.ReadOnlyMount,
	})
	stage2Req.Header().Set(node.HeaderHarnessStage2, "1")
	res, err := cli.CallCapabilityTool(rCtx, stage2Req)
	if err != nil {
		return harness.InvokeResponse{}, fmt.Errorf("harness: remote machine %q tool execution failed: %w", targetNode, err)
	}

	msg := res.Msg
	content := prefixRemoteStatefulHandles(targetNode, req.ToolName, msg.GetContentText())

	var outDiff *harness.ToolDiff
	if d := msg.GetDiff(); d != nil && d.GetPath() != "" {
		outDiff = &harness.ToolDiff{
			Path:    formatRemoteResultPath(targetNode, d.GetPath()),
			OldText: d.GetOldText(),
			NewText: d.GetNewText(),
		}
	}
	locs := make([]acp.ToolCallLocation, 0, len(msg.GetLocations()))
	for _, l := range msg.GetLocations() {
		locs = append(locs, acp.ToolCallLocation{
			Path: formatRemoteResultPath(targetNode, l.GetPath()),
			Line: int(l.GetLine()),
		})
	}
	images := make([]harness.ToolImage, 0, len(msg.GetImages()))
	for _, im := range msg.GetImages() {
		images = append(images, harness.ToolImage{
			MimeType: im.GetMimeType(), Data: im.GetData(),
			Width: int(im.GetWidth()), Height: int(im.GetHeight()),
		})
	}
	changes := make([]harness.ToolFileChange, 0, len(msg.GetChanges()))
	for _, ch := range msg.GetChanges() {
		changes = append(changes, harness.ToolFileChange{
			Path:        formatRemoteResultPath(targetNode, ch.GetPath()),
			Kind:        ch.GetKind(),
			UnifiedDiff: ch.GetUnifiedDiff(),
			Additions:   int(ch.GetAdditions()),
			Deletions:   int(ch.GetDeletions()),
			MutationID:  ch.GetMutationId(),
			NodeID:      targetNode,
		})
	}
	return harness.InvokeResponse{
		ContentText: content,
		IsError:     msg.GetIsError(),
		Diff:        outDiff,
		Locations:   locs,
		Images:      images,
		Changes:     changes,
	}, nil
}

func stripMachineForTarget(raw json.RawMessage) json.RawMessage {
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	deleteCIKey(obj, "machine")
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}

func formatRemoteResultPath(targetNode, rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "machine://") {
		return trimmed
	}
	return node.FormatWorkspaceURI(targetNode, trimmed)
}

func prefixHandle(targetNode, id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.Contains(trimmed, "::") {
		return id
	}
	return targetNode + "::" + trimmed
}

func prefixRemoteStatefulHandles(targetNode, toolName, content string) string {
	switch {
	case toolName == "vantaloom_exec" || toolName == "vantaloom_remote_exec" ||
		strings.HasPrefix(toolName, "vantaloom_process_") || strings.HasPrefix(toolName, "vantaloom_remote_process_"):
		var obj map[string]any
		if json.Unmarshal([]byte(content), &obj) == nil && obj != nil {
			if sid, ok := obj["shellId"].(string); ok && sid != "" {
				obj["shellId"] = prefixHandle(targetNode, sid)
				if b, err := json.Marshal(obj); err == nil {
					return string(b)
				}
			}
		}
	case strings.HasPrefix(toolName, "vantaloom_terminal_"):
		var obj map[string]any
		if json.Unmarshal([]byte(content), &obj) == nil && obj != nil {
			changed := false
			if term, ok := obj["terminal"].(map[string]any); ok {
				if id, ok := term["id"].(string); ok && id != "" {
					term["id"] = prefixHandle(targetNode, id)
					changed = true
				}
			}
			if list, ok := obj["terminals"].([]any); ok {
				for _, item := range list {
					if m, ok := item.(map[string]any); ok {
						if id, ok := m["id"].(string); ok && id != "" {
							m["id"] = prefixHandle(targetNode, id)
							changed = true
						}
					}
				}
			}
			if closedID, ok := obj["closed"].(string); ok && closedID != "" {
				obj["closed"] = prefixHandle(targetNode, closedID)
				changed = true
			}
			if changed {
				if b, err := json.Marshal(obj); err == nil {
					return string(b)
				}
			}
		}
	case strings.HasPrefix(toolName, "vantaloom_browser_"):
		return rewriteBrowserPageTokens(targetNode, content)
	}
	return content
}

func rewriteBrowserPageTokens(targetNode, content string) string {
	matches := browserPageTokenRe.FindAllStringIndex(content, -1)
	if len(matches) == 0 {
		return content
	}
	var out strings.Builder
	out.Grow(len(content) + len(matches)*(len(targetNode)+2))
	cursor := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if !isStandaloneBrowserPageToken(content, start, end) {
			continue
		}
		out.WriteString(content[cursor:start])
		out.WriteString(targetNode)
		out.WriteString("::")
		out.WriteString(content[start:end])
		cursor = end
	}
	if cursor == 0 {
		return content
	}
	out.WriteString(content[cursor:])
	return out.String()
}

func isStandaloneBrowserPageToken(s string, start, end int) bool {
	if end < len(s) {
		next := s[end]
		if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') ||
			next == '_' || next == '-' || next == '/' {
			return false
		}
	}
	if start == 0 {
		return true
	}
	prev := s[start-1]
	switch prev {
	case ' ', '\t', '\n', '\r', '(', '[', '{', ',', ';':
		return true
	case '"', '\'':
		// Reject HTML/DOM attributes like `class="page-1"` or `id='page-2'` while allowing JSON `"page_id":"page-1"` and `page_id "page-1"`.
		return start < 2 || s[start-2] != '='
	default:
		return false
	}
}
