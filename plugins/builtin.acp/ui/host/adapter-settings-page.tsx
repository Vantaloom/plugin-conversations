import * as React from "react"
import { useContributions } from "@vantaloom/workbench-kernel"

import { toast } from "@vantaloom/ui/components/sonner"

import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  DerivedAgentsCard,
  DerivedProfileIdentityCard,
} from "./adapter-page/derived-agents-card"
import { RuntimeBinaryCard } from "./adapter-page/runtime-binary-card"
import { TrackCredentialsCard } from "./adapter-page/track-credentials-cards"
import {
  type AcpRuntimeOverride,
  type AcpTrackMode,
  useAcpRuntimeOverrides,
  useAgentRuntimeList,
  useAgentRuntimes,
} from "../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
  resolveAcpBaseRuntimeId,
} from "../modules/acp/extension-points"
import { NS } from "./i18n"

/**
 * 单个用户自建具名智能体的独立参数编辑面板（仅在展开某个自定义智能体时渲染；与底层适配器全局环境完全隔离）。
 */
export function AcpCustomAgentEditor({
  runtimeId,
}: {
  runtimeId: string
}) {
  const _t = useT(NS)
  const service = useAgentRuntimes()
  const runtimes = useAgentRuntimeList()
  const overrides = useAcpRuntimeOverrides()

  const runtime = React.useMemo(
    () => runtimes.find((r) => r.id === runtimeId),
    [runtimeId, runtimes]
  )
  const override = React.useMemo(
    () => overrides.find((o) => o.runtimeId === runtimeId),
    [overrides, runtimeId]
  )
  const baseId = resolveAcpBaseRuntimeId(
    runtimeId,
    runtime?.baseRuntimeId,
    override?.baseRuntimeId
  )
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const baseRuntime = React.useMemo(
    () => runtimes.find((r) => r.id === baseId),
    [baseId, runtimes]
  )

  const kind = pickAcpAgentKind(agentKinds, runtimeId, baseId)
  const DirectSettings = kind?.directSettings?.Editor
  const [directUrl, setDirectUrl] = React.useState(
    override?.directBaseUrl ?? runtime?.directBaseUrl ?? ""
  )
  const [directKey, setDirectKey] = React.useState("")

  React.useEffect(() => {
    setDirectUrl(override?.directBaseUrl ?? runtime?.directBaseUrl ?? "")
  }, [override?.directBaseUrl, runtime?.directBaseUrl])

  const isBuiltinBase =
    runtime?.kind === "builtin" ||
    baseRuntime?.kind === "builtin" ||
    Boolean(kind?.isBuiltinEngine)
  const supportsOfficial =
    !isBuiltinBase &&
    (runtime?.supportsOfficialSubscription ?? baseRuntime?.supportsOfficialSubscription ?? true)
  const supportsDirect =
    runtime?.supportsDirectEndpoint ??
    baseRuntime?.supportsDirectEndpoint ??
    runtime?.supportsGatewayOverride ??
    true
  const supportsGateway =
    runtime?.supportsGatewayOverride ?? baseRuntime?.supportsGatewayOverride ?? true

  const trackOptions = React.useMemo(() => {
    const out: Array<{ value: AcpTrackMode; label: string }> = []
    if (supportsOfficial) out.push({ value: "official", label: _t("adapter.trackOfficialTitle") })
    if (supportsDirect) out.push({ value: "direct", label: _t("adapter.trackDirectTitle") })
    if (supportsGateway) out.push({ value: "custom", label: _t("adapter.trackGatewayTitle") })
    return out
  }, [_t, supportsDirect, supportsGateway, supportsOfficial])

  const activeTrack: AcpTrackMode = React.useMemo(() => {
    const candidate = override?.defaultTrackMode ?? runtime?.defaultTrackMode
    if (candidate === "official" && supportsOfficial) return "official"
    if (candidate === "direct" && supportsDirect) return "direct"
    if (candidate === "custom" && supportsGateway) return "custom"
    if (isBuiltinBase && supportsGateway) return "custom"
    if (supportsOfficial) return "official"
    if (supportsDirect) return "direct"
    return "custom"
  }, [
    isBuiltinBase,
    override?.defaultTrackMode,
    runtime?.defaultTrackMode,
    supportsDirect,
    supportsGateway,
    supportsOfficial,
  ])

  const directModels = override?.directModels ?? runtime?.directModels ?? []
  const directFilterInit =
    override?.directModelsFilterInitialized ?? runtime?.directModelsFilterInitialized ?? false
  const checkedDirectSet = React.useMemo(() => {
    if (!directFilterInit) return new Set(directModels.map((m) => m.id))
    return new Set(override?.enabledDirectModels ?? runtime?.enabledDirectModels ?? [])
  }, [directFilterInit, directModels, override?.enabledDirectModels, runtime?.enabledDirectModels])

  const savePatch = React.useCallback(
    async (patch: AcpRuntimeOverride): Promise<boolean> => {
      if (!service) return false
      try {
        await service.upsertOverride({ ...patch, runtimeId })
        return true
      } catch (err) {
        toast.error(
          _t("adapter.toastActionFailed", {
            error: err instanceof Error ? err.message : String(err),
          })
        )
        return false
      }
    },
    [_t, runtimeId, service]
  )

  return (
    <div className="flex flex-col gap-5">
      <DerivedProfileIdentityCard
        runtimeId={runtimeId}
        baseRuntimeId={baseId}
        runtime={runtime}
        override={override}
        savePatch={savePatch}
      />

      <TrackCredentialsCard
        runtimeId={runtimeId}
        runtime={runtime}
        override={override}
        service={service}
        activeTrack={activeTrack}
        trackOptions={trackOptions}
        supportsOfficial={supportsOfficial}
        supportsDirect={supportsDirect}
        supportsGateway={supportsGateway}
        directUrl={directUrl}
        onDirectUrlChange={setDirectUrl}
        directKey={directKey}
        onDirectKeyChange={setDirectKey}
        directModels={directModels}
        checkedDirectSet={checkedDirectSet}
        savePatch={savePatch}
      />
      {activeTrack === "direct" && DirectSettings && override && (
        <DirectSettings
          key={JSON.stringify([service?.nodeId, runtimeId, override.directBaseUrl])}
          profile={override}
          savePatch={savePatch}
        />
      )}
    </div>
  )
}

/**
 * 每个 ACP 适配器插件（Vantaloom / Claude Code / Codex / Antigravity）的设置页：
 *   1. 上方「自定义智能体」：新建并命名智能体、独立固化各智能体的连接方式/别名/代理/模型；
 *   2. 下方「全局运行环境」：仅保留底层 Agent 位置检测与下载部署，彻底剥离智能体实例参数。
 */
export function AcpAdapterSettingsPage({
  runtimeId,
  defaultDisplayName,
}: {
  runtimeId: string
  defaultDisplayName: string
}) {
  const _t = useT(NS)
  const service = useAgentRuntimes()
  const runtimes = useAgentRuntimeList()
  const overrides = useAcpRuntimeOverrides()

  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const runtime = React.useMemo(
    () => runtimes.find((r) => r.id === runtimeId),
    [runtimeId, runtimes]
  )
  const override = React.useMemo(
    () => overrides.find((o) => o.runtimeId === runtimeId),
    [overrides, runtimeId]
  )

  if (runtime?.isDerivedProfile || override?.baseRuntimeId) {
    return <AcpCustomAgentEditor runtimeId={runtimeId} />
  }

  const derivedProfiles = runtimes.filter(
    (r) => r.isDerivedProfile && r.baseRuntimeId === runtimeId
  )
  const isBuiltinBase =
    runtime?.kind === "builtin" ||
    Boolean(pickAcpAgentKind(agentKinds, runtimeId, runtime?.baseRuntimeId)?.isBuiltinEngine)
  const supportsOfficial =
    !isBuiltinBase && (runtime?.supportsOfficialSubscription ?? true)
  const supportsDirect =
    runtime?.supportsDirectEndpoint ?? runtime?.supportsGatewayOverride ?? true
  const supportsGateway = runtime?.supportsGatewayOverride ?? true

  const trackOptions: Array<{ value: AcpTrackMode; label: string }> = []
  if (supportsOfficial) trackOptions.push({ value: "official", label: _t("adapter.trackOfficialTitle") })
  if (supportsDirect) trackOptions.push({ value: "direct", label: _t("adapter.trackDirectTitle") })
  if (supportsGateway) trackOptions.push({ value: "custom", label: _t("adapter.trackGatewayTitle") })

  const defaultTrackForNewAgent: AcpTrackMode = isBuiltinBase
    ? "custom"
    : supportsOfficial
      ? "official"
      : "custom"

  const saveGlobalPatch = async (patch: AcpRuntimeOverride): Promise<boolean> => {
    if (!service) return false
    try {
      await service.upsertOverride({ ...patch, runtimeId })
      return true
    } catch (err) {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
      return false
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <DerivedAgentsCard
        runtimeId={runtimeId}
        runtime={runtime}
        derivedProfiles={derivedProfiles}
        service={service}
        defaultTrack={defaultTrackForNewAgent}
        trackOptions={trackOptions}
        supportsDirect={supportsDirect}
        supportsGateway={supportsGateway}
        renderDerivedSettings={(prof) => <AcpCustomAgentEditor runtimeId={prof.id} />}
      />

      <RuntimeBinaryCard
        runtimeId={runtimeId}
        defaultDisplayName={defaultDisplayName}
        runtime={runtime}
        override={override}
        service={service}
        savePatch={saveGlobalPatch}
      />
    </div>
  )
}
