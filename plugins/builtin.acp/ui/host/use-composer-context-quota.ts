import * as React from "react"

import { toast } from "@vantaloom/ui/components/sonner"

import type { AgentInputContextUsage } from "../../../builtin.conversations/ui/modules/composer/api"
import type {
  ConversationService,
  ConversationSnapshot,
} from "../../../builtin.conversations/ui/modules/conversation-data/api"
import type { FlatGatewayUsableModel } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"
import { useLocale, useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type {
  AcpRuntimeQuotaSnapshot,
  AcpTrackMode,
  AgentRuntime,
  AgentRuntimesService,
} from "../modules/acp/api"
import {
  mapQuotaWindowsToComposerQuotas,
  parseMeasuredContextSegments,
  resolveConversationContextWindow,
} from "./context-and-quota"
import { NS } from "./i18n"

export function useComposerContextAndQuota({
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
  selectedEffort,
  gatewayFlatModels,
}: {
  convId: string
  runtimeId: string
  machineId: string
  isConnectV1: boolean
  isBuiltinEngine: boolean
  effectiveTrackMode: AcpTrackMode
  supportsOfficial: boolean
  runtime: AgentRuntime | undefined
  service: AgentRuntimesService | undefined
  conversations: ConversationService
  snapshot: ConversationSnapshot
  effectiveModelId: string | undefined
  effectivePermissionModeId: string | undefined
  selectedEffort: string | undefined
  gatewayFlatModels: readonly FlatGatewayUsableModel[]
}): {
  compressing: boolean
  handleCompress: (commandText?: string) => Promise<void>
  contextUsage: AgentInputContextUsage
} {
  const _t = useT(NS)
  const locale = useLocale()

  const [compressing, setCompressing] = React.useState(false)
  const [quotaSnapshot, setQuotaSnapshot] = React.useState<AcpRuntimeQuotaSnapshot | null>(null)
  const [nowUnixMs, setNowUnixMs] = React.useState(() => Date.now())

  React.useEffect(() => {
    if (effectiveTrackMode !== "official" || !quotaSnapshot?.windows.length) return
    const timer = window.setInterval(() => setNowUnixMs(Date.now()), 60_000)
    return () => window.clearInterval(timer)
  }, [effectiveTrackMode, quotaSnapshot?.windows.length])

  const launchConfigJson = snapshot.record.launchConfigJson
  const refreshOfficialQuota = React.useCallback(
    (forceRefresh = false) => {
      if (
        !isConnectV1 ||
        effectiveTrackMode !== "official" ||
        !supportsOfficial ||
        !service?.queryQuota ||
        !runtime?.installed
      ) {
        return
      }
      void service
        .queryQuota(runtimeId, {
          conversationId: convId,
          launchConfigJson,
          forceRefresh,
          nodeId: machineId,
        })
        .then((snap) => {
          setQuotaSnapshot(snap)
          setNowUnixMs(Date.now())
        })
        .catch(() => {
          // Non-fatal: quota bar stays absent if agent binary reports no active subscription
        })
    },
    [
      convId,
      effectiveTrackMode,
      isConnectV1,
      launchConfigJson,
      machineId,
      runtime?.installed,
      runtimeId,
      service,
      supportsOfficial,
    ]
  )

  React.useEffect(() => {
    setQuotaSnapshot(null)
    refreshOfficialQuota(false)
  }, [refreshOfficialQuota])

  const prevRunningRef = React.useRef(snapshot.running)
  React.useEffect(() => {
    const wasRunning = prevRunningRef.current
    prevRunningRef.current = snapshot.running
    if (wasRunning && !snapshot.running && effectiveTrackMode === "official") {
      refreshOfficialQuota(false)
    }
  }, [effectiveTrackMode, refreshOfficialQuota, snapshot.running])

  const handleCompress = React.useCallback(
    async (commandText?: string) => {
      if (!conversations.compactSession || snapshot.running || compressing) return
      if (!effectiveModelId) {
        toast.error(_t("composer.selectModelFirstToast"))
        return
      }
      setCompressing(true)
      try {
        const compacted = await conversations.compactSession(convId, {
          modelId: effectiveModelId,
          modeId: effectivePermissionModeId,
          effort: selectedEffort || undefined,
          trackMode: effectiveTrackMode,
          ...(commandText ? { commandText } : {}),
        })
        if (compacted) toast.success(_t("composer.compactDoneToast"))
      } catch {
        // Error toast is already surfaced by TurnController
      } finally {
        setCompressing(false)
      }
    },
    [
      _t,
      compressing,
      convId,
      conversations,
      effectiveModelId,
      effectivePermissionModeId,
      effectiveTrackMode,
      selectedEffort,
      snapshot.running,
    ]
  )

  const segmentLabelOf = React.useCallback(
    (key: string): string => {
      switch (key) {
        case "system":
          return _t("composer.segmentSystem")
        case "tools":
          return _t("composer.segmentTools")
        case "history":
          return _t("composer.segmentHistory")
        case "files":
          return _t("composer.segmentFiles")
        case "attachment":
          return _t("composer.segmentAttachment")
        case "summary":
          return _t("composer.segmentSummary")
        default:
          return _t("composer.segmentOther")
      }
    },
    [_t]
  )

  const contextUsage = React.useMemo<AgentInputContextUsage>(() => {
    const used = Math.max(0, snapshot.record.contextUsedTokens ?? 0)
    const total = resolveConversationContextWindow({
      trackMode: effectiveTrackMode,
      isBuiltinEngine,
      recordWindowTokens: snapshot.record.contextWindowTokens,
      modelId: effectiveModelId || snapshot.record.activeModelId,
      gatewayModels: gatewayFlatModels,
    })
    const segments = parseMeasuredContextSegments(
      snapshot.record.contextSegmentsJson,
      segmentLabelOf
    )
    const quotas =
      effectiveTrackMode === "official"
        ? mapQuotaWindowsToComposerQuotas(
            quotaSnapshot?.windows,
            nowUnixMs,
            locale === "en" ? "en" : "zh"
          )
        : undefined
    let userMessages = 0
    let toolCalls = 0
    for (const ev of snapshot.events) {
      if (ev.kind === "user") userMessages += 1
      else if (
        ev.kind === "tool" ||
        ev.kind === "read" ||
        ev.kind === "search" ||
        ev.kind === "change" ||
        ev.kind === "plan" ||
        ev.kind === "subagent" ||
        ev.kind === "skill" ||
        ev.kind === "memory"
      ) {
        toolCalls += 1
      }
    }
    const canCompress =
      Boolean(conversations.compactSession) &&
      Boolean(effectiveModelId) &&
      !snapshot.running &&
      !compressing &&
      (snapshot.events.length > 0 || (snapshot.record.roundCount ?? 0) > 0)

    return {
      used,
      total,
      toolCalls,
      userMessages,
      segments,
      quotas,
      compressing,
      onCompress: canCompress ? () => void handleCompress() : undefined,
    }
  }, [
    compressing,
    conversations.compactSession,
    effectiveModelId,
    effectiveTrackMode,
    gatewayFlatModels,
    handleCompress,
    isBuiltinEngine,
    locale,
    nowUnixMs,
    quotaSnapshot?.windows,
    segmentLabelOf,
    snapshot.events,
    snapshot.record.activeModelId,
    snapshot.record.contextSegmentsJson,
    snapshot.record.contextUsedTokens,
    snapshot.record.contextWindowTokens,
    snapshot.record.roundCount,
    snapshot.running,
  ])

  return {
    compressing,
    handleCompress,
    contextUsage,
  }
}
