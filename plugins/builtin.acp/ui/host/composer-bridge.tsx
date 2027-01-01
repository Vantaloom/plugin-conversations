// 输入框模型菜单的三档模型池物理隔离桥（包裹 CONVERSATION_SEAMS.composer）：
//   · 严格锁池：会话在创建或 Fork 时确定所属模型池（官方订阅池 / 智能体专属直连池 / 全局网关渠道池），会话中途禁止跨池切换；
//   · 远端会话严格读取所属机器 `record.machine` 的 `agentRuntimes.forNode` 与 `modelGateway.forNode`；
//   · 模型菜单底部统一固定提供「配置可用模型…」入口，点击弹出双栏 `AvailableModelsDialog`。

import * as React from "react"
import { SlidersHorizontalIcon } from "lucide-react"
import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { DropdownMenuItem } from "@vantaloom/ui/components/dropdown-menu"
import { toast } from "@vantaloom/ui/components/sonner"

import type {
  AgentInputComposerProps,
  AgentInputOption,
} from "../../../builtin.conversations/ui/modules/composer/api"
import { useConversation, useConversations } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { useModelGatewayValue } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"
import { restoredPermissionMode, useComposerDraft } from "../../../builtin.session-files/ui/modules/session-files/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpTrackMode,
  getComposerVisibleRuntimePoolModels,
  getEnabledRuntimePoolModels,
  parseConversationLaunchSnapshot,
  useAcpRuntimeOverrides,
  useAgentRuntimeList,
  useAgentRuntimes,
  useConversationTrackMode,
  conversationRuntimeId,
} from "../modules/acp/api"
import { ConversationAvailableModelsDialog } from "./available-models-dialog"
import {
  buildMergedComposerModels,
  formatAcpEffortTierLabel,
  resolveComposerEffortOptions,
  trySwitchComposerModelByCommand,
} from "./composer-model-options"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
  resolveAcpBaseRuntimeId,
} from "../modules/acp/extension-points"
import { NS } from "./i18n"
import { localCommandOf } from "./local-command"
import {
  type ModelCommandChoice,
  parseModelCommand,
  withModelCommand,
} from "./model-command"
import { computeAcpComposerModelState } from "./model-gating"
import { AUTO_APPROVAL_CAPABILITY, conversationPermissionMode, isAutoModeAvailable } from "./permission-mode-defaults"
import { selectedModeForNextTurn } from "./turn-settings"
import { useAgentDefaultModelIcon } from "./use-agent-default-model-icon"
import { useComposerContextAndQuota } from "./use-composer-context-quota"
import {
  useAutoOfficialModelProbe,
  useComposerOptionSyncAndPendingTurn,
} from "./use-composer-turn-sync"

export function wrapAcpComposer(
  Next: React.ComponentType<AgentInputComposerProps>,
  props: AgentInputComposerProps
): React.ReactElement | null {
  const convId = props.conversationId ?? props.composerDropId
  if (!convId || props.hideComposerOptions) {
    return <Next {...props} />
  }
  return <AcpConversationComposer Next={Next} convId={convId} composerProps={props} />
}

function AcpConversationComposer({
  Next,
  convId,
  composerProps,
}: {
  Next: React.ComponentType<AgentInputComposerProps>
  convId: string
  composerProps: AgentInputComposerProps
}) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const conversations = useConversations()
  const snapshot = useConversation(convId)
  const runtimeId = conversationRuntimeId(snapshot.record)
  const machineId = ctx.backend?.normalizeNodeId
    ? ctx.backend.normalizeNodeId(snapshot.record.machine)
    : (snapshot.record.machine || "local")
  const service = useAgentRuntimes(machineId)
  const runtimes = useAgentRuntimeList({ id: machineId })
  const overrides = useAcpRuntimeOverrides(machineId)
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const runtime = React.useMemo(
    () => runtimes.find((r) => r.id === runtimeId),
    [runtimes, runtimeId]
  )
  const override = React.useMemo(
    () => overrides.find((o) => o.runtimeId === runtimeId),
    [overrides, runtimeId]
  )
  const trackMode = useConversationTrackMode(convId, runtimeId, machineId)
  const gatewayFlatModels = useModelGatewayValue((s) => s.usableChannelModels(), machineId)
  const gatewayVisibleSet = useModelGatewayValue((s) => s.composerVisibleGatewayIds(), machineId)

  const isConnectV1 = React.useSyncExternalStore(
    React.useCallback((fn: () => void) => ctx.backend.subscribeConnection(fn), [ctx]),
    () => {
      const conn = ctx.backend.getConnectionSnapshot()
      return conn.connected && conn.wireMode === "connect-v1"
    },
    () => false
  )

  const [availableDialogOpen, setAvailableDialogOpen] = React.useState(false)

  const baseRuntimeId = resolveAcpBaseRuntimeId(
    runtimeId,
    runtime?.baseRuntimeId,
    override?.baseRuntimeId
  )
  const agentKind = React.useMemo(
    () => pickAcpAgentKind(agentKinds, runtimeId, baseRuntimeId),
    [agentKinds, baseRuntimeId, runtimeId]
  )
  const isBuiltinEngine =
    runtime?.kind === "builtin" || Boolean(agentKind?.isBuiltinEngine)

  const recordTrackMode = snapshot.record.trackMode
  const hasExplicitPoolLock =
    recordTrackMode === "official" ||
    recordTrackMode === "direct" ||
    recordTrackMode === "custom"
  const isExternalAcp =
    recordTrackMode === "official" ||
    recordTrackMode === "direct" ||
    !isBuiltinEngine
  const effectiveTrackMode: AcpTrackMode = hasExplicitPoolLock
    ? recordTrackMode
    : isExternalAcp
      ? trackMode
      : "custom"

  const supportsOfficial =
    !isBuiltinEngine && (runtime?.supportsOfficialSubscription ?? true)
  const supportsDirect =
    runtime?.supportsDirectEndpoint ?? runtime?.supportsGatewayOverride ?? true
  const probing = service?.isProbingModels(runtimeId, machineId, effectiveTrackMode) ?? false

  const convModelsOwned = snapshot.record.allowedModelsInitialized === true
  const visibleOfficialModels = React.useMemo(
    () =>
      convModelsOwned
        ? getEnabledRuntimePoolModels(runtime, "official", override)
        : getComposerVisibleRuntimePoolModels(runtime, "official", override),
    [convModelsOwned, override, runtime]
  )
  const visibleDirectModels = React.useMemo(
    () =>
      convModelsOwned
        ? getEnabledRuntimePoolModels(runtime, "direct", override)
        : getComposerVisibleRuntimePoolModels(runtime, "direct", override),
    [convModelsOwned, override, runtime]
  )

  const formatErrorToast = React.useCallback(
    (error: string) => _t("adapter.toastActionFailed", { error }),
    [_t]
  )

  useAutoOfficialModelProbe({
    ctx,
    isConnectV1,
    supportsOfficial,
    effectiveTrackMode,
    service,
    runtime,
    probing,
    machineId,
    runtimeId,
    formatErrorToast,
  })

  const convAllowedIds = snapshot.record.allowedModelIds

  const gated = React.useMemo(() => {
    const baseModels = convModelsOwned
      ? gatewayFlatModels.map((m) => ({
          id: m.qualifiedId,
          label: m.displayName || m.modelId,
          description: m.channelName,
          disabled: false,
        }))
      : machineId !== "local"
        ? gatewayFlatModels
            .filter((m) => m.composerVisible && (!gatewayVisibleSet || gatewayVisibleSet.has(m.qualifiedId)))
            .map((m) => ({
              id: m.qualifiedId,
              label: m.displayName || m.modelId,
              description: m.channelName,
              disabled: false,
            }))
        : (composerProps.models ?? []).map((m) => ({
            id: m.id,
            label: typeof m.label === "string" ? m.label : m.id,
            description: typeof m.description === "string" ? m.description : undefined,
            disabled: m.disabled,
          }))
    return computeAcpComposerModelState({
      supportsOfficial,
      supportsDirect,
      trackMode: effectiveTrackMode,
      officialModels: visibleOfficialModels,
      directModels: visibleDirectModels,
      customModels: baseModels,
      allowedModelIds: convAllowedIds,
      currentModelId: composerProps.modelId,
    })
  }, [
    composerProps.modelId,
    composerProps.models,
    convAllowedIds,
    convModelsOwned,
    effectiveTrackMode,
    gatewayFlatModels,
    gatewayVisibleSet,
    machineId,
    supportsDirect,
    supportsOfficial,
    visibleDirectModels,
    visibleOfficialModels,
  ])

  const defaultModelIcon = useAgentDefaultModelIcon(baseRuntimeId || runtimeId)

  const mergedModels = React.useMemo<AgentInputOption[]>(
    () =>
      buildMergedComposerModels({
        t: _t,
        baseOptions: machineId === "local" ? composerProps.models : undefined,
        gatewayFlatModels,
        gatedOptions: gated.options,
        defaultModelIcon,
      }),
    [_t, composerProps.models, defaultModelIcon, gated.options, gatewayFlatModels, machineId]
  )

  const effectiveModelId = gated.effectiveModelId

  const modelChoices = React.useMemo<ModelCommandChoice[]>(() => {
    const icons = new Map(mergedModels.map((m) => [m.id, m.icon]))
    return gated.options
      .filter((o) => !o.disabled)
      .map((o) => ({
        id: o.id,
        name: o.source === "custom" && o.description ? `${o.description}:${o.label}` : o.label,
        icon: icons.get(o.id),
      }))
  }, [gated.options, mergedModels])
  const modelChoicesRef = React.useRef(modelChoices)
  modelChoicesRef.current = modelChoices
  const commandProviders = React.useMemo(
    () =>
      withModelCommand(composerProps.commandProviders, () => modelChoicesRef.current, {
        description: _t("composer.cmdModelDesc"),
        group: _t("composer.cmdGroupAgent"),
      }),
    [_t, composerProps.commandProviders]
  )

  const formatEffortTierLabel = React.useCallback(
    (tier: string) => formatAcpEffortTierLabel(tier, _t),
    [_t]
  )

  const effortResolution = React.useMemo(
    () =>
      resolveComposerEffortOptions({
        effectiveModelId,
        activePool: gated.activePool,
        fallbackEffortOptions: composerProps.effortOptions,
        gatewayFlatModels,
        runtime,
        override,
        runtimeId,
        baseRuntimeId,
        agentKinds,
        formatLabel: formatEffortTierLabel,
      }),
    [
      agentKinds,
      baseRuntimeId,
      composerProps.effortOptions,
      effectiveModelId,
      formatEffortTierLabel,
      gated.activePool,
      gatewayFlatModels,
      override,
      runtime,
      runtimeId,
    ]
  )

  const dynamicEfforts = effortResolution.options
  const scopedPlugins = React.useMemo(() => ctx.plugins.forNode(machineId), [ctx.plugins, machineId])
  const kernelPlugins = React.useSyncExternalStore(
    scopedPlugins.subscribe,
    scopedPlugins.kernelPlugins,
    scopedPlugins.kernelPlugins
  )
  const hostAutoApproval = kernelPlugins.some((p) => p.wanted && p.provides.includes(AUTO_APPROVAL_CAPABILITY))
  const autoModeAvailable = isAutoModeAvailable(effectiveTrackMode, agentKind, hostAutoApproval)
  const draft = useComposerDraft(convId)
  const createdModeId = React.useMemo(
    () => parseConversationLaunchSnapshot(snapshot.record.launchConfigJson)?.permissionModeId,
    [snapshot.record.launchConfigJson]
  )
  const conversationModeId = conversationPermissionMode(
    restoredPermissionMode(draft?.options, snapshot.record.activeModeId),
    createdModeId,
    composerProps.permissionModeId ?? ""
  )

  const filteredPermissionModes = React.useMemo(() => {
    const rawModes = composerProps.permissionModes
    if (!rawModes) return rawModes
    if (autoModeAvailable) return rawModes
    return rawModes.filter((m) => m.id !== "auto")
  }, [composerProps.permissionModes, autoModeAvailable])

  const effectivePermissionModeId = React.useMemo(() => {
    const cur = conversationModeId
    if (!autoModeAvailable && cur === "auto") {
      return (
        filteredPermissionModes?.find((m) => m.id === "acceptEdits")?.id ??
        filteredPermissionModes?.[0]?.id ??
        "acceptEdits"
      )
    }
    return cur
  }, [conversationModeId, filteredPermissionModes, autoModeAvailable])

  const { submitEffort, pendingSettings, markStartingWithSelectedTurn } =
    useComposerOptionSyncAndPendingTurn({
      convId,
      machineId,
      isConnectV1,
      service,
      composerProps,
      record: snapshot.record,
      running: snapshot.running,
      selectionReady: Boolean(draft) && snapshot.status === "ready" &&
        (!snapshot.running || Boolean(snapshot.record.activeModeId || draft?.options.permissionModePicked)),
      selectedModeId: selectedModeForNextTurn(
        draft?.options.permissionModeId,
        draft?.options.permissionModePicked,
        snapshot.record.activeModeId,
        effectivePermissionModeId
      ),
      repairLegacyAuto: Boolean(snapshot.record.activeModeId && snapshot.record.activeModeId !== "auto" &&
        !draft?.options.permissionModePicked && draft?.options.permissionModeId === "auto"),
      autoModeAvailable,
      effectivePermissionModeId,
      effectiveModelId,
      hasExplicitPoolLock,
      recordTrackMode,
      activePool: gated.activePool,
      gatedOptions: gated.options,
      mergedModels,
      dynamicEfforts,
      defaultEffortLevel: effortResolution.defaultLevel,
      formatErrorToast,
    })

  const { compressing, handleCompress, contextUsage } = useComposerContextAndQuota({
    convId,
    runtimeId,
    machineId,
    isConnectV1,
    isBuiltinEngine,
    effectiveTrackMode,
    supportsOfficial,
    runtime,
    service,
    conversations,
    snapshot,
    effectiveModelId,
    effectivePermissionModeId,
    selectedEffort: composerProps.selectedEffort,
    gatewayFlatModels,
  })

  const footer = (
    <>
      {composerProps.modelMenuFooter}
      <DropdownMenuItem
        data-slot="composer-configure-available-models"
        className="h-7 min-h-0 gap-2 rounded-md px-2.5 py-0 text-body font-normal"
        onSelect={() => {
          setAvailableDialogOpen(true)
        }}
      >
        <SlidersHorizontalIcon className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate">
          {_t("composer.configureAvailableModels")}
        </span>
      </DropdownMenuItem>
    </>
  )

  return (
    <>
      <Next
        {...composerProps}
        models={mergedModels}
        modelId={effectiveModelId}
        permissionModes={filteredPermissionModes}
        permissionModeId={effectivePermissionModeId}
        effortOptions={dynamicEfforts}
        pendingSettings={pendingSettings}
        selectedEffort={
          dynamicEfforts && dynamicEfforts.length === 0
            ? undefined
            : composerProps.selectedEffort
        }
        contextUsage={composerProps.contextUsage ?? contextUsage}
        modelMenuFooter={footer}
        commandProviders={commandProviders}
        allowSubmitWithoutModel={(val) => parseModelCommand(val) !== null}
        onSchedule={
          composerProps.onSchedule
            ? (payload) => {
                const command = localCommandOf(payload.value)
                if (command) {
                  toast.error(_t("composer.localCommandNotSchedulable", { command }))
                  return false
                }
                if (!effectiveModelId) {
                  toast.error(_t("composer.selectModelFirstToast"))
                  return false
                }
                return composerProps.onSchedule?.({
                  ...payload,
                  modelId: effectiveModelId,
                })
              }
            : undefined
        }
        onSubmit={(payload) => {
          const switched = trySwitchComposerModelByCommand({
            payload,
            choices: modelChoicesRef.current,
            mergedModels,
            onModelChange: composerProps.onModelChange,
            t: _t,
          })
          if (switched !== null) return switched ? undefined : false
          const trimmedVal = payload.value.trim()
          if (!effectiveModelId) {
            toast.error(_t("composer.selectModelFirstToast"))
            return false
          }
          if (localCommandOf(trimmedVal) === "/compact" && !snapshot.running) {
            if (compressing) return false
            void handleCompress(trimmedVal)
            return
          }
          if (!composerProps.onSubmit) return
          const rawMode = effectivePermissionModeId ?? payload.permissionModeId ?? "acceptEdits"
          const validMode = !autoModeAvailable && rawMode === "auto" ? "acceptEdits" : rawMode
          if (!snapshot.running) markStartingWithSelectedTurn()
          return composerProps.onSubmit({
            ...payload,
            modelId: effectiveModelId,
            permissionModeId: validMode,
            effort: submitEffort,
          })
        }}
      />
      <ConversationAvailableModelsDialog
        open={availableDialogOpen}
        onOpenChange={setAvailableDialogOpen}
        conversationId={convId}
        runtimeId={runtimeId}
        runtime={runtime}
        activePool={gated.activePool}
      />
    </>
  )
}
