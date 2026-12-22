// 子代理（builtin.subagents）：和后台命令一样处理——
//   · 对话流里一次子代理调用只占一行「分发子代理 <名称>」，不下拉，点了开右侧轨迹（FLOW_ROWS）；
//   · 轨迹里这一次的任务、提示词、结果；已结束的子代理有「在新标签页只读查看」（TRACE_KINDS）；
//   · 输入框上方芯片条里的「子代理」芯片 + 停靠卡片，只列进行中的，点一行进入它的子会话（插槽 composerContextBar /
//     composerDock）。子会话在侧栏父会话下面的树里（parentConversationId），进去就是普通会话：Vantaloom 的子代理能
//     操作、能发消息；外部智能体进程内部的子代理是只读转写（会话 readOnly，不显示输入框）。

import { BotIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { TRACE_EVENTS, TRACE_KINDS, type TraceKindEntry } from "../../../builtin.companion-trace/ui/modules/companion-trace/extension-points"
import { CONVERSATION_SLOTS, type ComposerSlotContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { FLOW_ROWS, type FlowRowEntry } from "../../../builtin.conversations/ui/modules/conversation-flow/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { SubagentChip } from "./subagent-chip"
import { SubagentLine } from "./subagent-line"
import { SubagentPanel } from "./subagent-panel"
import { SubagentPanelStore } from "./subagent-panel-store"
import { SUBAGENT_TRACE_KIND } from "./subagent-trace"

export const inject = ["ui", "shell", "tabs"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.acp"))
  const store = new SubagentPanelStore()
  ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, {
    id: "subagent",
    kinds: ["subagent"],
    render: ({ event }) => <SubagentLine event={event} />,
  })
  ctx.ui.contribute<TraceKindEntry>(TRACE_KINDS, SUBAGENT_TRACE_KIND)
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerContextBar, {
    id: "subagents",
    order: 35,
    render: (c) => <SubagentChip store={store} context={c} />,
  })
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerDock, {
    id: "subagents",
    order: 15,
    render: ({ conversation }) => (
      <SubagentPanel
        store={store}
        conversationId={conversation.id}
        onEnter={(child) => ctx.shell.navigate(`/conversations/${child.id}`)}
        onTrace={(event) => ctx.emit(TRACE_EVENTS.reveal, conversation.id, event.id)}
      />
    ),
  })
}
