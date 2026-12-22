import type {
  AcpRuntimeOverride,
  AcpTrackMode,
  AgentRuntime,
} from "../../modules/acp/api"
import {
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../../modules/acp/extension-points"

export function getSupportedTracksForRuntime(
  runtime: AgentRuntime | undefined,
  baseRuntime: AgentRuntime | undefined,
  isBuiltin: boolean
): AcpTrackMode[] {
  if (isBuiltin || runtime?.kind === "builtin" || baseRuntime?.kind === "builtin") {
    return ["custom"]
  }
  const capSource =
    runtime?.supportsOfficialSubscription !== undefined ||
    runtime?.supportsDirectEndpoint !== undefined
      ? runtime
      : (baseRuntime ?? runtime)
  const tracks: AcpTrackMode[] = []
  if (capSource?.supportsOfficialSubscription ?? true) tracks.push("official")
  if (capSource?.supportsDirectEndpoint ?? true) tracks.push("direct")
  if (capSource?.supportsGatewayOverride !== false) tracks.push("custom")
  return tracks.length > 0 ? tracks : ["custom"]
}

export function resolveDefaultTrackForRuntime(
  runtime: AgentRuntime | undefined,
  baseRuntime: AgentRuntime | undefined,
  override: AcpRuntimeOverride | undefined,
  isBuiltin: boolean
): AcpTrackMode {
  const supported = getSupportedTracksForRuntime(runtime, baseRuntime, isBuiltin)
  const preferred = override?.defaultTrackMode ?? runtime?.defaultTrackMode
  if (preferred && supported.includes(preferred)) {
    return preferred
  }
  return supported[0] ?? "custom"
}

export function buildOtherAvailableAgents(
  runtimes: readonly AgentRuntime[],
  overrides: readonly AcpRuntimeOverride[],
  agentKinds: readonly AcpAgentKindEntry[],
  sourceRuntimeId: string
): AgentRuntime[] {
  const out: AgentRuntime[] = []
  const seen = new Set<string>()
  const runtimeById = new Map(runtimes.map((r) => [r.id, r]))

  for (const rt of runtimes) {
    if (!rt.isDerivedProfile && !rt.isCustomClient) continue
    if (rt.id === sourceRuntimeId) continue
    const baseRt = rt.baseRuntimeId ? runtimeById.get(rt.baseRuntimeId) : undefined
    const ready = rt.installed || (rt.isDerivedProfile && (baseRt?.installed ?? true))
    if (!ready) continue
    seen.add(rt.id)
    out.push(rt)
  }

  for (const ov of overrides) {
    if (!ov.baseRuntimeId || ov.disabled) continue
    if (ov.runtimeId === sourceRuntimeId || seen.has(ov.runtimeId)) continue
    const baseRt = runtimeById.get(ov.baseRuntimeId)
    if (baseRt && !baseRt.installed) continue
    const baseKind = pickAcpAgentKind(agentKinds, ov.runtimeId, ov.baseRuntimeId)
    const isBuiltinBase =
      baseRt?.kind === "builtin" || Boolean(baseKind?.isBuiltinEngine)
    seen.add(ov.runtimeId)
    out.push({
      id: ov.runtimeId,
      name: ov.displayName || ov.runtimeId,
      kind: isBuiltinBase ? "builtin" : "acp",
      installed: baseRt?.installed ?? true,
      isDerivedProfile: true,
      baseRuntimeId: ov.baseRuntimeId,
      defaultTrackMode: ov.defaultTrackMode ?? baseRt?.defaultTrackMode,
      supportsOfficialSubscription: isBuiltinBase
        ? false
        : (baseRt?.supportsOfficialSubscription ?? true),
      supportsDirectEndpoint: baseRt?.supportsDirectEndpoint ?? true,
      supportsGatewayOverride: baseRt?.supportsGatewayOverride ?? true,
      iconKey: ov.iconKey,
      customIconUrl: ov.customIconUrl,
    })
  }

  return out
}
