import {
  AgentGovernanceTier,
  AgentRuntimeKind,
  type AgentRuntimeDescriptor,
} from "@vantaloom/contracts"

import type { AgentRuntime } from "../../modules/acp/api"
import { type AcpAgentKindEntry, pickAcpAgentKind } from "../../modules/acp/extension-points"
import { fromProtoTrackMode, mapOfficialModel } from "./runtime-overrides-client"

export const EMPTY_RUNTIMES: readonly AgentRuntime[] = Object.freeze([])

export function mapGovernanceTier(tier: AgentGovernanceTier): "L1" | "L2" | "L3" | undefined {
  switch (tier) {
    case AgentGovernanceTier.L1_STRIPPABLE:
      return "L1"
    case AgentGovernanceTier.L2_HYBRID:
      return "L2"
    case AgentGovernanceTier.L3_NATIVE_COMPAT:
      return "L3"
    default:
      return undefined
  }
}

export function mapRuntimeDescriptor(
  r: AgentRuntimeDescriptor,
  agentKinds: readonly AcpAgentKindEntry[]
): AgentRuntime {
  return {
    id: r.id,
    name: r.name,
    kind: r.kind === AgentRuntimeKind.BUILTIN ? "builtin" : "acp",
    installed: r.installed,
    adapterPluginId:
      r.adapterPluginId || pickAcpAgentKind(agentKinds, r.id, r.baseRuntimeId)?.pluginId,
    governanceTier: mapGovernanceTier(r.governanceTier),
    isCustomClient: r.isCustomClient || undefined,
    resolvedExecutable: r.resolvedPath || undefined,
    supportsOfficialSubscription: r.supportsOfficialSubscription,
    officialSubscriptionDetected: r.officialSubscriptionDetected,
    officialAuthHint: r.officialAuthHint || undefined,
    supportsDirectEndpoint: r.supportsDirectEndpoint,
    supportsGatewayOverride: r.supportsGatewayOverride,
    nativeToolsLocked: r.nativeToolsLocked || undefined,
    hasNativeGoal: r.hasNativeGoal || undefined,
    supportsSessionImport: r.supportsSessionImport || undefined,
    defaultTrackMode: fromProtoTrackMode(r.defaultTrackMode),
    activeLaunchAlias: r.activeLaunchAlias || undefined,
    aliasResolved: r.aliasResolved,
    proxyId: r.proxyId || undefined,
    officialModels: Object.freeze(r.officialModels.map(mapOfficialModel)),
    enabledOfficialModels: Object.freeze([...r.enabledOfficialModels]),
    officialModelsFilterInitialized: r.officialModelsFilterInitialized,
    composerVisibleOfficialModels: Object.freeze([...r.composerVisibleOfficialModels]),
    composerOfficialFilterInitialized: r.composerOfficialFilterInitialized,
    directBaseUrl: r.directBaseUrl || undefined,
    directNormalizedUrl: r.directNormalizedUrl || undefined,
    directHasApiKey: r.directHasApiKey,
    directApiKeyMasked: r.directApiKeyMasked || undefined,
    directModels: Object.freeze(r.directModels.map(mapOfficialModel)),
    enabledDirectModels: Object.freeze([...r.enabledDirectModels]),
    directModelsFilterInitialized: r.directModelsFilterInitialized,
    composerVisibleDirectModels: Object.freeze([...r.composerVisibleDirectModels]),
    composerDirectFilterInitialized: r.composerDirectFilterInitialized,
    preserveNativeToolsInGateway: r.preserveNativeToolsInGateway,
    contextSyncDisabled: r.contextSyncDisabled || undefined,
    baseRuntimeId: r.baseRuntimeId || undefined,
    isDerivedProfile: r.isDerivedProfile,
    iconKey: r.iconKey || undefined,
    customIconUrl: r.customIconUrl || undefined,
    downloadable: r.downloadable,
    installHint: r.installHint || undefined,
    installedVersion: r.installedVersion || undefined,
    minVersion: r.minVersion || undefined,
    maxTestedVersion: r.maxTestedVersion || undefined,
    installSources: Object.freeze(
      r.installSources.map((s) => ({
        id: s.id,
        channels: Object.freeze([...s.channels]),
        defaultChannel: s.defaultChannel || undefined,
        needsMirrorPrefix: s.needsMirrorPrefix,
        supportsVersionPin: s.supportsVersionPin,
      }))
    ),
    binaryOrigin: r.binaryOrigin || undefined,
  }
}
