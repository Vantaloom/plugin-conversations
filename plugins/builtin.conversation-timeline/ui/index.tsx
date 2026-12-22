// 对话右侧的轮次时间轴（builtin.conversation-timeline）：往对话流的浮层插槽（CONVERSATION_SLOTS.flowOverlay）里放
// 一条竖着的时间轴。轮的切分、「正在读哪一轮」、跳转都经 FlowNavigator 向对话流要（判据在 conversation-flow 的
// reading-line.ts），这里只管画。停用就没有了，对话照常。

import "./timeline.css"

import { TextAlignEndIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { CONVERSATION_SLOTS, type FlowOverlayContext } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { ConversationTimeline } from "./timeline"

export const inject = ["ui", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversation-timeline"))
  ctx.ui.contributeSlot<FlowOverlayContext>(CONVERSATION_SLOTS.flowOverlay, {
    id: "timeline",
    order: 10,
    render: (context) => <ConversationTimeline {...context} />,
  })
}
