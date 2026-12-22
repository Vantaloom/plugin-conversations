// 对话流插件：主画布对话里的那条流——旧版 AgentConversationFlow 原样搬来，
// 自己把一轮的中间工作折成「工作了 Xs」组、把连续的工具调用折成一行。
//
// 它提供两条缝的默认实现：
//   · CONVERSATION_SEAMS.flow：整条流（拼装层经这条缝画它，ref 随 props 传过来）；
//   · CONVERSATION_SEAMS.row：流里的一行（按登记表 FLOW_ROWS 挑行；组里的子行也走这里）。
// 行由插件登记（规则见 extension-points.ts）：这里只登记结构性的几种（builtin-rows.tsx），
// 读取 / 计划 / 审批 / 来信 / 运行状态 / 视图各是一个 flow-rows-* 插件。

import "./styles/markdown.css"
import "./styles/rows.css"
import "./styles/rows-extra.css"
import "./styles/dot-matrix-loader.css"
import "./styles/artifacts.css"

import type { Context } from "@vantaloom/workbench-kernel"

import { TextQuoteIcon } from "lucide-react"

import { CONVERSATION_EVENTS, CONVERSATION_SEAMS } from "../modules/conversation/extension-points"

import { AgentConversationFlow } from "./agent-conversation-flow"
import { FlowRowDispatcher } from "./agent-conversation-flow/rows/dispatcher"
import { CORE_FLOW_ROWS } from "./builtin-rows"
import { FLOW_ROW_ACTIONS, FLOW_ROWS, type FlowRowActionEntry, type FlowRowEntry } from "../modules/conversation-flow/extension-points"
import { MESSAGES } from "./i18n"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.defineSeam(CONVERSATION_SEAMS.flow, AgentConversationFlow)
  ctx.ui.defineSeam(CONVERSATION_SEAMS.row, FlowRowDispatcher)
  // 结构性的几种行（领域行在 flow-rows-* 插件里）
  for (const row of CORE_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
  // 一行右键菜单的附加项，内置只有这一项（别的由各自的插件登记：fork、回退、检查调用、翻译……）
  const rowActions: FlowRowActionEntry[] = [
    {
      id: "quote-to-composer",
      order: 20,
      group: "quote",
      icon: TextQuoteIcon,
      label: () => t(NS, "ctx.quoteInMessage"),
      // 选了文字时行菜单里已经有「加到对话」（只引选中的部分）；这一项引整条。
      visible: ({ selection, event }) => !selection.trim() && Boolean(event.title?.trim()),
      run: ({ groupId, event }) => {
        const text = (event.title ?? "").trim()
        const quoted = text
          .split("\n")
          .map((line) => `> ${line}`)
          .join("\n")
        ctx.emit(CONVERSATION_EVENTS.insertIntoComposer, groupId, `${quoted}\n`)
      },
    },
  ]
  for (const action of rowActions) ctx.ui.contribute<FlowRowActionEntry>(FLOW_ROW_ACTIONS, action)
}
