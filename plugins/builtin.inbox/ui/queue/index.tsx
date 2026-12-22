// 会话收件箱（builtin.conversation-inbox）：还没交给智能体的东西画在对话流最下面（插槽 conversation.flow.footer）——
// 智能体干活时发的插话（未读、可撤回）、Tab 放进来的条件发送消息（点条件选什么时候发）、后台命令等插件的通知。
// 数据在会话收件箱（会话插件落盘），什么时候交出去由宿主（acp-host）统一决定。

import { InboxIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { CONVERSATION_SLOTS, type FlowFooterContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { InboxFooter } from "./inbox-footer"
import { MESSAGES, NS } from "./i18n"

export const inject = ["ui", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.inbox"))
  ctx.ui.contributeSlot<FlowFooterContext>(CONVERSATION_SLOTS.flowFooter, {
    id: "inbox",
    order: 10,
    render: (c) => <InboxFooter {...c} />,
  })
}
