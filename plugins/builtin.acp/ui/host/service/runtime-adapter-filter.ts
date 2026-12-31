import type { Context } from "@vantaloom/workbench-kernel"

import {
  type AcpRuntimeOverride,
  type AcpTrackMode,
  type AgentRuntime,
  computeConnectionPoolKey,
  resolveRuntimeDefaultTrackMode,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
  resolveAcpBaseRuntimeId,
} from "../../modules/acp/extension-points"

export interface FilteredRuntimeCacheEntry {
  raw: readonly AgentRuntime[]
  mask: string
  out: readonly AgentRuntime[]
}

export function filterRuntimesByEnabledAdapters(
  ctx: Context,
  cleanNode: string,
  raw: readonly AgentRuntime[],
  cache: Map<string, FilteredRuntimeCacheEntry>
): readonly AgentRuntime[] {
  if (cleanNode !== "local") {
    // IRON LAW (L96): Remote nodes MUST NOT be masked by local disabled frontend plugins!
    // Only filter if the remote node's own kernelPlugins snapshot explicitly marks an adapter disabled.
    const remotePlugins = ctx.plugins.forNode?.(cleanNode)?.kernelPlugins?.() ?? []
    if (remotePlugins.length === 0) return raw
    const remoteMap = new Map(remotePlugins.map((p) => [p.id, (p.enabled ?? p.wanted) && !p.problem && !p.offNeeds?.length]))
    const offRemote = [...remoteMap.entries()]
      .filter(([, wanted]) => !wanted)
      .map(([id]) => id)
      .sort()
    const remoteMask = `remote-off:${offRemote.join(",")}`
    const cached = cache.get(cleanNode)
    if (cached && cached.raw === raw && cached.mask === remoteMask) return cached.out
    const out = Object.freeze(
      raw.filter((rt) => {
        if (rt.isCustomClient) return true
        if (rt.adapterPluginId && remoteMap.get(rt.adapterPluginId) === false) return false
        return true
      })
    )
    cache.set(cleanNode, { raw, mask: remoteMask, out })
    return out
  }

  const pluginStates = new Map(
    ctx.plugins.getSnapshot().map((entry) => [entry.id, entry.enabled])
  )
  const agentKinds = ctx.ui.getContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const activeKindIds = new Set(agentKinds.map((entry) => entry.runtimeId))
  const disabledFrontendPlugins = [...pluginStates.entries()]
    .filter(([, enabled]) => !enabled)
    .map(([id]) => id)
    .sort()
  const mask = `kinds:${[...activeKindIds].sort().join(",")}|off:${disabledFrontendPlugins.join(",")}`
  const cached = cache.get(cleanNode)
  if (cached && cached.raw === raw && cached.mask === mask) return cached.out
  const out = Object.freeze(
    raw.filter((rt) => {
      if (rt.isCustomClient) return true
      const baseId = resolveAcpBaseRuntimeId(rt.id, rt.baseRuntimeId)
      const pluginId =
        rt.adapterPluginId || pickAcpAgentKind(agentKinds, rt.id, rt.baseRuntimeId)?.pluginId
      if (pluginId && pluginStates.get(pluginId) === false) return false
      if (pluginId && pluginStates.has(pluginId) && !activeKindIds.has(baseId)) return false
      return true
    })
  )
  cache.set(cleanNode, { raw, mask, out })
  return out
}

export function resolveRuntimePoolLock(params: {
  ctx: Context
  rtId: string
  nodeList: readonly AgentRuntime[] | undefined
  overrides: readonly AcpRuntimeOverride[]
}): { trackMode: AcpTrackMode; connectionPoolKey: string } {
  const { ctx, rtId, nodeList, overrides } = params
  const rt = nodeList?.find((r) => r.id === rtId)
  const ov = overrides.find((o) => o.runtimeId === rtId)
  const baseId = resolveAcpBaseRuntimeId(rtId, rt?.baseRuntimeId, ov?.baseRuntimeId)
  const baseRt = baseId && baseId !== rtId ? nodeList?.find((r) => r.id === baseId) : undefined
  const kinds = ctx.ui.getContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const kindHit = pickAcpAgentKind(kinds, rtId, rt?.baseRuntimeId || ov?.baseRuntimeId)
  if (rt?.kind === "builtin" || baseRt?.kind === "builtin" || Boolean(kindHit?.isBuiltinEngine)) {
    return { trackMode: "custom", connectionPoolKey: computeConnectionPoolKey(rtId, "custom") }
  }
  const trackMode = resolveRuntimeDefaultTrackMode(rtId, rt, ov, baseRt)
  return {
    trackMode,
    connectionPoolKey: computeConnectionPoolKey(rtId, trackMode),
  }
}

export function hasMatchingProbingKey(
  probingSet: ReadonlySet<string>,
  rtId: string,
  cleanNode?: string,
  trackMode?: AcpTrackMode
): boolean {
  if (!rtId) return false
  if (cleanNode !== undefined && trackMode !== undefined) {
    return probingSet.has(`${cleanNode}:${rtId}:${trackMode}`)
  }
  for (const key of probingSet) {
    const [kNode, kRt, kTrack] = key.split(":")
    if (kRt !== rtId) continue
    if (cleanNode !== undefined && kNode !== cleanNode) continue
    if (trackMode !== undefined && kTrack !== trackMode) continue
    return true
  }
  return false
}

export function resolveStoredConversationTrackMode(params: {
  ctx: Context
  conversationId: string
  runtimeId: string
  convTrackModes: ReadonlyMap<string, AcpTrackMode>
  normalizeNode: (nodeId?: string) => string
  resolveInitialPoolLock: (
    runtimeId: string,
    nodeId: string
  ) => { trackMode: AcpTrackMode; connectionPoolKey: string }
}): AcpTrackMode {
  const convRecord = params.ctx.conversations?.get(params.conversationId)?.record as
    | { trackMode?: string; machine?: string }
    | undefined
  if (
    convRecord?.trackMode === "official" ||
    convRecord?.trackMode === "direct" ||
    convRecord?.trackMode === "custom"
  ) {
    return convRecord.trackMode
  }
  const explicit = params.convTrackModes.get(params.conversationId)
  if (explicit) return explicit
  const rtId = params.runtimeId.trim()
  if (!rtId) return "custom"
  return params.resolveInitialPoolLock(rtId, params.normalizeNode(convRecord?.machine)).trackMode
}
