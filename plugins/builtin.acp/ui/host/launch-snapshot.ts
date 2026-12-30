// 会话的启动快照、连接池键与默认连接轨道：纯函数（不引 React），api.ts 原样转出；会话设置里的参数核查也用这一份。

import type { AcpRuntimeOverride, AcpTrackMode, AgentRuntime, ConversationLaunchSnapshot } from "../modules/acp/api"

/** 会话用的是哪个智能体。最早的会话没记这一项，那时只有 Vantaloom Agent。 */
export function conversationRuntimeId(record: { runtime?: string } | undefined): string {
  return record?.runtime?.trim() || "vantaloom"
}

export function parseConversationLaunchSnapshot(
  raw: string | undefined
): ConversationLaunchSnapshot | null {
  const trimmed = (raw ?? "").trim()
  if (!trimmed || trimmed === "{}") return null
  try {
    const parsed = JSON.parse(trimmed) as Partial<ConversationLaunchSnapshot>
    if (!parsed || typeof parsed !== "object") return null
    if (!parsed.version && !parsed.runtimeId && !parsed.trackMode && !parsed.launchAlias) {
      return null
    }
    const rtId = conversationRuntimeId({ runtime: parsed.runtimeId })
    const track: AcpTrackMode =
      parsed.trackMode === "official" || parsed.trackMode === "direct" || parsed.trackMode === "custom"
        ? parsed.trackMode
        : "custom"
    return {
      version: typeof parsed.version === "number" && parsed.version > 0 ? parsed.version : 1,
      capturedAtUnixMs: typeof parsed.capturedAtUnixMs === "number" ? parsed.capturedAtUnixMs : 0,
      sourceKind:
        parsed.sourceKind === "derived_agent" ||
        parsed.sourceKind === "global_adapter" ||
        parsed.sourceKind === "builtin_vantaloom" ||
        parsed.sourceKind === "custom_client"
          ? parsed.sourceKind
          : rtId.includes("--")
            ? "derived_agent"
            : "global_adapter",
      runtimeId: rtId,
      baseRuntimeId: (parsed.baseRuntimeId || (rtId.includes("--") ? rtId.split("--")[0]! : rtId)).trim(),
      adapterPluginId: parsed.adapterPluginId || undefined,
      sourceDisplayName: (parsed.sourceDisplayName || rtId).trim(),
      trackMode: track,
      executablePath: (parsed.executablePath ?? "").trim(),
      resolvedBinaryPath: parsed.resolvedBinaryPath?.trim() || undefined,
      launchAlias: (parsed.launchAlias ?? "").trim(),
      proxyId: (parsed.proxyId ?? "").trim(),
      preserveNativeToolsInGateway:
        typeof parsed.preserveNativeToolsInGateway === "boolean"
          ? parsed.preserveNativeToolsInGateway
          : true,
      directBaseUrl: "", // Ignore endpoints frozen by older versions.
      directOptions:
        track === "direct" && parsed.directOptions && typeof parsed.directOptions === "object" &&
        !Array.isArray(parsed.directOptions)
          ? parsed.directOptions
          : undefined,
      permissionModeId:
        typeof parsed.permissionModeId === "string" && parsed.permissionModeId.trim()
          ? parsed.permissionModeId.trim()
          : undefined,
    }
  } catch {
    return null
  }
}

export function serializeConversationLaunchSnapshot(snap: ConversationLaunchSnapshot): string {
  return JSON.stringify({ ...snap, directBaseUrl: undefined })
}

export function computeConnectionPoolKey(runtimeId: string, trackMode: AcpTrackMode): string {
  return trackMode === "custom" ? "gateway" : `${trackMode}:${runtimeId}`
}

export function resolveRuntimeDefaultTrackMode(
  runtimeId: string,
  runtime?: AgentRuntime,
  override?: AcpRuntimeOverride,
  baseRuntime?: AgentRuntime
): AcpTrackMode {
  const builtinEngine = runtime?.kind === "builtin" || baseRuntime?.kind === "builtin"
  if (builtinEngine && !runtimeId.includes("--")) return "custom"
  const capSource =
    runtime?.supportsOfficialSubscription !== undefined ||
    runtime?.supportsDirectEndpoint !== undefined
      ? runtime
      : (baseRuntime ?? runtime)
  const supportsOfficial = builtinEngine ? false : (capSource?.supportsOfficialSubscription ?? true)
  const supportsDirect =
    capSource?.supportsDirectEndpoint ?? capSource?.supportsGatewayOverride ?? true
  const supportsGateway = capSource?.supportsGatewayOverride !== false
  const preferred =
    override?.defaultTrackMode ?? runtime?.defaultTrackMode ?? baseRuntime?.defaultTrackMode
  if (preferred === "official" && supportsOfficial) return "official"
  if (preferred === "direct" && supportsDirect) return "direct"
  if (preferred === "custom" && supportsGateway) return "custom"
  if (supportsOfficial) return "official"
  if (builtinEngine && supportsGateway) return "custom"
  if (supportsDirect) return "direct"
  return "custom"
}
