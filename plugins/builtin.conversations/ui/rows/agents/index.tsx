// 对话行 · 多代理与来信：别的会话发来的信（「来自 某某 的消息」+ 对方头像定位点）、带收件条目的系统消息卡片
// （同伴消息 / 回报 / 聊天室）、跨会话调度工具与旧的同伴编排调用、继承上下文的分隔线。子代理那一行归 builtin.subagents。

import { UsersIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { FLOW_ROWS, type FlowRowEntry } from "../../modules/conversation-flow/extension-points"

import { ContextInheritedRow } from "./agent-rows"
import { OrchestrationEventLine, SystemInboxCard } from "./inbox-rows"
import { MailRow } from "./mail-line"
import { PeerOrchestrationLine } from "./peer-orchestration-line"
import { SessionNoticeLine } from "./session-notice-line"
import { peerOrchestrationOf } from "./peer-orchestration-model"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const AGENT_FLOW_ROWS: FlowRowEntry[] = [
  { id: "mail", kinds: ["system-note"], order: 20, match: (e) => e.noteKind === "mail", render: ({ event }) => <MailRow event={event} /> },
  // 回音通知（core.orchestration 的 session-notice）：拆掉给智能体的信封，点开只看对方最后的回复。
  {
    id: "session-notice",
    kinds: ["system-note"],
    order: 25,
    match: (e) => e.source === "session-notice",
    render: ({ event }) => <SessionNoticeLine event={event} />,
  },
  {
    id: "inbox-card",
    kinds: ["system-note"],
    order: 30,
    match: (e) => Boolean(e.noteEntries && e.noteEntries.length > 0),
    render: ({ event }) => <SystemInboxCard event={event} />,
  },
  // 跨会话调度工具（core.orchestration）：发信 / 等回音 / 看记录 / 列会话 / 查自己的 id。
  {
    id: "peer-orchestration",
    kinds: ["agent"],
    order: 10,
    match: (e) => peerOrchestrationOf(e) !== null,
    render: ({ event }) => <PeerOrchestrationLine event={event} />,
  },
  { id: "orchestration", kinds: ["agent"], order: 50, render: ({ event }) => <OrchestrationEventLine event={event} /> },
  { id: "context-inherited", kinds: ["context-inherited"], render: ({ event }) => <ContextInheritedRow event={event} /> },
]

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  for (const row of AGENT_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
}
