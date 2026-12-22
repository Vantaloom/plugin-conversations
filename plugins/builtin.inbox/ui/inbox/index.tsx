// 收件箱（builtin.inbox）：一切需要用户决策的事。入口在左内侧栏「会话」标题右边（Devin 的 Sessions 旁那个收件箱图标），
// 点开是贴在一级内侧栏右边浮出的二级面板（全部 / 未读，每条：会话标题 + 一行摘要 + 状态，悬停出「标为已读 / 静音」），
// 点一条跳到能处理它的会话。通知的来源可扩展（INBOX_LISTS.sources），已读 / 静音存后端界面状态（跟着用户走）。

import { InboxIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { SHELL_SLOTS } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { CONVERSATION_LIST_SLOTS } from "../../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { InboxHost } from "./inbox-host"
import { InboxState } from "./inbox-state"
import { InboxTrigger } from "./inbox-trigger"
import { INBOX_UI_STATE } from "./ui-state"

export const inject = ["ui", "shell", "conversations", "uiState"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.inbox"))
  const state = new InboxState(ctx.uiState.use(INBOX_UI_STATE))
  ctx.effect(() => () => state.dispose(), "inbox.persisted")
  ctx.effect(() => () => state.setOpen(false), "inbox.close-on-dispose")
  ctx.ui.contributeSlot(CONVERSATION_LIST_SLOTS.conversationsHeaderTitle, {
    id: "inbox",
    order: 10,
    render: () => <InboxTrigger state={state} />,
  })
  ctx.ui.contributeSlot(SHELL_SLOTS.innerSidebarAside, {
    id: "inbox",
    order: 10,
    render: () => <InboxHost state={state} />,
  })
}
