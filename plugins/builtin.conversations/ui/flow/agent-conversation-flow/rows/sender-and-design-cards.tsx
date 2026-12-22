import { PaletteIcon, RadioIcon } from "lucide-react"

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@vantaloom/ui/components/popover"
import { cn } from "@vantaloom/ui/lib/utils"
import type { AgentConversationFlowEvent } from "../types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"

import { NS } from "../../i18n"

export function fmtSenderTime(atMs: number): string {
  const at = new Date(atMs)
  const now = new Date()
  const pad = (n: number) => (n < 10 ? `0${n}` : `${n}`)
  const hm = `${pad(at.getHours())}:${pad(at.getMinutes())}`
  const sameDay =
    at.getFullYear() === now.getFullYear() &&
    at.getMonth() === now.getMonth() &&
    at.getDate() === now.getDate()
  return sameDay ? hm : `${at.getMonth() + 1}/${at.getDate()} ${hm}`
}

function DesignChangeSwatch({ prop, value }: { prop: string; value: string }) {
  if (!prop.includes("color")) {
    return null
  }
  return (
    <span
      aria-hidden
      className="inline-block size-2.5 shrink-0 rounded-sm border border-border/70"
      style={{ backgroundColor: value }}
    />
  )
}

export function DesignChangeCard({
  changes,
}: {
  changes: NonNullable<AgentConversationFlowEvent["designChanges"]>
}) {
  const _t = useT(NS)
  const propCount = changes.reduce(
    (sum, change) => sum + change.props.length,
    0
  )

  return (
    <div className="w-full max-w-md rounded-xl border border-border/70 bg-card/70 px-3 py-2.5 text-left">
      <div className="mb-1.5 flex items-center gap-1.5 text-xs font-medium">
        <PaletteIcon className="size-3.5 text-sky-teal" />
        <span>{_t("design.changes")}</span>
        <span className="text-muted-foreground">
          {changes.length} {_t("design.elementsSuffix")} {propCount}{" "}
          {_t("design.itemsUnit")}
        </span>
      </div>
      <div className="space-y-2">
        {changes.map((change, index) => (
          <div key={index} className="min-w-0">
            <div className="flex min-w-0 items-baseline gap-1.5">
              <span className="truncate font-mono text-xs font-medium">
                {change.elementLabel || change.selector}
              </span>
              {change.text ? (
                <span className="truncate text-caption text-muted-foreground">
                  {change.text}
                </span>
              ) : null}
            </div>
            <div className="mt-0.5 space-y-0.5 pl-2">
              {change.props.map((prop, propIndex) => (
                <div
                  key={propIndex}
                  className="flex min-w-0 items-center gap-1 text-caption text-muted-foreground"
                >
                  <span className="shrink-0">{prop.prop}:</span>
                  {prop.from ? (
                    <>
                      <DesignChangeSwatch prop={prop.prop} value={prop.from} />
                      <span className="truncate line-through opacity-60">
                        {prop.from}
                      </span>
                    </>
                  ) : null}
                  <span className="shrink-0">→</span>
                  <DesignChangeSwatch prop={prop.prop} value={prop.to} />
                  <span className="truncate text-foreground">{prop.to}</span>
                </div>
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

export function ExternalSenderBadge({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const external = event.external
  if (external) {
    const who =
      external.userName?.trim() ||
      external.userId?.trim() ||
      _t("sender.external")
    const channel =
      external.channelLabel?.trim() ||
      external.channel?.trim() ||
      _t("sender.externalChannel")
    return (
      <Hint
        label={_t("sender.deliveredByPlugin", {
          pluginId: external.pluginId,
          binding: external.bindingKey
            ? _t("sender.bindingSuffix", { key: external.bindingKey })
            : "",
        })}
        side="top"
      >
        <span className="mb-1 flex max-w-[80%] items-center gap-1 rounded-md bg-vivid-violet/10 px-1.5 py-px text-caption text-vivid-violet">
          <RadioIcon className="size-3 shrink-0" />
          <span className="min-w-0 truncate">
            {channel} · {who}
          </span>
        </span>
      </Hint>
    )
  }
  if (event.senderUnattributed) {
    return (
      <Hint label={_t("sender.collabNoAccount")} side="top">
        <span className="mb-1 rounded-md bg-muted/60 px-1.5 py-px text-caption text-muted-foreground">
          {_t("sender.unsigned")}
        </span>
      </Hint>
    )
  }
  return null
}

export function SenderCard({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const [open, setOpen] = useRowOpen(`${event.id}:sender`)

  const userId = event.senderUserId?.trim()
  const name = event.senderName?.trim()
  if (!userId || !name) {
    return null
  }

  const color = event.senderColor?.trim() || undefined
  const initial = name.slice(0, 1).toUpperCase()
  const sentAt =
    typeof event.senderAtMs === "number"
      ? event.senderAtMs
      : typeof event.createdAt === "number"
        ? event.createdAt
        : undefined
  const avatarStyle = color
    ? { backgroundColor: color, color: "#fff" }
    : undefined

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Hint
        label={sentAt ? `${name} · ${fmtSenderTime(sentAt)}` : name}
        side="top"
        disabled={open}
      >
        <PopoverTrigger asChild>
          <button
            type="button"
            aria-label={_t("sender.label", { name })}
            className="flex h-6 min-w-0 max-w-40 items-center gap-1.5 rounded-lg px-1 text-caption text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
          >
            <span
              aria-hidden
              style={avatarStyle}
              className={cn(
                "grid size-4 shrink-0 place-items-center rounded-full text-[9px] font-medium",
                !color && "bg-muted-foreground/20 text-foreground/70"
              )}
            >
              {initial}
            </span>
            <span className="min-w-0 truncate">{name}</span>
          </button>
        </PopoverTrigger>
      </Hint>
      <PopoverContent align="end" sideOffset={6} className="w-56 p-3">
        <div className="flex items-center gap-2.5">
          <span
            aria-hidden
            style={avatarStyle}
            className={cn(
              "grid size-8 shrink-0 place-items-center rounded-full text-xs font-medium",
              !color && "bg-muted-foreground/20 text-foreground/70"
            )}
          >
            {initial}
          </span>
          <div className="min-w-0">
            <p className="truncate text-body font-medium text-foreground">
              {name}
            </p>
            {sentAt ? (
              <p className="truncate text-caption text-muted-foreground">
                {fmtSenderTime(sentAt)}
              </p>
            ) : null}
          </div>
        </div>
      </PopoverContent>
    </Popover>
  )
}
