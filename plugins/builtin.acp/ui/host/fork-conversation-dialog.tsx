import * as React from "react"
import { GitForkIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@vantaloom/ui/components/dialog"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { SettingsCard } from "@vantaloom/ui/components/settings-card"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"

import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import {
  type ForkHandoffDepth,
  forkAndOpen,
  useConversationList,
  useConversations,
} from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpTrackMode,
  computeConnectionPoolKey,
  useAcpRuntimeOverrides,
  useAgentRuntimeList,
  useAgentRuntimes,
  conversationRuntimeId,
} from "../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../modules/acp/extension-points"
import {
  ForkContextAndHandoffRows,
  ForkDialogRow,
  ForkPreviewSummary,
} from "./fork-dialog/fork-context-options"
import {
  effectiveHandoffDepth,
  type ForkKeepRangePreset,
  resolveForkKeepRange,
  usesCrossAgentDeepLinkHandoff,
} from "./fork-dialog/fork-options"
import {
  buildOtherAvailableAgents,
  resolveDefaultTrackForRuntime,
} from "./fork-dialog/fork-runtimes"
import { NS as FORK_NS } from "./fork-dialog/i18n"
import { NS as ACP_NS } from "./i18n"

type ForkDirectionMode = "same_mode" | "switch_agent"

const NOOP_UNSUB = () => () => {}

function useActiveForkSourceId(): string | null {
  const service = useAgentRuntimes()
  const subscribe = React.useCallback(
    (listener: () => void) => (service?.subscribe ? service.subscribe(listener) : NOOP_UNSUB()),
    [service]
  )
  const getSnapshot = React.useCallback(
    () => service?.getForkDialogSourceId?.() ?? null,
    [service]
  )
  return React.useSyncExternalStore(subscribe, getSnapshot, () => null)
}

export function ForkConversationDialogHost() {
  const service = useAgentRuntimes()
  const sourceId = useActiveForkSourceId()
  return (
    <ForkConversationDialog
      sourceConversationId={sourceId}
      open={Boolean(sourceId)}
      onOpenChange={(next) => {
        if (!next) service?.closeForkDialog?.()
      }}
    />
  )
}

export function ForkConversationDialog({
  sourceConversationId,
  open,
  onOpenChange,
}: {
  sourceConversationId: string | null
  open: boolean
  onOpenChange: (next: boolean) => void
}) {
  const _t = useT(FORK_NS)
  const _tAcp = useT(ACP_NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const records = useConversationList()
  const acpSvc = useAgentRuntimes()

  const sourceRecord = React.useMemo(
    () => (sourceConversationId ? records.find((r) => r.id === sourceConversationId) : undefined),
    [records, sourceConversationId]
  )

  const machineFilter = React.useMemo(
    () => (sourceRecord?.machine ? { id: sourceRecord.machine } : undefined),
    [sourceRecord?.machine]
  )
  const runtimes = useAgentRuntimeList(machineFilter)
  const overrides = useAcpRuntimeOverrides()
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)

  const sourceRuntimeId = conversationRuntimeId(sourceRecord)
  const sourceRuntime = React.useMemo(
    () => runtimes.find((r) => r.id === sourceRuntimeId),
    [runtimes, sourceRuntimeId]
  )
  const sourceKind = pickAcpAgentKind(agentKinds, sourceRuntimeId, sourceRuntime?.baseRuntimeId)
  const sourceIsBuiltin =
    sourceRuntime?.kind === "builtin" || Boolean(sourceKind?.isBuiltinEngine)
  const sourceRuntimeName =
    sourceRuntime?.name ||
    sourceRecord?.runtimeName ||
    sourceKind?.defaultName ||
    sourceRuntimeId

  const sourceTrackMode: AcpTrackMode = React.useMemo(() => {
    if (sourceIsBuiltin) return "custom"
    if (
      sourceRecord?.trackMode === "official" ||
      sourceRecord?.trackMode === "direct" ||
      sourceRecord?.trackMode === "custom"
    ) {
      return sourceRecord.trackMode
    }
    return acpSvc?.getConversationTrackMode(sourceRecord?.id ?? "", sourceRuntimeId) ?? "custom"
  }, [acpSvc, sourceIsBuiltin, sourceRecord?.id, sourceRecord?.trackMode, sourceRuntimeId])

  const otherAvailableAgents = React.useMemo(
    () => buildOtherAvailableAgents(runtimes, overrides, agentKinds, sourceRuntimeId),
    [agentKinds, overrides, runtimes, sourceRuntimeId]
  )

  const [newTitle, setNewTitle] = React.useState("")
  const [direction, setDirection] = React.useState<ForkDirectionMode>("same_mode")
  const [selectedOtherAgentId, setSelectedOtherAgentId] = React.useState<string>("")
  const [retainContext, setRetainContext] = React.useState(true)
  const [keepRangePreset, setKeepRangePreset] = React.useState<ForkKeepRangePreset>("all")
  const [customRounds, setCustomRounds] = React.useState("15")
  const [handoffDepth, setHandoffDepth] = React.useState<ForkHandoffDepth>("standard")
  const [retainAllowedModels, setRetainAllowedModels] = React.useState(true)
  const [submitting, setSubmitting] = React.useState(false)

  const sourceRoundCount = React.useMemo(() => {
    if (!sourceRecord) return 0
    if (typeof sourceRecord.roundCount === "number" && sourceRecord.roundCount > 0) {
      return sourceRecord.roundCount
    }
    const snap = conversations.get(sourceRecord.id)
    return snap.events.filter((e) => e.kind === "user").length
  }, [conversations, sourceRecord])

  React.useEffect(() => {
    if (!open || !sourceRecord) return
    setNewTitle(_t("titlePrefix", { title: sourceRecord.title }))
    setDirection("same_mode")
    const firstOther = otherAvailableAgents[0]
    setSelectedOtherAgentId(firstOther ? firstOther.id : "")
    setRetainContext(sourceRoundCount > 0)
    setKeepRangePreset("all")
    setCustomRounds("15")
    setHandoffDepth("standard")
    setRetainAllowedModels(true)
    setSubmitting(false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, sourceRecord?.id])

  const selectedOtherAgent = React.useMemo(
    () => otherAvailableAgents.find((r) => r.id === selectedOtherAgentId) ?? otherAvailableAgents[0],
    [otherAvailableAgents, selectedOtherAgentId]
  )

  const targetRuntimeId =
    direction === "switch_agent" && selectedOtherAgent
      ? selectedOtherAgent.id
      : sourceRuntimeId
  const targetRuntime =
    direction === "switch_agent" ? selectedOtherAgent : sourceRuntime
  const targetBaseRuntime = React.useMemo(
    () =>
      targetRuntime?.baseRuntimeId
        ? runtimes.find((r) => r.id === targetRuntime.baseRuntimeId)
        : undefined,
    [runtimes, targetRuntime?.baseRuntimeId]
  )
  const targetOverride = React.useMemo(
    () => overrides.find((o) => o.runtimeId === targetRuntimeId),
    [overrides, targetRuntimeId]
  )
  const targetKind = pickAcpAgentKind(
    agentKinds,
    targetRuntimeId,
    targetRuntime?.baseRuntimeId || targetOverride?.baseRuntimeId
  )
  const targetIsBuiltin =
    targetRuntime?.kind === "builtin" ||
    targetBaseRuntime?.kind === "builtin" ||
    Boolean(targetKind?.isBuiltinEngine)
  const targetRuntimeName =
    targetOverride?.displayName ||
    targetRuntime?.name ||
    targetKind?.defaultName ||
    targetRuntimeId
  const targetTrackMode: AcpTrackMode =
    direction === "same_mode"
      ? sourceTrackMode
      : resolveDefaultTrackForRuntime(
          selectedOtherAgent,
          targetBaseRuntime,
          targetOverride,
          targetIsBuiltin
        )

  const sourcePoolKey =
    sourceRecord?.connectionPoolKey || computeConnectionPoolKey(sourceRuntimeId, sourceTrackMode)
  const targetPoolKey = computeConnectionPoolKey(targetRuntimeId, targetTrackMode)
  const sameModelPool = sourcePoolKey === targetPoolKey

  const keepRange = React.useMemo(
    () => resolveForkKeepRange(keepRangePreset, customRounds, sourceRoundCount),
    [customRounds, keepRangePreset, sourceRoundCount]
  )
  const showHandoffDepth = usesCrossAgentDeepLinkHandoff({
    retainContext,
    sourceRoundCount: keepRange.effectiveKeptRounds,
    sourceRuntimeId,
    targetRuntimeId,
    sourceTrackMode,
    targetTrackMode,
  })

  const formatTrackLabel = (track: AcpTrackMode) =>
    track === "official"
      ? _tAcp("composer.officialBadge")
      : track === "direct"
        ? _tAcp("composer.directBadge")
        : _tAcp("composer.gatewayBadge")

  const targetPoolLabel =
    targetPoolKey === computeConnectionPoolKey(targetRuntimeId, "custom")
      ? _t("poolGateway")
      : targetTrackMode === "official"
        ? _t("poolOfficial", { agent: targetRuntimeName })
        : _t("poolDirect", { agent: targetRuntimeName })

  const directionOptions = React.useMemo(() => {
    const out: Array<{ value: ForkDirectionMode; label: string }> = [
      { value: "same_mode", label: _t("modeSameTitle") },
    ]
    if (otherAvailableAgents.length > 0) {
      out.push({ value: "switch_agent", label: _t("modeSwitchAgentTitle") })
    }
    return out
  }, [_t, otherAvailableAgents.length])

  const canConfirm = Boolean(sourceRecord) && !submitting && (!retainContext || keepRange.valid)

  const handleConfirmFork = async () => {
    if (!sourceRecord || !canConfirm) return
    setSubmitting(true)
    const cleanTitle = newTitle.trim() || undefined
    const activeRetain = sourceRoundCount > 0 && retainContext
    try {
      const keepExactFrozenSnapshot =
        direction === "same_mode" &&
        targetRuntimeId === sourceRuntimeId &&
        targetTrackMode === sourceTrackMode &&
        Boolean(sourceRecord.launchConfigJson)
      const targetLaunchConfigJson = keepExactFrozenSnapshot
        ? sourceRecord.launchConfigJson
        : acpSvc?.captureLaunchSnapshotJson?.(
            targetRuntimeId,
            sourceRecord.machine || "local",
            targetTrackMode
          )
      const created = await forkAndOpen(ctx, sourceRecord.id, {
        title: cleanTitle,
        target: {
          targetRuntime: targetRuntimeId,
          targetRuntimeName,
          targetTrackMode,
          targetConnectionPoolKey: targetPoolKey,
          targetLaunchConfigJson,
          retainContext: activeRetain,
          keepLastNRounds: activeRetain ? keepRange.keepLastNRounds : undefined,
          handoffDepth: activeRetain ? effectiveHandoffDepth(showHandoffDepth, handoffDepth) : undefined,
          retainAllowedModels: sameModelPool && retainAllowedModels,
        },
      })
      if (!created) return
      acpSvc?.setConversationTrackMode(created.id, targetTrackMode)
      onOpenChange(false)
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err)
      toast.error(detail ? _t("toastFailedWithReason", { error: detail }) : _t("toastFailed"))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open && Boolean(sourceRecord)} onOpenChange={onOpenChange}>
      <DialogContent aria-describedby={undefined} className="max-w-lg">
        {sourceRecord ? (
          <>
            <DialogHeader>
              <DialogTitle>{_t("dialogTitle")}</DialogTitle>
            </DialogHeader>

            <DialogBody>
              <SettingsCard>
                <ForkDialogRow label={_t("titleLabel")}>
                  <Input
                    value={newTitle}
                    onChange={(e) => setNewTitle(e.target.value)}
                    disabled={submitting}
                    className="h-8 w-72"
                  />
                </ForkDialogRow>

                {directionOptions.length > 1 ? (
                  <ForkDialogRow label={_t("sectionDirection")}>
                    <OptionSelect
                      size="sm"
                      className="w-72"
                      aria-label={_t("sectionDirection")}
                      value={direction}
                      onValueChange={(val) => setDirection(val as ForkDirectionMode)}
                      options={directionOptions}
                    />
                  </ForkDialogRow>
                ) : null}

                {direction === "switch_agent" && otherAvailableAgents.length > 0 ? (
                  <ForkDialogRow label={_t("pickAgentLabel")}>
                    <OptionSelect
                      size="sm"
                      className="w-72"
                      aria-label={_t("pickAgentLabel")}
                      value={selectedOtherAgent?.id ?? ""}
                      onValueChange={setSelectedOtherAgentId}
                      options={otherAvailableAgents.map((agent) => ({
                        value: agent.id,
                        label: agent.name,
                      }))}
                    />
                  </ForkDialogRow>
                ) : null}

                <ForkContextAndHandoffRows
                  sourceRoundCount={sourceRoundCount}
                  retainContext={retainContext}
                  onRetainContextChange={setRetainContext}
                  keepRangePreset={keepRangePreset}
                  onKeepRangePresetChange={setKeepRangePreset}
                  customRounds={customRounds}
                  onCustomRoundsChange={setCustomRounds}
                  showHandoffDepth={showHandoffDepth}
                  handoffDepth={handoffDepth}
                  onHandoffDepthChange={setHandoffDepth}
                  disabled={submitting}
                />

                <ForkDialogRow label={_t("retainModelsTitle")}>
                  <Switch
                    checked={sameModelPool && retainAllowedModels}
                    disabled={!sameModelPool || submitting}
                    onCheckedChange={setRetainAllowedModels}
                  />
                </ForkDialogRow>
              </SettingsCard>

              <ForkPreviewSummary
                sourceRuntimeName={sourceRuntimeName}
                sourceTrackLabel={formatTrackLabel(sourceTrackMode)}
                targetRuntimeName={targetRuntimeName}
                targetTrackLabel={formatTrackLabel(targetTrackMode)}
                sourceRoundCount={sourceRoundCount}
                retainContext={retainContext}
                effectiveKeptRounds={keepRange.effectiveKeptRounds}
                keepLastNRounds={keepRange.keepLastNRounds}
                showHandoffDepth={showHandoffDepth}
                handoffDepth={handoffDepth}
                sameModelPool={sameModelPool}
                retainAllowedModels={retainAllowedModels}
                targetPoolLabel={targetPoolLabel}
              />
            </DialogBody>

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={submitting}
                onClick={() => onOpenChange(false)}
              >
                {_t("cancel")}
              </Button>
              <Button
                type="button"
                disabled={!canConfirm}
                onClick={() => void handleConfirmFork()}
              >
                <GitForkIcon />
                {submitting ? _t("submitting") : _t("confirm")}
              </Button>
            </DialogFooter>
          </>
        ) : null}
      </DialogContent>
    </Dialog>
  )
}
