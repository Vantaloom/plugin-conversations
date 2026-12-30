// 会话的生效启动参数逐项核查：每一项现在用的值、来自哪里（会话固化 / 独立智能体 / 全局插件 / 模型池）、与智能体最新配置差在哪。
// 纯函数（不引 React）：快照解析、池键、默认轨道都用 acp 自己的那一份（../launch-snapshot.ts），适配器目录由调用方传进来。

import type { AcpRuntimeOverride, AcpTrackMode, AgentRuntime, ConversationLaunchSnapshot } from "../../modules/acp/api"
import type { AcpAgentKindEntry } from "../../modules/acp/extension-points"
import type { ConversationRecord } from "../../../../builtin.conversations/ui/modules/conversation-data/api"

import {
  computeConnectionPoolKey,
  conversationRuntimeId,
  parseConversationLaunchSnapshot,
  resolveRuntimeDefaultTrackMode,
} from "../launch-snapshot"

/** 适配器目录里核查要用的部分（基础智能体 id → 插件 id、默认名字）。 */
export type AuditAdapterCatalog = ReadonlyArray<Pick<AcpAgentKindEntry,
  "runtimeId" | "pluginId" | "defaultName" | "isBuiltinEngine" | "directSettings"
>>

export type ParameterProvenanceKind =
  | "frozen_derived"
  | "frozen_global"
  | "frozen_session"
  | "live_derived"
  | "live_global"
  | "live_pool"
  | "locked_pool"
  | "builtin"

export type ParameterDriftKind =
  | "match"
  | "mismatch_derived"
  | "mismatch_global"
  | "profile_deleted"
  | "live_follows"
  | "not_applicable"

export interface AuditedParameterRow {
  id:
    | "identity"
    | "track"
    | "launchAlias"
    | "executablePath"
    | "proxyId"
    | "nativeTools"
    | "directBaseUrl"
    | "directOptions"
    | "modelScope"
  effectiveValue: string
  latestValue?: string
  sourceName: string
  provenance: ParameterProvenanceKind
  drift: ParameterDriftKind
}

type DirectOptions = NonNullable<ConversationLaunchSnapshot["directOptions"]>

export interface ConversationParameterAuditResult {
  runtimeId: string
  baseRuntimeId: string
  /** 没装它的适配器插件、又没有固化过，就不知道是哪个插件。 */
  adapterPluginId?: string
  /** 跑在 Vantaloom 自己的进程里（含由它派生的智能体）：没有外部程序、启动别名和官方订阅。 */
  isBuiltinEngine: boolean
  sourceKind: "builtin_vantaloom" | "derived_agent" | "global_adapter" | "custom_client"
  sourceDisplayName: string
  latestProfileExists: boolean
  hasFrozenSnapshot: boolean
  frozenAtUnixMs: number
  effectiveTrack: AcpTrackMode
  connectionPoolKey: string
  effectiveAlias: string
  effectiveExecutablePath: string
  effectiveProxyId: string
  effectivePreserveNative: boolean
  /** 智能体关不掉原生工具（适配器声明）：永远保留原生，会话设置里没有这个开关。 */
  nativeToolsLocked: boolean
  effectiveDirectBaseUrl: string
  effectiveDirectOptions?: DirectOptions
  latestDirectOptions?: DirectOptions
  rows: readonly AuditedParameterRow[]
  frozenCount: number
  liveCount: number
  driftCount: number
}

export interface AuditFormatters {
  formatTrack(track: AcpTrackMode): string
  formatAlias(alias: string): string
  formatExec(execPath: string, resolvedBinary?: string): string
  formatProxy(proxyId: string): string
  formatNativePolicy(track: AcpTrackMode, preserveNative: boolean): string
  formatDirectUrl(url: string): string
  formatDirectOptions(options: DirectOptions): string
  formatModelScope(params: {
    activeModel?: string
    poolKey: string
    allowedCount: number
  }): string
}

function sameDirectOptions(current: DirectOptions, latest: DirectOptions): boolean {
  if (Object.keys(current).length !== Object.keys(latest).length) return false
  return Object.entries(current).every(([key, value]) => latest[key] === value)
}

function normalizeProxyKey(raw: string | undefined): string {
  const trimmed = (raw ?? "").trim()
  return trimmed === "default" ? "" : trimmed
}

export function auditConversationParameters(params: {
  record: ConversationRecord
  runtimes: readonly AgentRuntime[]
  overrides: readonly AcpRuntimeOverride[]
  fallbackTrackMode?: AcpTrackMode
  adapterCatalog: AuditAdapterCatalog
  formatters: AuditFormatters
}): ConversationParameterAuditResult {
  const { record, runtimes, overrides, fallbackTrackMode, adapterCatalog, formatters } = params
  const snap: ConversationLaunchSnapshot | null = parseConversationLaunchSnapshot(
    record.launchConfigJson
  )
  const rtId = conversationRuntimeId({ runtime: record.runtime || snap?.runtimeId })
  const rt = runtimes.find((r) => r.id === rtId)
  const ov = overrides.find((o) => o.runtimeId === rtId)

  const inferredBaseId = (
    snap?.baseRuntimeId ||
    rt?.baseRuntimeId ||
    ov?.baseRuntimeId ||
    (rtId.includes("--") ? rtId.split("--")[0]! : rtId)
  ).trim()
  const baseRt = inferredBaseId !== rtId ? runtimes.find((r) => r.id === inferredBaseId) : rt
  const catalogMeta = adapterCatalog.find((meta) => meta.runtimeId === inferredBaseId)
  const adapterPluginId =
    snap?.adapterPluginId ||
    rt?.adapterPluginId ||
    baseRt?.adapterPluginId ||
    catalogMeta?.pluginId
  const isBuiltinEngine = (rt ?? baseRt)?.kind === "builtin" || Boolean(catalogMeta?.isBuiltinEngine)

  const isDerived = Boolean(
    snap?.sourceKind === "derived_agent" ||
      rt?.isDerivedProfile ||
      ov?.baseRuntimeId ||
      rtId.includes("--")
  )
  const isBuiltin = isBuiltinEngine && !isDerived
  const sourceKind: ConversationParameterAuditResult["sourceKind"] = isBuiltin
    ? "builtin_vantaloom"
    : rt?.isCustomClient || snap?.sourceKind === "custom_client"
      ? "custom_client"
      : isDerived
        ? "derived_agent"
        : "global_adapter"

  const latestProfileExists = isBuiltin ? true : isDerived ? Boolean(rt || ov) : Boolean(rt || catalogMeta)

  const latestDisplayName = isBuiltin
    ? (rt?.name || catalogMeta?.defaultName || rtId)
    : (ov?.displayName || rt?.name || snap?.sourceDisplayName || record.runtimeName || catalogMeta?.defaultName || rtId).trim()
  const sourceDisplayName = (
    snap?.sourceDisplayName ||
    record.runtimeName ||
    latestDisplayName
  ).trim()

  const latestDefaultTrack: AcpTrackMode = isBuiltin
    ? "custom"
    : resolveRuntimeDefaultTrackMode(rtId, rt, ov, baseRt)
  const effectiveTrack: AcpTrackMode = isBuiltin
    ? "custom"
    : record.trackMode || snap?.trackMode || fallbackTrackMode || latestDefaultTrack
  const connectionPoolKey =
    record.connectionPoolKey || computeConnectionPoolKey(rtId, effectiveTrack)

  const latestAlias = isBuiltin ? "" : (ov?.launchAlias ?? rt?.activeLaunchAlias ?? "").trim()
  const latestExec = isBuiltin ? "" : (ov?.executablePath ?? "").trim()
  const latestProxy = isBuiltin ? "" : normalizeProxyKey(ov?.proxyId ?? rt?.proxyId)
  const latestPreserveNative = isBuiltin
    ? true
    : (ov?.preserveNativeToolsInGateway ?? rt?.preserveNativeToolsInGateway ?? true)
  // A cleared URL on the profile takes precedence over a cached runtime descriptor.
  const effectiveDirectBaseUrl = isBuiltin ? "" : ((ov ? ov.directBaseUrl : rt?.directBaseUrl) ?? "").trim()
  const latestDirectOptions = effectiveTrack === "direct" && ov
    ? catalogMeta?.directSettings?.snapshot(ov)
    : undefined
  const pinnedOptions = snap?.runtimeId === rtId ? snap.directOptions : undefined
  const effectiveDirectOptions = pinnedOptions ?? latestDirectOptions

  const hasFrozenSnapshot = Boolean(snap)
  const effectiveAlias = isBuiltin ? "" : hasFrozenSnapshot ? snap!.launchAlias : latestAlias
  const effectiveExecutablePath = isBuiltin
    ? ""
    : hasFrozenSnapshot
      ? snap!.executablePath
      : latestExec
  const effectiveProxyId = isBuiltin
    ? ""
    : hasFrozenSnapshot
      ? normalizeProxyKey(snap!.proxyId)
      : latestProxy
  const nativeToolsLocked = Boolean(rt?.nativeToolsLocked || baseRt?.nativeToolsLocked)
  const effectivePreserveNative = isBuiltin || nativeToolsLocked
    ? true
    : hasFrozenSnapshot
      ? snap!.preserveNativeToolsInGateway
      : latestPreserveNative

  const makeParamProvenance = (isSessionCustom = false): ParameterProvenanceKind => {
    if (isBuiltin) return "builtin"
    if (hasFrozenSnapshot) {
      if (isSessionCustom) return "frozen_session"
      return isDerived ? "frozen_derived" : "frozen_global"
    }
    return isDerived ? "live_derived" : "live_global"
  }

  const makeParamDrift = (equalToLatest: boolean): ParameterDriftKind => {
    if (isBuiltin) return "not_applicable"
    if (isDerived && !latestProfileExists) return "profile_deleted"
    if (!hasFrozenSnapshot) return "live_follows"
    if (equalToLatest) return "match"
    return isDerived ? "mismatch_derived" : "mismatch_global"
  }

  const customEdited = snap?.sourceKind === "custom_client" && !rt?.isCustomClient
  const rows: AuditedParameterRow[] = []

  // 1. Agent Profile Identity
  rows.push({
    id: "identity",
    effectiveValue: isBuiltin ? "Vantaloom (vantaloom)" : `${sourceDisplayName} (${rtId})`,
    latestValue: isBuiltin ? "Vantaloom (vantaloom)" : `${latestDisplayName} (${rtId})`,
    sourceName: latestDisplayName,
    provenance: isBuiltin ? "builtin" : hasFrozenSnapshot ? makeParamProvenance() : "locked_pool",
    drift: isBuiltin
      ? "not_applicable"
      : isDerived && !latestProfileExists
        ? "profile_deleted"
        : sourceDisplayName === latestDisplayName
          ? "match"
          : isDerived
            ? "mismatch_derived"
            : "mismatch_global",
  })

  // 2. Connection Track
  rows.push({
    id: "track",
    effectiveValue: formatters.formatTrack(effectiveTrack),
    latestValue: formatters.formatTrack(latestDefaultTrack),
    sourceName: latestDisplayName,
    provenance: isBuiltin ? "builtin" : "locked_pool",
    drift: isBuiltin
      ? "not_applicable"
      : isDerived && !latestProfileExists
        ? "profile_deleted"
        : effectiveTrack === latestDefaultTrack
          ? "match"
          : isDerived
            ? "mismatch_derived"
            : "mismatch_global",
  })

  if (!isBuiltin) {
    // 3. Launch Alias
    rows.push({
      id: "launchAlias",
      effectiveValue: formatters.formatAlias(effectiveAlias),
      latestValue: formatters.formatAlias(latestAlias),
      sourceName: latestDisplayName,
      provenance: makeParamProvenance(customEdited),
      drift: makeParamDrift(effectiveAlias === latestAlias),
    })

    // 4. Executable Path
    rows.push({
      id: "executablePath",
      effectiveValue: formatters.formatExec(
        effectiveExecutablePath,
        rt?.resolvedExecutable ?? snap?.resolvedBinaryPath ?? baseRt?.resolvedExecutable
      ),
      latestValue: formatters.formatExec(
        latestExec,
        rt?.resolvedExecutable ?? baseRt?.resolvedExecutable
      ),
      sourceName: latestDisplayName,
      provenance: makeParamProvenance(customEdited),
      drift: makeParamDrift(effectiveExecutablePath === latestExec),
    })

    // 5. Outbound Network Proxy
    rows.push({
      id: "proxyId",
      effectiveValue: formatters.formatProxy(effectiveProxyId),
      latestValue: formatters.formatProxy(latestProxy),
      sourceName: latestDisplayName,
      provenance: makeParamProvenance(customEdited),
      drift: makeParamDrift(effectiveProxyId === latestProxy),
    })

    // 6. Native Tools & Official Prompt Policy
    const effectiveNativeBool =
      effectiveTrack === "official" || effectiveTrack === "direct"
        ? true
        : effectivePreserveNative
    const latestNativeBool =
      effectiveTrack === "official" || effectiveTrack === "direct"
        ? true
        : latestPreserveNative
    rows.push({
      id: "nativeTools",
      effectiveValue: formatters.formatNativePolicy(effectiveTrack, effectivePreserveNative),
      latestValue: formatters.formatNativePolicy(effectiveTrack, latestPreserveNative),
      sourceName: latestDisplayName,
      provenance:
        effectiveTrack === "official" || effectiveTrack === "direct"
          ? "locked_pool"
          : makeParamProvenance(customEdited),
      drift:
        effectiveTrack === "official" || effectiveTrack === "direct"
          ? "not_applicable"
          : makeParamDrift(effectiveNativeBool === latestNativeBool),
    })

    // 7. Direct Base URL (when in direct mode or configured)
    if (effectiveTrack === "direct" || effectiveDirectBaseUrl) {
      rows.push({
        id: "directBaseUrl",
        effectiveValue: formatters.formatDirectUrl(effectiveDirectBaseUrl),
        latestValue: formatters.formatDirectUrl(effectiveDirectBaseUrl),
        sourceName: latestDisplayName,
        provenance: isDerived ? "live_derived" : "live_global",
        drift: latestProfileExists ? "match" : "profile_deleted",
      })
    }
    if (effectiveTrack === "direct" && effectiveDirectOptions) {
      // 老快照没有记录这项，用「立即固化」保存当前值，不能凭空报出差异。
      let drift: ParameterDriftKind = "not_applicable"
      if (!latestProfileExists) drift = "profile_deleted"
      else if (!pinnedOptions) drift = "live_follows"
      else if (latestDirectOptions) drift = makeParamDrift(sameDirectOptions(pinnedOptions, latestDirectOptions))
      rows.push({
        id: "directOptions",
        effectiveValue: formatters.formatDirectOptions(effectiveDirectOptions),
        latestValue: latestDirectOptions && formatters.formatDirectOptions(latestDirectOptions),
        sourceName: latestDisplayName,
        provenance: pinnedOptions ? makeParamProvenance() : isDerived ? "live_derived" : "live_global",
        drift,
      })
    }
  }

  // 8. Model Scope & Active Model
  const allowedCount = record.allowedModelIds?.length ?? 0
  const cleanActiveModel = record.activeModelId
    ? record.activeModelId.includes("::")
      ? record.activeModelId.slice(record.activeModelId.indexOf("::") + 2)
      : record.activeModelId
    : undefined
  rows.push({
    id: "modelScope",
    effectiveValue: formatters.formatModelScope({
      activeModel: cleanActiveModel,
      poolKey: connectionPoolKey,
      allowedCount,
    }),
    sourceName: latestDisplayName,
    provenance: allowedCount > 0 ? "locked_pool" : "live_pool",
    drift: "not_applicable",
  })

  let frozenCount = 0
  let liveCount = 0
  let driftCount = 0
  for (const row of rows) {
    if (
      row.provenance === "frozen_derived" ||
      row.provenance === "frozen_global" ||
      row.provenance === "frozen_session" ||
      row.provenance === "locked_pool" ||
      row.provenance === "builtin"
    ) {
      frozenCount += 1
    } else {
      liveCount += 1
    }
    if (
      row.drift === "mismatch_derived" ||
      row.drift === "mismatch_global" ||
      row.drift === "profile_deleted"
    ) {
      driftCount += 1
    }
  }

  return {
    runtimeId: rtId,
    baseRuntimeId: inferredBaseId,
    adapterPluginId,
    isBuiltinEngine,
    sourceKind,
    sourceDisplayName,
    latestProfileExists,
    hasFrozenSnapshot,
    frozenAtUnixMs: snap?.capturedAtUnixMs ?? 0,
    effectiveTrack,
    connectionPoolKey,
    effectiveAlias,
    effectiveExecutablePath,
    effectiveProxyId,
    effectivePreserveNative,
    nativeToolsLocked,
    effectiveDirectBaseUrl,
    effectiveDirectOptions,
    latestDirectOptions,
    rows,
    frozenCount,
    liveCount,
    driftCount,
  }
}
