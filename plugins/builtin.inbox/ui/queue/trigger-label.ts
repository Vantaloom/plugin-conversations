// 条件的一句话描述与倒计时（显示在待发送消息下面）。

import type { SendTrigger } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

export function triggerLabel(trigger: SendTrigger | undefined): string {
  if (!trigger) return t(NS, "scheduled.none")
  if (trigger.kind === "output_match") return t(NS, "trigger.outputMatch", { pattern: trigger.pattern ?? "" })
  const minutes = Math.round((trigger.delayMs ?? 0) / 60_000)
  switch (trigger.anchor) {
    case "agent_done":
      return minutes > 0 ? t(NS, "trigger.agentDoneDelay", { minutes }) : t(NS, "trigger.agentDone")
    case "last_sent":
      return t(NS, "trigger.afterLastSent", { minutes })
    default:
      return minutes === 60 ? t(NS, "trigger.inHour") : t(NS, "trigger.inMinutes", { minutes })
  }
}

/** 到点时刻（参照时刻还没确定时没有）。 */
export function triggerFiresAt(trigger: SendTrigger | undefined): number | undefined {
  if (!trigger || trigger.kind !== "delay" || !trigger.armedAt) return undefined
  return trigger.armedAt + (trigger.delayMs ?? 0)
}

/** 「4:05」「1:02:03」。 */
export function formatRemaining(ms: number): string {
  const total = Math.max(0, Math.ceil(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, "0")
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`
}
