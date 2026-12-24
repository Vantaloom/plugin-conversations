// 任务模式（builtin.task-mode，与同名后端插件成对，L82）：
//   · 侧边「计划」标签页（id: "task-mode-plan", launcher: true），在空标签页下方与「终端」「改动」「浏览器」并列；
//   · 画布计划卡片（kind: "plugin:task-mode-plan", fold: "anchor"），样式复用产物卡片，点击打开侧边计划页；
//   · 轮末分叉反思自动续跑分隔行（kind: "system-note", source: "task-mode-continue"），与压缩上下文同款样式并带理由气泡；
//   · 输入框「/goal」斜杠命令（仅在非官方订阅档且非自带原生 goal 的直连档出现；插件停用即撤下，落盘数据保留）。

import * as React from "react"
import { ClipboardListIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { CONVERSATION_LISTS, type ComposerCommandSource } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { FLOW_ROWS, type FlowRowEntry } from "../../builtin.conversations/ui/modules/conversation-flow/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { taskModeCommandSource } from "./command-source"
import { TaskModeContinueDividerRow, TaskModePlanCardRow } from "./flow-rows"
import { MESSAGES, NS } from "./i18n"
import {
  isTaskModeContinueNote,
  TASK_MODE_PLAN_EVENT_KIND,
  TASK_MODE_PLAN_TAB_KIND,
} from "./model"
import { PlanTabView } from "./plan-tab-view"
import { TaskModeStore } from "./store"

const PLUGIN_ID = "builtin.task-mode"

export const inject = ["ui", "tabs", "backend", "conversations", "agentRuntimes"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES))
  const store = new TaskModeStore(ctx)
  ctx.effect(() => store.start(), "task-mode.topic")

  ctx.tabs.registerKind({
    id: TASK_MODE_PLAN_TAB_KIND,
    persistParams: [],
    title: () => t(NS, "tab.title"),
    keywords: t(NS, "tab.keywords"),
    description: () => t(NS, "tab.desc"),
    order: 35,
    icon: <ClipboardListIcon />,
    launcher: true,
    singleton: true,
    titleOf: () => t(NS, "tab.title"),
    render: (props) => <PlanTabView {...props} store={store} />,
  })

  const rows: FlowRowEntry[] = [
    {
      id: "task-mode-plan-card",
      kinds: [TASK_MODE_PLAN_EVENT_KIND],
      fold: "anchor",
      render: ({ event }) => <TaskModePlanCardRow event={event} store={store} />,
    },
    {
      id: "task-mode-continue",
      kinds: ["system-note"],
      order: 20,
      match: isTaskModeContinueNote,
      render: ({ event }) => <TaskModeContinueDividerRow event={event} />,
    },
  ]
  for (const row of rows) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)

  ctx.ui.contribute<ComposerCommandSource>(
    CONVERSATION_LISTS.commandSources,
    taskModeCommandSource(ctx)
  )
}
