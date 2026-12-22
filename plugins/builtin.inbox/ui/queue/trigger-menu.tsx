// 条件发送消息的菜单：点消息下面那行条件打开。没选条件之前它一直待着不发；选了就由宿主按条件发出去。
// 规范同 shared/menu.tsx：左图标、右状态（当前条件打勾），一项一行，不放副标题。

import * as React from "react"
import {
  BotIcon,
  ClockIcon,
  EraserIcon,
  MessageSquareTextIcon,
  SendIcon,
  TextSearchIcon,
  Trash2Icon,
} from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import type { SendTrigger } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { Menu, MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

const MINUTES = [1, 5, 10, 30, 60] as const

function sameDelay(trigger: SendTrigger | undefined, anchor: SendTrigger["anchor"], minutes: number): boolean {
  return trigger?.kind === "delay" && trigger.anchor === anchor && Math.round((trigger.delayMs ?? 0) / 60_000) === minutes
}

export function TriggerMenu({
  trigger,
  lastSentAt,
  children,
  onPick,
  onAskPattern,
  onSendNow,
  onRetract,
}: {
  trigger: SendTrigger | undefined
  /** 上一条发出去的用户消息的时刻（「上一条消息发出后」的参照）。 */
  lastSentAt: number | undefined
  children: React.ReactNode
  onPick: (trigger: SendTrigger | undefined) => void
  onAskPattern: () => void
  onSendNow: () => void
  onRetract: () => void
}) {
  const _t = useT(NS)
  const minuteLabel = (m: number) => (m === 60 ? _t("menu.hour") : _t("menu.minutes", { minutes: m }))
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{children}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        <DropdownMenuItem onSelect={onSendNow}>
          <SendIcon />
          <span className="flex-1">{_t("menu.sendNow")}</span>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuSub>
          <Menu.SubTrigger icon={ClockIcon} label={_t("menu.delay")} />
          <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
            {MINUTES.map((m) => (
              <Menu.ChoiceItem
                key={m}
                label={minuteLabel(m)}
                selected={sameDelay(trigger, "set", m)}
                closeOnSelect
                onSelect={() => onPick({ kind: "delay", anchor: "set", delayMs: m * 60_000, armedAt: Date.now() })}
              />
            ))}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
        <DropdownMenuSub>
          <Menu.SubTrigger icon={MessageSquareTextIcon} label={_t("menu.afterLastSent")} disabled={!lastSentAt} />
          <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
            {MINUTES.map((m) => (
              <Menu.ChoiceItem
                key={m}
                label={minuteLabel(m)}
                selected={sameDelay(trigger, "last_sent", m)}
                closeOnSelect
                onSelect={() => onPick({ kind: "delay", anchor: "last_sent", delayMs: m * 60_000, armedAt: lastSentAt })}
              />
            ))}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
        <DropdownMenuSub>
          <Menu.SubTrigger icon={BotIcon} label={_t("menu.agentDone")} />
          <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
            <Menu.ChoiceItem
              label={_t("menu.whenDone")}
              selected={sameDelay(trigger, "agent_done", 0)}
              closeOnSelect
              onSelect={() => onPick({ kind: "delay", anchor: "agent_done", delayMs: 0 })}
            />
            {MINUTES.map((m) => (
              <Menu.ChoiceItem
                key={m}
                label={minuteLabel(m)}
                selected={sameDelay(trigger, "agent_done", m)}
                closeOnSelect
                onSelect={() => onPick({ kind: "delay", anchor: "agent_done", delayMs: m * 60_000 })}
              />
            ))}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
        <Menu.ChoiceItem
          icon={TextSearchIcon}
          label={_t("menu.outputMatch")}
          selected={trigger?.kind === "output_match"}
          closeOnSelect
          onSelect={onAskPattern}
        />
        {trigger ? (
          <DropdownMenuItem onSelect={() => onPick(undefined)}>
            <EraserIcon />
            <span className="flex-1">{_t("menu.clear")}</span>
          </DropdownMenuItem>
        ) : null}
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onSelect={onRetract}>
          <Trash2Icon />
          <span className="flex-1">{_t("menu.retract")}</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
