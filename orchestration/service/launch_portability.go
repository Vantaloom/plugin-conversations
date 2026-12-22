package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/node"
)

type acpRuntimeLister interface {
	ListAgentRuntimes(context.Context, *connect.Request[acphostv1.ListAgentRuntimesRequest]) (*connect.Response[acphostv1.ListAgentRuntimesResponse], error)
}

type portableLaunchSnapshot struct {
	Version                      int    `json:"version"`
	CapturedAtUnixMs             int64  `json:"capturedAtUnixMs,omitempty"`
	SourceKind                   string `json:"sourceKind,omitempty"`
	RuntimeID                    string `json:"runtimeId,omitempty"`
	BaseRuntimeID                string `json:"baseRuntimeId,omitempty"`
	AdapterPluginID              string `json:"adapterPluginId,omitempty"`
	SourceDisplayName            string `json:"sourceDisplayName,omitempty"`
	TrackMode                    string `json:"trackMode,omitempty"`
	ExecutablePath               string `json:"executablePath,omitempty"`
	ResolvedBinaryPath           string `json:"resolvedBinaryPath,omitempty"`
	LaunchAlias                  string `json:"launchAlias,omitempty"`
	ProxyID                      string `json:"proxyId,omitempty"`
	PreserveNativeToolsInGateway *bool  `json:"preserveNativeToolsInGateway,omitempty"`
	DirectBaseURL                string `json:"directBaseUrl,omitempty"`
}

func sameMachineNode(nodeA, nodeB, selfID string) bool {
	a := strings.TrimSpace(nodeA)
	b := strings.TrimSpace(nodeB)
	if (a == "" || node.IsLocal(a, selfID)) && (b == "" || node.IsLocal(b, selfID)) {
		return true
	}
	return node.NormalizeID(a) == node.NormalizeID(b)
}

// sanitizeLaunchForTargetNode strips machine-local ConnectionPoolKey, executable paths, and proxy IDs when creating
// or forking a conversation onto a different machine (`H-02`), resolving derived runtime IDs to a runtime available
// on the target machine (or falling back to `baseRuntimeId`).
func (h *Handler) sanitizeLaunchForTargetNode(
	ctx context.Context,
	srcNode, dstNode string,
	runtimeID, runtimeName, connPoolKey, launchConfigJSON string,
) (outRuntime, outRuntimeName, outPoolKey, outLaunchJSON string) {
	selfID := h.selfNodeID()
	if sameMachineNode(srcNode, dstNode, selfID) {
		return runtimeID, runtimeName, connPoolKey, launchConfigJSON
	}

	outRuntime = strings.TrimSpace(runtimeID)
	outRuntimeName = runtimeName
	outPoolKey = ""

	trimmed := strings.TrimSpace(launchConfigJSON)
	var snap portableLaunchSnapshot
	hasSnap := false
	if trimmed != "" && trimmed != "{}" {
		if json.Unmarshal([]byte(trimmed), &snap) == nil &&
			(snap.Version > 0 || snap.RuntimeID != "" || snap.BaseRuntimeID != "" || snap.TrackMode != "") {
			hasSnap = true
		}
	}

	baseRtID := strings.TrimSpace(snap.BaseRuntimeID)
	if lister, ok := h.waker.(acpRuntimeLister); ok && outRuntime != "" {
		rCtx, cancel := context.WithTimeout(ctxForNode(ctx, dstNode, selfID), 2*time.Second)
		res, err := lister.ListAgentRuntimes(rCtx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{}))
		cancel()
		if err == nil {
			foundExact := false
			foundBase := false
			var baseName string
			for _, rt := range res.Msg.GetRuntimes() {
				if strings.EqualFold(strings.TrimSpace(rt.GetId()), outRuntime) {
					foundExact = true
					break
				}
				if baseRtID != "" && strings.EqualFold(strings.TrimSpace(rt.GetId()), baseRtID) {
					foundBase = true
					baseName = rt.GetName()
				}
			}
			if !foundExact && baseRtID != "" && (foundBase || len(res.Msg.GetRuntimes()) > 0) {
				outRuntime = baseRtID
				if strings.TrimSpace(baseName) != "" {
					outRuntimeName = baseName
				}
			}
		}
	} else if baseRtID != "" && baseRtID != outRuntime && strings.EqualFold(strings.TrimSpace(snap.SourceKind), "derived") {
		outRuntime = baseRtID
	}

	if !hasSnap {
		return outRuntime, outRuntimeName, outPoolKey, ""
	}
	snap.ExecutablePath = ""
	snap.ResolvedBinaryPath = ""
	snap.ProxyID = ""
	if outRuntime != "" {
		snap.RuntimeID = outRuntime
	}
	if b, err := json.Marshal(snap); err == nil {
		outLaunchJSON = string(b)
	}
	return outRuntime, outRuntimeName, outPoolKey, outLaunchJSON
}
