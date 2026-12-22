// 对话行 · 运行状态：Vantaloom 自家 agent 运行时的几种状态行——压缩上下文、额度等待、跑到上限停下、技能 / 记忆调用。
// 以后自家 agent 运行时也是一个插件（和 ACP 接进来的外部 agent 平权），这些行跟着它走。

import { GaugeIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { FLOW_ROWS, type FlowRowEntry } from "../../modules/conversation-flow/extension-points"

import { CompressionRow, LimitRow, QuotaWaitRow } from "./runtime-rows"
import { SkillMemoryEventLine } from "./skill-memory"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const RUNTIME_FLOW_ROWS: FlowRowEntry[] = [
  { id: "compression", kinds: ["compression"], render: ({ event }) => <CompressionRow event={event} /> },
  { id: "quota-wait", kinds: ["quota-wait"], render: ({ event }) => <QuotaWaitRow event={event} /> },
  { id: "limit", kinds: ["limit"], render: ({ event, onContinue }) => <LimitRow event={event} onContinue={onContinue} /> },
  { id: "skill-memory", kinds: ["skill", "memory"], render: ({ event }) => <SkillMemoryEventLine event={event} /> },
]

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  for (const row of RUNTIME_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
}
