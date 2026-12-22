// 对话行 · 计划与任务：计划的工具调用（建计划、列步骤、压缩计划）、停下来问用户的计划问题 / 审批、用户那一侧的
// 回答与决定、任务看板的变动。

import "./plan.css"

import { ClipboardListIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { FLOW_ROWS, FLOW_SLOTS, type FlowRowEntry, type RoundHeadContext } from "../../modules/conversation-flow/extension-points"

import { PlanEventLine, PlanResultLine, TaskEventLine } from "./plan-rows"
import { PlanStepsLine } from "./plan-steps-line"
import { RoundPlanCard, RoundPlanChip } from "./round-plan"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const PLAN_FLOW_ROWS: FlowRowEntry[] = [
  // 用户那一侧的结果（回答了问题 / 批了计划）不是工具调用：一行式状态标记。
  { id: "plan-result", kinds: ["plan-answer", "plan-decision"], render: ({ event }) => <PlanResultLine event={event} /> },
  // 任务看板的变动：一行「任务 x/y · 正在做的那条」；有插件登记了任务清单查看器（PLAN_VIEWERS）时点了打开它。
  { id: "task", kinds: ["task"], render: ({ event }) => <TaskEventLine event={event} /> },
  // 计划这一族的调用（建计划、改计划、进出计划模式、压缩计划）：一行「计划 · 正在做的那一步 ◯ 步骤 x/y」，
  // 没有下拉，点了打开轨迹并选中它（完整步骤在轨迹底栏的任务清单里）。提问另算（下面的 plan 条目）。
  {
    id: "plan-steps",
    kinds: ["plan", "plan-task", "plan-approval", "plan-compact"],
    order: -10,
    render: ({ event }) => <PlanStepsLine event={event} />,
  },
  {
    id: "plan",
    kinds: ["plan-question"],
    render: ({ event }) => <PlanEventLine event={event} />,
  },
]

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  for (const row of PLAN_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
  ctx.ui.contributeSlot<RoundHeadContext>(FLOW_SLOTS.roundHeadInline, {
    id: "plan",
    order: 10,
    render: (c) => <RoundPlanChip {...c} />,
  })
  ctx.ui.contributeSlot<RoundHeadContext>(FLOW_SLOTS.roundHeadBelow, {
    id: "plan",
    order: 10,
    render: (c) => <RoundPlanCard {...c} />,
  })
}
