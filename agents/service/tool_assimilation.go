package service

import (
	"context"
	"strings"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
)

var emptyToolProfile = harness.NewToolAssimilationProfile(nil, nil)

// ToolProfileFromDescriptor compiles an adapter's `AgentRuntimeDescriptor` (`mcp_mount_prefixes` +
// `tool_assimilation_rules`) into an immutable, non-nil `*harness.ToolAssimilationProfile` (B2).
// Returning a non-nil empty profile when `desc != nil` eliminates nil-vs-uninitialized ambiguity (P0-07).
func ToolProfileFromDescriptor(desc *acphostv1.AgentRuntimeDescriptor) *harness.ToolAssimilationProfile {
	if desc == nil {
		return emptyToolProfile
	}
	prefixes := desc.GetMcpMountPrefixes()
	protoRules := desc.GetToolAssimilationRules()
	if len(prefixes) == 0 && len(protoRules) == 0 {
		return emptyToolProfile
	}
	rules := make([]harness.ToolAssimilationRule, 0, len(protoRules))
	for _, pr := range protoRules {
		if pr == nil || len(pr.GetNativeNames()) == 0 {
			continue
		}
		rules = append(rules, harness.ToolAssimilationRule{
			NativeNames:      pr.GetNativeNames(),
			FlowKind:         pr.GetFlowKind(),
			ActionLabel:      pr.GetActionLabel(),
			ACPKind:          pr.GetAcpKind(),
			CanonicalTool:    pr.GetCanonicalTool(),
			Trait:            mapProtoToolTrait(pr.GetTrait()),
			SubagentDispatch: mapProtoSubagentDispatch(pr.GetSubagentDispatch()),
		})
	}
	return harness.NewToolAssimilationProfile(prefixes, rules)
}

func mapProtoToolTrait(t acphostv1.NativeToolTrait) harness.ToolTrait {
	switch t {
	case acphostv1.NativeToolTrait_NATIVE_TOOL_TRAIT_MCP_RESOURCE:
		return harness.ToolTraitMCPResource
	case acphostv1.NativeToolTrait_NATIVE_TOOL_TRAIT_TOOL_CATALOG_SEARCH:
		return harness.ToolTraitCatalogSearch
	case acphostv1.NativeToolTrait_NATIVE_TOOL_TRAIT_WEB_SEARCH:
		return harness.ToolTraitWebSearch
	case acphostv1.NativeToolTrait_NATIVE_TOOL_TRAIT_FREEFORM_PATCH:
		return harness.ToolTraitFreeformPatch
	case acphostv1.NativeToolTrait_NATIVE_TOOL_TRAIT_ACTION_ARG:
		return harness.ToolTraitActionArg
	default:
		return harness.ToolTraitNone
	}
}

func mapProtoSubagentDispatch(m acphostv1.SubagentDispatchMode) harness.SubagentDispatchMode {
	switch m {
	case acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_CALL_BOUND:
		return harness.SubagentDispatchCallBound
	case acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_DETACHED:
		return harness.SubagentDispatchDetached
	default:
		return harness.SubagentDispatchNone
	}
}

// toolProfileForRuntime resolves the base adapter's declarative `ToolAssimilationProfile` for a runtime ID.
// Checks persisted overrides' `BaseRuntimeId` first, then falls back to `<base>--<derived>` convention (P0-07 / P1-08).
func (h *Handler) toolProfileForRuntime(ctx context.Context, runtimeOrBaseID string) *harness.ToolAssimilationProfile {
	if h == nil {
		return emptyToolProfile
	}
	rt := strings.TrimSpace(runtimeOrBaseID)
	if rt == "" {
		return emptyToolProfile
	}
	resolved := h.resolveBaseRuntimeID(rt)
	base := adapterkit.ResolveBaseRuntimeID(resolved, "")
	return ToolProfileFromDescriptor(h.runtimeDescriptorOf(ctx, base))
}

// effectiveToolProfile returns the session's pre-resolved, immutable `ToolAssimilationProfile` in O(1) memory
// without ever performing ConnectRPC calls under session mutexes (P0-07).
func (s *managedACPSession) effectiveToolProfile() *harness.ToolAssimilationProfile {
	if s == nil || s.toolProfile == nil {
		return emptyToolProfile
	}
	return s.toolProfile
}
