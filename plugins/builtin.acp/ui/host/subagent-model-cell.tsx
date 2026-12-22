import * as React from "react"
import { WaypointsIcon } from "lucide-react"

import { DialogTitle } from "@vantaloom/ui/components/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"

import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { Menu, MENU_CONTENT_CLASS, MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"

import { type AgentRuntime, RuntimeBrandIcon } from "../modules/acp/api"
import { NS } from "./i18n"

export interface VirtualChannelRow {
  id: string
  name: string
  kind: "official" | "direct" | "gateway"
  models: ReadonlyArray<{ id: string; label: string; rawId: string }>
  checkedIds: ReadonlySet<string>
}

export function VirtualChannelSidebar({
  channelRows,
  activeChannelId,
  onSelectChannel,
  runtimeId,
  runtime,
}: {
  channelRows: readonly VirtualChannelRow[]
  activeChannelId: string | undefined
  onSelectChannel: (id: string) => void
  runtimeId: string
  runtime?: AgentRuntime
}) {
  const _t = useT(NS)
  return (
    <div className="flex w-52 shrink-0 flex-col">
      <div className="flex h-10 shrink-0 items-center px-2">
        <DialogTitle className="truncate text-body font-semibold">
          {_t("availableDialog.title")}
        </DialogTitle>
      </div>
      <nav
        aria-label={_t("availableDialog.channelsAria")}
        className="vtl-scrollbar-hidden flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto"
      >
        {channelRows.map((row) => {
          const active = activeChannelId === row.id
          const checkedInRow = row.models.filter((m) => row.checkedIds.has(m.id)).length
          return (
            <button
              key={row.id}
              type="button"
              aria-current={active ? "page" : undefined}
              onClick={() => onSelectChannel(row.id)}
              className={cn(
                "flex h-8 w-full shrink-0 items-center gap-2.5 rounded-lg px-2.5 text-left text-body outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/40",
                active
                  ? "bg-muted font-medium text-foreground"
                  : "text-foreground/80 hover:bg-foreground/[0.06] hover:text-foreground"
              )}
            >
              {row.kind === "official" || row.kind === "direct" ? (
                <RuntimeBrandIcon
                  runtimeId={runtimeId}
                  baseRuntimeId={runtime?.baseRuntimeId}
                  iconKey={runtime?.iconKey}
                  customIconUrl={runtime?.customIconUrl}
                  className="size-4 shrink-0"
                />
              ) : (
                <WaypointsIcon className="size-4 shrink-0 text-muted-foreground" />
              )}
              <span className="min-w-0 flex-1 truncate">{row.name}</span>
              <span className="shrink-0 text-label text-muted-foreground tabular-nums">
                {checkedInRow}/{row.models.length}
              </span>
            </button>
          )
        })}
      </nav>
    </div>
  )
}

export function SubagentModelCell({
  modelId,
  modelLabelText,
  checked,
  forSubagent,
  tiered,
  subagentTiers,
  slots,
  effectiveIds,
  resolveModelLabel,
  tierOf,
  onSetTier,
  onToggleSubagent,
}: {
  modelId: string
  modelLabelText: string
  checked: boolean
  forSubagent: boolean
  tiered: boolean
  subagentTiers: readonly string[]
  slots: Readonly<Record<string, string>>
  effectiveIds: ReadonlySet<string>
  resolveModelLabel: (id: string) => string
  tierOf: (id: string) => string | undefined
  onSetTier: (id: string, tier: string | undefined) => void
  onToggleSubagent: (id: string) => void
}) {
  const _t = useT(NS)

  if (tiered) {
    const activeTier = checked ? tierOf(modelId) : undefined
    return (
      <span
        className="flex w-24 shrink-0 justify-end"
        onClick={(event) => event.stopPropagation()}
      >
        <DropdownMenu>
          <DropdownMenuTrigger asChild disabled={!checked}>
            <button
              type="button"
              aria-label={_t("availableDialog.tierPick", { model: modelLabelText })}
              className="vtl-press flex h-6 items-center rounded-md px-2 text-label text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 disabled:pointer-events-none disabled:opacity-35 aria-expanded:bg-muted"
            >
              {activeTier
                ? _t(`availableDialog.tier.${activeTier}`)
                : _t("availableDialog.tierNone")}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
            <Menu.ChoiceItem
              label={_t("availableDialog.tierNone")}
              selected={!tierOf(modelId)}
              closeOnSelect
              onSelect={() => onSetTier(modelId, undefined)}
            />
            {subagentTiers.map((t) => {
              const holder = slots[t]
              return (
                <Menu.ChoiceItem
                  key={t}
                  label={_t(`availableDialog.tier.${t}`)}
                  value={
                    holder && holder !== modelId && effectiveIds.has(holder)
                      ? resolveModelLabel(holder)
                      : undefined
                  }
                  selected={holder === modelId}
                  closeOnSelect
                  onSelect={() => onSetTier(modelId, t)}
                />
              )
            })}
          </DropdownMenuContent>
        </DropdownMenu>
      </span>
    )
  }

  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={forSubagent}
      aria-label={_t("availableDialog.subagentToggle", { model: modelLabelText })}
      disabled={!checked}
      onClick={(event) => {
        event.stopPropagation()
        onToggleSubagent(modelId)
      }}
      className="flex w-14 shrink-0 justify-end disabled:opacity-35"
    >
      <MenuCheckBox checked={forSubagent} />
    </button>
  )
}
