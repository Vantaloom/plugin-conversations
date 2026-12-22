import * as React from "react"
import { CheckCheckIcon, SlidersHorizontalIcon } from "lucide-react"
import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { Dialog, DialogContent } from "@vantaloom/ui/components/dialog"
import { Switch } from "@vantaloom/ui/components/switch"
import { cn } from "@vantaloom/ui/lib/utils"

import { useConversation, useConversations } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { useModelGatewayValue } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"
import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { SearchField } from "@vantaloom/plugin-sdk/shared/gallery"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"
import { RecognizedModelIcon } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import {
  type AgentRuntime,
  useAcpRuntimeOverrides,
} from "../modules/acp/api"
import { buildAvailableModelChannelRows } from "./available-models-channels"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  type AcpSubagentModelCapability,
  pickAcpAgentKind,
  resolveAcpBaseRuntimeId,
} from "../modules/acp/extension-points"
import { NS } from "./i18n"
import {
  SubagentModelCell,
  type VirtualChannelRow,
  VirtualChannelSidebar,
} from "./subagent-model-cell"
import { useAgentDefaultModelIcon } from "./use-agent-default-model-icon"

/** 一份「可用模型与子代理」设置：一个会话的（E6），或工程模板的（L58）。 */
export interface AvailableModelsValue {
  /** 已经有自己的一份（会话：allowedModelsInitialized；工程模板：设了可用模型）。没有 = 显示现在实际看得到的。 */
  owned: boolean
  allowedModelIds?: readonly string[]
  subagentModelIds?: readonly string[]
  subagentModelSlots?: Readonly<Record<string, string>>
  subagentInheritDisabled?: boolean
}

export interface AvailableModelsPatch {
  allowedModelIds?: string[]
  subagentModelIds?: string[]
  subagentModelSlots?: Record<string, string>
  subagentInheritDisabled?: boolean
}

export function ConversationAvailableModelsDialog({
  conversationId,
  ...rest
}: {
  open: boolean
  onOpenChange: (next: boolean) => void
  conversationId: string
  runtimeId: string
  runtime?: AgentRuntime
  activePool: "official" | "direct" | "custom"
}) {
  const conversations = useConversations()
  const record = useConversation(conversationId).record
  const value = React.useMemo<AvailableModelsValue>(
    () => ({
      owned: record.allowedModelsInitialized === true,
      allowedModelIds: record.allowedModelIds,
      subagentModelIds: record.subagentModelIds,
      subagentModelSlots: record.subagentModelSlots,
      subagentInheritDisabled: record.subagentInheritDisabled,
    }),
    [
      record.allowedModelIds,
      record.allowedModelsInitialized,
      record.subagentInheritDisabled,
      record.subagentModelIds,
      record.subagentModelSlots,
    ]
  )
  const onChange = React.useCallback(
    (patch: AvailableModelsPatch) => conversations.update(conversationId, patch),
    [conversationId, conversations]
  )
  return (
    <AvailableModelsDialog
      {...rest}
      machine={record.machine}
      value={value}
      onChange={onChange}
    />
  )
}

/**
 * 双栏「配置可用模型」弹窗本身：左边渠道（网关档）或智能体的虚拟渠道（官方订阅 / 专属直连），右边模型与子代理列。
 * 传入 `machine` 时读取目标机器的 `agentRuntimes.forNode` 与 `modelGateway.forNode`。
 */
export function AvailableModelsDialog({
  open,
  onOpenChange,
  value,
  onChange,
  runtimeId,
  runtime,
  activePool,
  machine,
  subagentCapability,
}: {
  open: boolean
  onOpenChange: (next: boolean) => void
  value: AvailableModelsValue
  onChange: (patch: AvailableModelsPatch) => void
  runtimeId: string
  runtime?: AgentRuntime
  activePool: "official" | "direct" | "custom"
  machine?: string
  subagentCapability?: AcpSubagentModelCapability
}) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const targetNode = ctx.backend?.normalizeNodeId
    ? ctx.backend.normalizeNodeId(machine)
    : (machine?.trim() || "local")
  const defaultModelIcon = useAgentDefaultModelIcon(runtime?.baseRuntimeId || runtimeId)
  const overrides = useAcpRuntimeOverrides(targetNode)
  const record = value
  const owned = value.owned
  const ownList = React.useMemo(() => new Set(record.allowedModelIds ?? []), [record.allowedModelIds])
  const subagentIds = React.useMemo(() => new Set(record.subagentModelIds ?? []), [record.subagentModelIds])
  const slots = React.useMemo(() => record.subagentModelSlots ?? {}, [record.subagentModelSlots])

  const override = React.useMemo(
    () => overrides.find((o) => o.runtimeId === runtimeId),
    [overrides, runtimeId]
  )

  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const baseId = resolveAcpBaseRuntimeId(runtimeId, runtime?.baseRuntimeId, override?.baseRuntimeId)
  const agentKind = pickAcpAgentKind(agentKinds, runtimeId, baseId)
  const subCap = agentKind?.subagentModels ?? subagentCapability
  const supportsSubagentModels = Boolean(subCap && (subCap.allPools || activePool === "custom"))
  const subagentTiers =
    supportsSubagentModels && subCap?.mode === "tiers" ? (subCap.tiers ?? []) : []
  const tiered = subagentTiers.length > 0
  const supportsInheritSwitch =
    supportsSubagentModels && Boolean(subCap?.supportsInheritSwitch)

  const gatewayChannels = useModelGatewayValue((s) => s.chatChannels(), targetNode)

  const [selectedChannelId, setSelectedChannelId] = React.useState<string>("")
  const [query, setQuery] = React.useState("")

  const agentName = runtime?.name || agentKind?.defaultName || runtimeId

  const channelRows = React.useMemo<VirtualChannelRow[]>(
    () =>
      buildAvailableModelChannelRows({
        t: _t,
        activePool,
        agentName,
        runtimeId,
        runtime,
        override,
        gatewayChannels,
        owned,
        ownList,
      }),
    [_t, activePool, agentName, gatewayChannels, override, ownList, owned, runtime, runtimeId]
  )

  React.useEffect(() => {
    if (channelRows.length === 0) {
      setSelectedChannelId("")
      return
    }
    if (!channelRows.some((r) => r.id === selectedChannelId)) {
      setSelectedChannelId(channelRows[0]!.id)
    }
  }, [channelRows, selectedChannelId])

  const activeChannel =
    channelRows.find((r) => r.id === selectedChannelId) ?? channelRows[0]

  const filteredModels = React.useMemo(() => {
    if (!activeChannel) return []
    const q = query.trim().toLowerCase()
    if (!q) return activeChannel.models
    return activeChannel.models.filter(
      (m) =>
        m.label.toLowerCase().includes(q) ||
        m.rawId.toLowerCase().includes(q) ||
        m.id.toLowerCase().includes(q)
    )
  }, [activeChannel, query])

  const effectiveIds = React.useMemo(() => {
    const out = new Set<string>()
    for (const row of channelRows) for (const id of row.checkedIds) out.add(id)
    return out
  }, [channelRows])

  const saveAllowed = (next: ReadonlySet<string>) => {
    onChange({
      allowedModelIds: Array.from(next),
      subagentModelIds: (record.subagentModelIds ?? []).filter((id) => next.has(id)),
      ...(record.subagentModelSlots
        ? { subagentModelSlots: Object.fromEntries(Object.entries(slots).filter(([, id]) => next.has(id))) }
        : {}),
    })
  }

  const toggleSingleModel = (modelId: string) => {
    const next = new Set(effectiveIds)
    if (next.has(modelId)) next.delete(modelId)
    else next.add(modelId)
    saveAllowed(next)
  }

  const setChannelAll = (check: boolean) => {
    if (!activeChannel) return
    const next = new Set(effectiveIds)
    for (const m of activeChannel.models) {
      if (check) next.add(m.id)
      else next.delete(m.id)
    }
    saveAllowed(next)
  }

  const toggleSubagent = (modelId: string) => {
    if (!effectiveIds.has(modelId)) return
    const next = new Set(subagentIds)
    if (next.has(modelId)) next.delete(modelId)
    else next.add(modelId)
    onChange({
      ...(owned ? {} : { allowedModelIds: Array.from(effectiveIds) }),
      subagentModelIds: Array.from(next).filter((id) => effectiveIds.has(id)),
    })
  }

  const tierOf = (modelId: string) => subagentTiers.find((t) => slots[t] === modelId)
  const setTier = (modelId: string, tier: string | undefined) => {
    if (!effectiveIds.has(modelId)) return
    const next: Record<string, string> = {}
    for (const [t, id] of Object.entries(slots)) {
      if (id !== modelId && t !== tier && effectiveIds.has(id)) next[t] = id
    }
    if (tier) next[tier] = modelId
    onChange({
      ...(owned ? {} : { allowedModelIds: Array.from(effectiveIds) }),
      subagentModelIds: Array.from(new Set(Object.values(next))),
      subagentModelSlots: next,
    })
  }
  const modelLabel = (modelId: string) => {
    for (const row of channelRows) {
      const m = row.models.find((x) => x.id === modelId)
      if (m) return m.label
    }
    return modelId
  }

  const handleOpenSettings = () => {
    onOpenChange(false)
    const remoteArg = targetNode !== "local" ? targetNode : undefined
    if (activePool === "official" || activePool === "direct") {
      const targetPage = runtime?.isDerivedProfile ? "acp" : `acp-${baseId || runtimeId}`
      ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, targetPage, remoteArg)
      return
    }
    ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, "model-gateway", remoteArg)
  }

  const totalCheckedCount = React.useMemo(() => {
    let total = 0
    for (const row of channelRows) {
      for (const m of row.models) {
        if (row.checkedIds.has(m.id)) total++
      }
    }
    return total
  }, [channelRows])

  const totalModelsCount = React.useMemo(
    () => channelRows.reduce((acc, r) => acc + r.models.length, 0),
    [channelRows]
  )

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        hideClose
        aria-describedby={undefined}
        onOpenAutoFocus={(event) => {
          const inp = (event.currentTarget as HTMLElement).querySelector<HTMLInputElement>("input")
          if (inp) {
            event.preventDefault()
            inp.focus()
          }
        }}
        onEscapeKeyDown={(event) => {
          const focused = document.activeElement
          if (focused instanceof HTMLInputElement && focused.value) {
            event.preventDefault()
          }
        }}
        className="h-[min(38rem,calc(100svh-4rem))] w-[min(58rem,calc(100vw-4rem))] max-w-none gap-0 overflow-hidden rounded-[var(--surface-window-radius)] p-0"
      >
        <div className="flex size-full min-h-0 min-w-0 flex-col bg-sidebar">
          <div className="flex min-h-0 flex-1 gap-1.5 px-2 pt-2">
            <VirtualChannelSidebar
              channelRows={channelRows}
              activeChannelId={activeChannel?.id}
              onSelectChannel={setSelectedChannelId}
              runtimeId={runtimeId}
              runtime={runtime}
            />

            <div className="flex min-w-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-background">
              <div className="flex h-11 shrink-0 items-center gap-1.5 border-b border-border px-2.5">
                <SearchField
                  value={query}
                  onChange={setQuery}
                  autoFocus
                  placeholder={_t("availableDialog.searchPlaceholder")}
                  className="flex-1"
                />
                <button
                  type="button"
                  disabled={!activeChannel || activeChannel.models.length === 0}
                  onClick={() => setChannelAll(true)}
                  className="vtl-press flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-body text-foreground/85 outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-35"
                >
                  <CheckCheckIcon className="size-4 text-muted-foreground" />
                  {_t("availableDialog.selectAll")}
                </button>
                <button
                  type="button"
                  disabled={!activeChannel || activeChannel.models.length === 0}
                  onClick={() => setChannelAll(false)}
                  className="vtl-press flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-body text-foreground/85 outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-35"
                >
                  {_t("availableDialog.clearAll")}
                </button>
              </div>

              <div className="flex h-8 shrink-0 items-center border-b border-border/60 px-4 text-label text-muted-foreground">
                <span className="min-w-0 flex-1">{_t("availableDialog.colName")}</span>
                <span className="w-56 shrink-0 px-2">{_t("availableDialog.colId")}</span>
                <span className="w-10 shrink-0 text-right">{_t("availableDialog.colEnabled")}</span>
                {supportsSubagentModels ? (
                  <span className={cn("shrink-0 text-right", tiered ? "w-24" : "w-14")}>
                    {_t("availableDialog.colSubagent")}
                  </span>
                ) : null}
              </div>

              <div
                role="listbox"
                aria-multiselectable
                aria-label={activeChannel?.name ?? _t("availableDialog.title")}
                className="min-h-0 flex-1 overflow-y-auto px-1.5 py-1"
              >
                {!activeChannel || filteredModels.length === 0 ? (
                  <EmptyState
                    compact
                    description={
                      query.trim()
                        ? _t("availableDialog.emptyNoMatch")
                        : _t("availableDialog.emptyModels")
                    }
                    className="h-full"
                  />
                ) : (
                  filteredModels.map((m) => {
                    const checked = activeChannel.checkedIds.has(m.id)
                    const forSubagent = checked && subagentIds.has(m.id)
                    return (
                      <div
                        key={m.id}
                        role="option"
                        aria-selected={checked}
                        tabIndex={0}
                        onClick={() => toggleSingleModel(m.id)}
                        onKeyDown={(event) => {
                          if (event.key === "Enter" || event.key === " ") {
                            event.preventDefault()
                            toggleSingleModel(m.id)
                          }
                        }}
                        className={cn(
                          "flex h-8 w-full cursor-default items-center rounded-lg px-2.5 text-left text-body select-none outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/40",
                          checked ? "hover:bg-muted/70" : "text-foreground/75 hover:bg-muted/50"
                        )}
                      >
                        <span className="flex min-w-0 flex-1 items-center gap-2 text-foreground">
                          <RecognizedModelIcon
                            modelId={m.rawId}
                            defaultModelIcon={defaultModelIcon}
                            className="size-3.5"
                          />
                          <span className="truncate">{m.label}</span>
                        </span>
                        <span className="w-56 shrink-0 truncate px-2 font-mono text-label text-muted-foreground">
                          {m.rawId}
                        </span>
                        <span className="flex w-10 shrink-0 justify-end">
                          <MenuCheckBox checked={checked} />
                        </span>
                        {supportsSubagentModels ? (
                          <SubagentModelCell
                            modelId={m.id}
                            modelLabelText={m.label}
                            checked={checked}
                            forSubagent={forSubagent}
                            tiered={tiered}
                            subagentTiers={subagentTiers}
                            slots={slots}
                            effectiveIds={effectiveIds}
                            resolveModelLabel={modelLabel}
                            tierOf={tierOf}
                            onSetTier={setTier}
                            onToggleSubagent={toggleSubagent}
                          />
                        ) : null}
                      </div>
                    )
                  })
                )}
              </div>
            </div>
          </div>

          <div className="flex h-14 shrink-0 items-center gap-2 px-3">
            <Button type="button" variant="outline" onClick={handleOpenSettings}>
              <SlidersHorizontalIcon />
              {_t("availableDialog.openChannelSettings")}
            </Button>
            <span className="px-2 text-body text-muted-foreground tabular-nums">
              {_t("availableDialog.selectedSummary", {
                checked: String(totalCheckedCount),
                total: String(totalModelsCount),
              })}
              {supportsSubagentModels
                ? ` · ${_t("availableDialog.subagentSummary", { count: String(Array.from(subagentIds).filter((id) => effectiveIds.has(id)).length) })}`
                : ""}
            </span>
            <span className="flex-1" />
            {supportsInheritSwitch ? (
              <label className="flex items-center gap-2 px-2 text-body text-foreground">
                {_t("availableDialog.subagentInherit")}
                <Switch
                  checked={!record.subagentInheritDisabled}
                  onCheckedChange={(on) =>
                    onChange({
                      ...(owned ? {} : { allowedModelIds: Array.from(effectiveIds) }),
                      subagentInheritDisabled: !on,
                    })
                  }
                />
              </label>
            ) : null}
            <Button type="button" className="w-20 shrink-0" onClick={() => onOpenChange(false)}>
              {_t("availableDialog.done")}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
