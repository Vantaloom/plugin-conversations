import * as React from "react"
import type { Context } from "@vantaloom/workbench-kernel"

import { toast } from "@vantaloom/ui/components/sonner"

import type { AgentInputComposerProps, AgentInputOption } from "../../../builtin.conversations/ui/modules/composer/api"
import type { ConversationRecord } from "../../../builtin.conversations/ui/modules/conversation-data/api"

import type { AcpTrackMode, AgentRuntime, AgentRuntimesService } from "../modules/acp/api"
import { pickPoolEffort } from "./model-gating"
import {
  normalizeTurnEffort,
  pendingTurnSettings,
  sameTurnSettings,
  type TurnSettings,
  turnSettingsOf,
} from "./turn-settings"

const AUTO_PROBE_RETRY_COOLDOWN_MS = 15_000

export function useAutoOfficialModelProbe({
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
}: {
  ctx: Context
  isConnectV1: boolean
  supportsOfficial: boolean
  effectiveTrackMode: AcpTrackMode
  service: AgentRuntimesService | undefined
  runtime: AgentRuntime | undefined
  probing: boolean
  machineId: string
  runtimeId: string
  formatErrorToast: (error: string) => string
}): void {
  const autoProbedRef = React.useRef<Set<string>>(new Set())
  const autoProbeFailedAtRef = React.useRef<Map<string, number>>(new Map())
  const formatErrRef = React.useRef(formatErrorToast)
  formatErrRef.current = formatErrorToast

  React.useEffect(() => {
    if (!isConnectV1) {
      autoProbeFailedAtRef.current.clear()
      return
    }
    if (
      !supportsOfficial ||
      effectiveTrackMode !== "official" ||
      !service ||
      !runtime?.installed
    ) {
      return
    }
    if ((runtime.officialModels?.length ?? 0) > 0 || probing) return
    const key = `${machineId}:${runtimeId}:official`
    if (autoProbedRef.current.has(key)) return
    const lastFailedAt = autoProbeFailedAtRef.current.get(key)
    if (lastFailedAt && Date.now() - lastFailedAt < AUTO_PROBE_RETRY_COOLDOWN_MS) return
    autoProbedRef.current.add(key)
    void service
      .probeModels(runtimeId, machineId, "official")
      .then(() => {
        autoProbeFailedAtRef.current.delete(key)
      })
      .catch((err) => {
        autoProbedRef.current.delete(key)
        const conn = ctx.backend.getConnectionSnapshot()
        if (conn.connected && conn.wireMode === "connect-v1") {
          autoProbeFailedAtRef.current.set(key, Date.now())
          toast.error(
            formatErrRef.current(err instanceof Error ? err.message : String(err))
          )
        } else {
          autoProbeFailedAtRef.current.delete(key)
        }
      })
  }, [
    ctx,
    effectiveTrackMode,
    isConnectV1,
    machineId,
    probing,
    runtime?.installed,
    runtime?.officialModels?.length,
    runtimeId,
    service,
    supportsOfficial,
  ])
}

export function useComposerOptionSyncAndPendingTurn({
  convId,
  machineId,
  isConnectV1,
  service,
  composerProps,
  record,
  running,
  autoModeAvailable,
  filteredPermissionModes,
  effectivePermissionModeId,
  effectiveModelId,
  hasExplicitPoolLock,
  recordTrackMode,
  activePool,
  gatedOptions,
  mergedModels,
  dynamicEfforts,
  defaultEffortLevel,
  formatErrorToast,
}: {
  convId: string
  machineId: string
  isConnectV1: boolean
  service: AgentRuntimesService | undefined
  composerProps: AgentInputComposerProps
  record: ConversationRecord
  running: boolean
  autoModeAvailable: boolean
  filteredPermissionModes: readonly AgentInputOption[] | undefined
  effectivePermissionModeId: string | undefined
  effectiveModelId: string | undefined
  hasExplicitPoolLock: boolean
  recordTrackMode: string | undefined
  activePool: AcpTrackMode
  gatedOptions: ReadonlyArray<{ id: string; source: AcpTrackMode; disabled?: boolean }>
  mergedModels: readonly AgentInputOption[]
  dynamicEfforts: readonly AgentInputOption[] | undefined
  defaultEffortLevel: string | undefined
  formatErrorToast: (error: string) => string
}): {
  submitEffort: string
  selectedTurn: TurnSettings
  pendingSettings: ReturnType<typeof pendingTurnSettings>
  markStartingWithSelectedTurn: () => void
} {
  const formatErrRef = React.useRef(formatErrorToast)
  formatErrRef.current = formatErrorToast

  const onPermissionModeChangeRef = React.useRef(composerProps.onPermissionModeChange)
  onPermissionModeChangeRef.current = composerProps.onPermissionModeChange
  React.useEffect(() => {
    if (
      !effectivePermissionModeId ||
      effectivePermissionModeId === composerProps.permissionModeId
    ) {
      return
    }
    const opt = filteredPermissionModes?.find((m) => m.id === effectivePermissionModeId)
    if (opt) {
      onPermissionModeChangeRef.current?.(opt.id, opt)
    }
  }, [
    composerProps.permissionModeId,
    effectivePermissionModeId,
    filteredPermissionModes,
  ])

  const onModelChangeRef = React.useRef(composerProps.onModelChange)
  onModelChangeRef.current = composerProps.onModelChange
  React.useEffect(() => {
    if (!effectiveModelId || effectiveModelId === composerProps.modelId) return
    if (hasExplicitPoolLock && activePool !== recordTrackMode) return
    const hitGated = gatedOptions.find((m) => m.id === effectiveModelId && !m.disabled)
    if (!hitGated || hitGated.source !== activePool) return
    const opt = mergedModels.find((m) => m.id === effectiveModelId && !m.disabled)
    if (opt) {
      onModelChangeRef.current?.(opt.id, opt)
    }
  }, [
    activePool,
    composerProps.modelId,
    effectiveModelId,
    gatedOptions,
    hasExplicitPoolLock,
    mergedModels,
    recordTrackMode,
  ])

  const onEffortChangeRef = React.useRef(composerProps.onEffortChange)
  onEffortChangeRef.current = composerProps.onEffortChange
  React.useEffect(() => {
    if (!dynamicEfforts) return
    if (dynamicEfforts.length === 0) {
      if (composerProps.selectedEffort) {
        onEffortChangeRef.current?.("", { id: "", label: "" })
      }
      return
    }
    if (dynamicEfforts.some((o) => o.id === composerProps.selectedEffort)) return
    // 当前档这个模型没有（切了模型）：换成它的默认档（pickPoolEffort）。
    const targetId = pickPoolEffort(
      dynamicEfforts.map((o) => o.id),
      composerProps.selectedEffort,
      defaultEffortLevel
    )
    const target = dynamicEfforts.find((o) => o.id === targetId)
    if (target) {
      onEffortChangeRef.current?.(target.id, target)
    }
  }, [composerProps.selectedEffort, defaultEffortLevel, dynamicEfforts])

  const submitEffort = React.useMemo(() => {
    const noConfigurableEfforts = dynamicEfforts !== undefined && dynamicEfforts.length === 0
    if (noConfigurableEfforts) return ""
    if (dynamicEfforts && composerProps.selectedEffort) {
      return pickPoolEffort(
        dynamicEfforts.map((o) => o.id),
        composerProps.selectedEffort,
        defaultEffortLevel
      )
    }
    return composerProps.selectedEffort ?? ""
  }, [composerProps.selectedEffort, defaultEffortLevel, dynamicEfforts])

  const submitMode = React.useMemo(() => {
    const rawMode = effectivePermissionModeId ?? "acceptEdits"
    return !autoModeAvailable && rawMode === "auto" ? "acceptEdits" : rawMode
  }, [effectivePermissionModeId, autoModeAvailable])

  const selectedTurn = React.useMemo<TurnSettings>(
    () => ({
      modelId: effectiveModelId ?? "",
      modeId: submitMode,
      effort: normalizeTurnEffort(submitEffort),
    }),
    [effectiveModelId, submitEffort, submitMode]
  )
  const recordTurn = React.useMemo(() => turnSettingsOf(record), [record])

  const [startingWith, setStartingWith] = React.useState<TurnSettings | null>(null)
  const recordTurnKey = JSON.stringify(recordTurn)
  React.useEffect(() => {
    setStartingWith(null)
  }, [recordTurnKey])
  React.useEffect(() => {
    if (startingWith && !running) setStartingWith(null)
  }, [running, startingWith])

  const hasActiveBaseline = Boolean(
    record.activeModelId || record.activeModeId || record.activeEffort || (record.roundCount ?? 0) > 0
  )
  const hasDefaultOption = React.useMemo(
    () => (dynamicEfforts ? dynamicEfforts.some((o) => o.id === "default" || o.id === "") : true),
    [dynamicEfforts]
  )
  const appliedTurn = startingWith ?? recordTurn
  const pendingSettings = React.useMemo(
    () =>
      pendingTurnSettings(running, selectedTurn, appliedTurn, {
        hasActiveBaseline,
        defaultEffortLevel,
        hasDefaultOption,
      }),
    [appliedTurn, defaultEffortLevel, hasActiveBaseline, hasDefaultOption, running, selectedTurn]
  )

  const selectedTurnKey = JSON.stringify(selectedTurn)
  const appliedTurnRef = React.useRef(appliedTurn)
  appliedTurnRef.current = appliedTurn
  React.useEffect(() => {
    if (!isConnectV1 || !service?.setNextTurnSettings) return
    const last = service.getLastPushedTurnSettings?.(convId)
    if (last === selectedTurnKey) return
    const picked = JSON.parse(selectedTurnKey) as TurnSettings
    service.setLastPushedTurnSettings?.(convId, selectedTurnKey)
    if (last === undefined && sameTurnSettings(picked, appliedTurnRef.current)) return
    service.setNextTurnSettings(convId, picked, machineId).catch((err) => {
      service.setLastPushedTurnSettings?.(convId, null)
      toast.error(formatErrRef.current(err instanceof Error ? err.message : String(err)))
    })
  }, [convId, isConnectV1, machineId, selectedTurnKey, service])

  const markStartingWithSelectedTurn = React.useCallback(() => {
    setStartingWith(selectedTurn)
  }, [selectedTurn])

  return {
    submitEffort,
    selectedTurn,
    pendingSettings,
    markStartingWithSelectedTurn,
  }
}
