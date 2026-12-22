// 对话流 自己登记的行：结构性、和具体 agent 无关的那几种——用户消息、回复（含压缩交接摘要）、
// 思考、系统提醒（一行式）、错误、两种组（工具组、「工作了」组）、一轮的产物卡片，以及兜底的通用一行。
// 读取 / 计划 / 审批 / 来信 / 运行状态 / 视图这些领域行各在自己的 flow-rows-* 插件里。

import { FLOW_ROW_ANY, type FlowRowEntry } from "../modules/conversation-flow/extension-points"
import { isEmptyAssistantPlaceholder } from "./agent-conversation-flow/helpers"
import { ArtifactCardsRow } from "./agent-conversation-flow/rows/artifact-cards"
import { RoundGroupLine, RoundStatusLine } from "./agent-conversation-flow/rows/groups"
import {
  ActionEventLine,
  ErrorEventLine,
  SystemNoteLine,
  ThoughtEventLine,
} from "./agent-conversation-flow/rows/misc-lines"
import {
  AssistantEventRow,
  CompactionHandoffLine,
  UserEventRow,
} from "./agent-conversation-flow/rows/user-assistant"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

const REPLY = ["assistant", "done"] as const

export const CORE_FLOW_ROWS: FlowRowEntry[] = [
  {
    id: "user",
    kinds: ["user"],
    render: ({ event, labels, deliverable, rollbackActions }) => (
      <UserEventRow event={event} labels={labels} deliverable={deliverable} rollbackActions={rollbackActions} />
    ),
  },
  // 回复：空的占位不画；后端让模型在压缩前写的交接摘要（meta = 压缩交接）折成一块默认收起的灰块。
  { id: "reply-empty", kinds: REPLY, order: 10, match: isEmptyAssistantPlaceholder, render: () => null },
  {
    id: "compaction-handoff",
    kinds: REPLY,
    order: 20,
    match: (event) => event.meta === t(NS, "handoff.short"),
    render: ({ event }) => <CompactionHandoffLine event={event} />,
  },
  {
    id: "reply",
    kinds: REPLY,
    order: 30,
    render: ({ event, labels, showActions, deliverable, onBranchAssistantMessage }) => (
      <AssistantEventRow
        event={event}
        labels={labels}
        showActions={showActions}
        deliverable={deliverable}
        onBranchAssistantMessage={onBranchAssistantMessage}
      />
    ),
  },
  {
    id: "roundgroup",
    kinds: ["roundgroup"],
    render: (props) => (
      <RoundGroupLine
        event={props.event}
        labels={props.labels}
        deliverable={props.deliverable}
        onOpenFile={props.onOpenFile}
        onBranchAssistantMessage={props.onBranchAssistantMessage}
        onRetry={props.onRetry}
        onContinue={props.onContinue}
      />
    ),
  },
  { id: "roundstatus", kinds: ["roundstatus"], render: ({ event }) => <RoundStatusLine event={event} /> },
  // 一轮交付的产物（对话流自己插在这一轮最后一行下面的，见 artifact-rows.ts）。
  {
    id: "artifacts",
    kinds: ["artifacts"],
    fold: "anchor",
    render: ({ event, deliverable }) => <ArtifactCardsRow event={event} deliverable={deliverable} />,
  },
  { id: "thought", kinds: ["thought"], render: ({ event, labels }) => <ThoughtEventLine event={event} labels={labels} /> },
  // 系统提醒的一行式（危险反思、来信、带收件条目的卡片由别的插件用更小的 order 先接走）。
  { id: "system-note", kinds: ["system-note"], order: 100, render: ({ event }) => <SystemNoteLine event={event} /> },
  { id: "error", kinds: ["error"], fold: "anchor", render: ({ event, onRetry }) => <ErrorEventLine event={event} onRetry={onRetry} /> },
  // 兜底：谁都不认的事件画成通用的一行（标题 + 动作）。
  { id: "generic", kinds: [FLOW_ROW_ANY], order: 1000, render: ({ event }) => <ActionEventLine event={event} /> },
]
