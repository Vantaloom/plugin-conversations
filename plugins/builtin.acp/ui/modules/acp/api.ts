import * as React from "react"
import { useContributions, useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

export {
  createAcpAgentPlugin,
  registerAcpAgentKindAndSettings,
  type AcpAgentPluginInit,
} from "../../host/agent-plugin-kit"
export { AcpAdapterSettingsPage } from "../../host/adapter-settings-page"
export {
  AvailableModelsDialog,
  type AvailableModelsPatch,
  type AvailableModelsValue,
} from "../../host/available-models-dialog"
export {
  BRAND_ICON_PRESET_KEYS,
  createLobeAgentBrandIcon,
  getAcpRuntimeIconComponent,
  type LobeBrandIconComp,
  RuntimeBrandIcon,
  useBrandIconPresetKeys,
} from "../../host/brand-icons"
export {
  computeConnectionPoolKey,
  conversationRuntimeId,
  parseConversationLaunchSnapshot,
  resolveRuntimeDefaultTrackMode,
  serializeConversationLaunchSnapshot,
} from "./contract"
export type {
  AcpOfficialModel,
  AcpQuotaWindow,
  AcpRuntimeOverride,
  AcpRuntimeQuotaSnapshot,
  AcpTrackMode,
  AgentInstallSourceInfo,
  AgentRuntime,
  AgentRuntimesService,
  ConversationLaunchSnapshot,
  RuntimeDownloadOptions,
  RuntimeDownloadResolution,
  RuntimeInstallBlocker,
  RuntimeInstallCheck,
  RuntimeInstallOptions,
  RuntimeInstallResult,
} from "../../host/runtime-types"

import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
  resolveAcpBaseRuntimeId,
} from "./extension-points"
import { computeConnectionPoolKey, resolveRuntimeDefaultTrackMode } from "../../host/launch-snapshot"
import { filterTwoStageRuntimeModels } from "../../host/model-gating"
import { NEW_CONVERSATION_PERMISSION_MODE } from "../../host/permission-mode-defaults"
import type {
  AcpOfficialModel,
  AcpRuntimeOverride,
  AcpTrackMode,
  AgentRuntime,
  AgentRuntimesService,
  ConversationLaunchSnapshot,
} from "../../host/runtime-types"

export const AGENT_RUNTIMES_SERVICE = "agentRuntimes"

declare module "cordis" {
  interface Context {
    agentRuntimes: AgentRuntimesService
  }
}

const EMPTY_RUNTIMES: readonly AgentRuntime[] = Object.freeze([])
const EMPTY_OVERRIDES: readonly AcpRuntimeOverride[] = Object.freeze([])
const NOOP_UNSUB = () => () => {}

export function buildConversationLaunchSnapshot(
  ctx: { get?: (name: string) => unknown },
  runtimeId: string,
  machine?: string,
  trackOverride?: AcpTrackMode
): ConversationLaunchSnapshot {
  const rtId = runtimeId.trim()
  const nodeId = (machine || "local").trim() || "local"
  const kinds =
    (
      ctx as {
        ui?: { getContributions?: <T>(id: string) => readonly T[] }
      }
    ).ui?.getContributions?.<AcpAgentKindEntry>(ACP_AGENT_KINDS) ?? []
  const rawSvc = ctx.get?.(AGENT_RUNTIMES_SERVICE) as AgentRuntimesService | undefined
  const svc = rawSvc?.forNode ? rawSvc.forNode(nodeId) : rawSvc
  const list = svc ? svc.list({ id: nodeId }) : EMPTY_RUNTIMES
  const overrides = svc ? svc.overrides(nodeId) : EMPTY_OVERRIDES
  const rt = list.find((r) => r.id === rtId)
  const ov = overrides.find((o) => o.runtimeId === rtId)
  const baseId = resolveAcpBaseRuntimeId(rtId, rt?.baseRuntimeId, ov?.baseRuntimeId) || rtId
  const baseRt = baseId !== rtId ? list.find((r) => r.id === baseId) : undefined
  const matchedKind = pickAcpAgentKind(kinds, rtId, baseId)
  const isBuiltinBase =
    rt?.kind === "builtin" || baseRt?.kind === "builtin" || Boolean(matchedKind?.isBuiltinEngine)
  const isDerived = Boolean(rt?.isDerivedProfile || ov?.baseRuntimeId || rtId.includes("--"))
  if (isBuiltinBase && !isDerived) {
    return {
      version: 1,
      capturedAtUnixMs: Date.now(),
      sourceKind: "builtin_vantaloom",
      runtimeId: rtId,
      baseRuntimeId: baseId,
      adapterPluginId: rt?.adapterPluginId ?? matchedKind?.pluginId,
      sourceDisplayName: rt?.name || matchedKind?.defaultName || "Vantaloom",
      trackMode: "custom",
      executablePath: "",
      launchAlias: "",
      proxyId: "",
      preserveNativeToolsInGateway: true,
      directBaseUrl: "",
      permissionModeId: NEW_CONVERSATION_PERMISSION_MODE,
    }
  }
  const trackMode = trackOverride ?? resolveRuntimeDefaultTrackMode(rtId, rt, ov, baseRt)
  const preserveNative =
    ov?.preserveNativeToolsInGateway ?? rt?.preserveNativeToolsInGateway ?? true
  return {
    version: 1,
    capturedAtUnixMs: Date.now(),
    sourceKind: rt?.isCustomClient
      ? "custom_client"
      : isDerived
        ? "derived_agent"
        : "global_adapter",
    runtimeId: rtId,
    baseRuntimeId: baseId,
    adapterPluginId:
      rt?.adapterPluginId ?? baseRt?.adapterPluginId ?? pickAcpAgentKind(kinds, baseId)?.pluginId,
    sourceDisplayName: (ov?.displayName || rt?.name || rtId).trim(),
    trackMode,
    executablePath: (ov?.executablePath ?? "").trim(),
    resolvedBinaryPath: rt?.resolvedExecutable?.trim() || undefined,
    launchAlias: (ov?.launchAlias ?? rt?.activeLaunchAlias ?? "").trim(),
    proxyId: (ov?.proxyId ?? rt?.proxyId ?? "").trim(),
    preserveNativeToolsInGateway: preserveNative,
    directBaseUrl: "", // Legacy snapshot field. Direct credentials belong to the agent.
    directOptions: trackMode === "direct" && ov ? matchedKind?.directSettings?.snapshot(ov) : undefined,
    permissionModeId: NEW_CONVERSATION_PERMISSION_MODE,
  }
}

export function resolveInitialConversationPool(
  ctx: { get?: (name: string) => unknown },
  runtimeId: string,
  machine?: string
): { trackMode: AcpTrackMode; connectionPoolKey: string } {
  const rtId = runtimeId.trim()
  const nodeId = (machine || "local").trim() || "local"
  const rawSvc = ctx.get?.(AGENT_RUNTIMES_SERVICE) as AgentRuntimesService | undefined
  const svc = rawSvc?.forNode ? rawSvc.forNode(nodeId) : rawSvc
  if (svc?.resolveInitialPoolLock) {
    return svc.resolveInitialPoolLock(rtId, nodeId)
  }
  if (svc) {
    const list = svc.list({ id: nodeId })
    const rt = list.find((r) => r.id === rtId)
    const ov = svc.overrides(nodeId).find((o) => o.runtimeId === rtId)
    const baseId = rt?.baseRuntimeId || ov?.baseRuntimeId
    const baseRt = baseId ? list.find((r) => r.id === baseId) : undefined
    const trackMode = resolveRuntimeDefaultTrackMode(rtId, rt, ov, baseRt)
    return {
      trackMode,
      connectionPoolKey: computeConnectionPoolKey(rtId, trackMode),
    }
  }
  return {
    trackMode: "custom",
    connectionPoolKey: computeConnectionPoolKey(rtId, "custom"),
  }
}

export function getEnabledRuntimePoolModels(
  runtime: AgentRuntime | undefined,
  trackMode: "official" | "direct",
  override?: AcpRuntimeOverride
): readonly AcpOfficialModel[] {
  if (!runtime && !override) return []
  if (trackMode === "official") {
    return filterTwoStageRuntimeModels({
      allModels: runtime?.officialModels ?? [],
      stage1Initialized:
        override?.officialModelsFilterInitialized ?? runtime?.officialModelsFilterInitialized,
      stage1EnabledIds: override?.enabledOfficialModels ?? runtime?.enabledOfficialModels,
    }).stage1Models
  }
  return filterTwoStageRuntimeModels({
    allModels: override?.directModels ?? runtime?.directModels ?? [],
    stage1Initialized:
      override?.directModelsFilterInitialized ?? runtime?.directModelsFilterInitialized,
    stage1EnabledIds: override?.enabledDirectModels ?? runtime?.enabledDirectModels,
  }).stage1Models
}

export function getComposerVisibleRuntimePoolModels(
  runtime: AgentRuntime | undefined,
  trackMode: "official" | "direct",
  override?: AcpRuntimeOverride
): readonly AcpOfficialModel[] {
  if (!runtime && !override) return []
  if (trackMode === "official") {
    return filterTwoStageRuntimeModels({
      allModels: runtime?.officialModels ?? [],
      stage1Initialized:
        override?.officialModelsFilterInitialized ?? runtime?.officialModelsFilterInitialized,
      stage1EnabledIds: override?.enabledOfficialModels ?? runtime?.enabledOfficialModels,
      stage2Initialized:
        override?.composerOfficialFilterInitialized ?? runtime?.composerOfficialFilterInitialized,
      stage2VisibleIds:
        override?.composerVisibleOfficialModels ?? runtime?.composerVisibleOfficialModels,
    }).composerModels
  }
  return filterTwoStageRuntimeModels({
    allModels: override?.directModels ?? runtime?.directModels ?? [],
    stage1Initialized:
      override?.directModelsFilterInitialized ?? runtime?.directModelsFilterInitialized,
    stage1EnabledIds: override?.enabledDirectModels ?? runtime?.enabledDirectModels,
    stage2Initialized:
      override?.composerDirectFilterInitialized ?? runtime?.composerDirectFilterInitialized,
    stage2VisibleIds:
      override?.composerVisibleDirectModels ?? runtime?.composerVisibleDirectModels,
  }).composerModels
}

export function useAgentRuntimes(nodeId?: string): AgentRuntimesService | undefined {
  const ctx = useWorkbench()
  const plugins = useManagedPlugins()
  return React.useMemo(
    () => {
      const raw = ctx.get(AGENT_RUNTIMES_SERVICE) as AgentRuntimesService | undefined
      if (!raw || !nodeId) return raw
      return raw.forNode ? raw.forNode(nodeId) : raw
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [ctx, plugins, nodeId]
  )
}

export function useAgentRuntimeList(machine?: { id: string; os?: string }): readonly AgentRuntime[] {
  const service = useAgentRuntimes(machine?.id)
  const subscribe = React.useCallback(
    (listener: () => void) => (service?.subscribe ? service.subscribe(listener) : NOOP_UNSUB()),
    [service]
  )
  const getSnapshot = React.useCallback(
    () => (service ? service.list(machine) : EMPTY_RUNTIMES),
    [service, machine]
  )
  return React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

export function useAcpRuntimeOverrides(nodeId?: string): readonly AcpRuntimeOverride[] {
  const service = useAgentRuntimes(nodeId)
  const subscribe = React.useCallback(
    (listener: () => void) => (service?.subscribe ? service.subscribe(listener) : NOOP_UNSUB()),
    [service]
  )
  const getSnapshot = React.useCallback(
    () => (service ? service.overrides(nodeId) : EMPTY_OVERRIDES),
    [service, nodeId]
  )
  return React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

export function useConversationTrackMode(
  conversationId: string,
  runtimeId: string,
  nodeId?: string
): AcpTrackMode {
  const ctx = useWorkbench()
  const service = useAgentRuntimes(nodeId)
  const conversations = (
    ctx as {
      conversations?: {
        subscribe?: (fn: () => void) => () => void
        get?: (id: string) => { record?: { trackMode?: string } }
      }
    }
  ).conversations
  const subscribe = React.useCallback(
    (listener: () => void) => {
      const unsubAcp = service?.subscribe ? service.subscribe(listener) : NOOP_UNSUB()
      const unsubConv = conversations?.subscribe ? conversations.subscribe(listener) : NOOP_UNSUB()
      return () => {
        unsubAcp()
        unsubConv()
      }
    },
    [conversations, service]
  )
  const getSnapshot = React.useCallback(() => {
    const recTrack = conversations?.get?.(conversationId)?.record?.trackMode
    if (recTrack === "official" || recTrack === "direct" || recTrack === "custom") {
      return recTrack
    }
    return service ? service.getConversationTrackMode(conversationId, runtimeId) : "custom"
  }, [conversations, service, conversationId, runtimeId])
  return React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

export function useRuntimeName(id: string, machine?: { id: string; os?: string }): string {
  const list = useAgentRuntimeList(machine)
  const found = list.find((runtime) => runtime.id === id)
  const kinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  return found?.name ?? pickAcpAgentKind(kinds, id)?.defaultName ?? id
}
