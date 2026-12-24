// 后台命令：智能体经 vantaloom_exec 起的、以及它用自己的工具起的（Claude Code 的后台 Bash /
// Monitor、Codex 的后台终端、Antigravity 转到后台的命令）后台命令（开发服务器、watch……）跨轮常驻，
// 在输入框上方统一显示与管理——芯片条里一个「后台命令」芯片（有才出现，带跑着的个数），点开是停靠面板：
// 一行一个命令（目的 / 命令、时长、状态），可以结束、点开在右侧标签页看实时输出。后端是 builtin.terminal-sessions 的
// AgentProcessService 与 builtin.acp-host 的 ListAgentTasks / ReadAgentTaskOutput / StopAgentTask。

import { SquareTerminalIcon } from "lucide-react"
import type { Context, TabRenderProps } from "@vantaloom/workbench-kernel"

import { CONVERSATION_SLOTS, type ComposerSlotContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { AgentProcessChip } from "./agent-process-chip"
import { AgentProcessClient } from "./agent-process-client"
import { AgentProcessPanel } from "./agent-process-panel"
import { AgentProcessStore } from "./agent-process-store"
import { AgentTaskClient } from "./agent-task-client"
import {
  AgentProcessTabView,
  agentProcessTabKey,
  agentProcessTabParams,
  type AgentProcessTabParams,
} from "./agent-process-tab"
import { MESSAGES, NS } from "./i18n"

export const inject = ["ui", "backend", "tabs"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES))
  const client = new AgentProcessClient(ctx)
  const taskClient = new AgentTaskClient(ctx)
  const store = new AgentProcessStore()
  ctx.tabs.registerKind({
    id: "agent-process",
    persistParams: ["shellId", "taskId", "nodeId", "conversationId"],
    title: () => t(NS, "tab.kind"),
    icon: <SquareTerminalIcon />,
    launcher: false,
    singleton: false,
    titleOf: (tab) => agentProcessTabParams(tab)?.title ?? t(NS, "tab.kind"),
    render: (props: TabRenderProps) => <AgentProcessTabView {...props} client={client} taskClient={taskClient} />,
  })
  const openTab = (groupId: string, params: AgentProcessTabParams) => {
    ctx.tabs.setPaneOpen(true)
    const tabId = ctx.tabs.open(groupId, "agent-process", { key: agentProcessTabKey(params), params: { ...params } })
    if (tabId) ctx.tabs.update(groupId, tabId, { params: { ...params } })
  }
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerContextBar, {
    id: "agent-processes",
    order: 30,
    render: (c) => <AgentProcessChip client={client} taskClient={taskClient} store={store} context={c} />,
  })
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerDock, {
    id: "agent-processes",
    order: 10,
    render: ({ conversation, groupId }) => (
      <AgentProcessPanel
        client={client}
        taskClient={taskClient}
        store={store}
        conversationId={conversation.id}
        nodeId={conversation.machine || "local"}
        onOpen={(process) =>
          openTab(groupId, {
            shellId: process.shellId,
            conversationId: conversation.id,
            nodeId: conversation.machine || "local",
            title: process.purpose || process.command,
          })
        }
        onOpenTask={(task) =>
          openTab(groupId, {
            taskId: task.taskId,
            conversationId: conversation.id,
            nodeId: conversation.machine || "local",
            title: task.purpose || task.command,
          })
        }
      />
    ),
  })
}
