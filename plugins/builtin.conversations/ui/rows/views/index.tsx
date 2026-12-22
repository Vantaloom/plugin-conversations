// 对话行 · 视图与卡片：交互视图（模型写的小网页，跑在沙箱里）、汇报卡（present_report 的 HTML）。这两种不认 kind、
// 认事件的内容（kinds 写 FLOW_ROW_ANY），在所有按 kind 登记的行之后才试。

import { LayoutDashboardIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { isReportCardEventKind, ReportCardEventRow, reportCardContentOf } from "./report-card/report-card"

import { FLOW_ROW_ANY, FLOW_ROWS, type FlowRowEntry } from "../../modules/conversation-flow/extension-points"

import { interactiveSourceOf, InteractiveViewRow, isInteractiveViewEvent } from "./interactive-view"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const VIEW_FLOW_ROWS: FlowRowEntry[] = [
  // 交互视图：kind:"view" 且内容以 @interactive 开头（docs/interactive-view-spec.md）。
  {
    id: "interactive-view",
    kinds: [FLOW_ROW_ANY],
    order: 10,
    match: isInteractiveViewEvent,
    render: ({ event }) => <InteractiveViewRow event={event} source={interactiveSourceOf(event)} />,
  },
  // 汇报卡：kind:"report"（原生 present_report）与历史 sys-report 插件卡都走原生渲染器；payload 解不出 html 时落回兜底。
  {
    id: "report-card",
    kinds: [FLOW_ROW_ANY],
    order: 20,
    match: (e) => isReportCardEventKind(e.kind) && Boolean(reportCardContentOf(e)),
    render: ({ event }) => <ReportCardEventRow event={event} />,
  },
]

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  for (const row of VIEW_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
}
