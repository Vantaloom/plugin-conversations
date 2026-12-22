// 会话头像（builtin.conversation-avatars）：每个会话一个对称的几何头像（11 种形状 × 12 种色相，按会话 id 定），
// 登记成对话的身份（CONVERSATION_LISTS.identity）：每条回复左边的头像、名字的颜色、来信的对方头像。
// 停用它，回复就不挂头像（回到旧版的样子）；别的插件用更小的 order 登记一份就能换掉整套头像。

import "./avatar.css"

import { ShapesIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { CONVERSATION_LISTS, type ConversationIdentityEntry } from "../../builtin.conversations/ui/modules/conversation/extension-points"

import { ConversationAvatar, conversationAvatarSpec } from "./conversation-avatar"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversation-avatars"))
  ctx.ui.contribute<ConversationIdentityEntry>(CONVERSATION_LISTS.identity, {
    id: "geometric-avatars",
    order: 100,
    hue: (conversationId) => conversationAvatarSpec(conversationId).hue,
    renderAvatar: (conversationId, { size, animate }) => (
      <ConversationAvatar conversationId={conversationId} size={size} animate={animate} />
    ),
  })
}
