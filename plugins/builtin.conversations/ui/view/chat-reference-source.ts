// 输入框里「@」的会话引用：按标题找别的会话，选中落成 @chat:"标题 · id"（和从侧栏把会话拖进输入框同一个写法；
// 发送时由宿主把那个会话的内容交给智能体）。没输入时给最近的几个；以 chat 开头（旧版写法 @chat…）也认。

import type { Context } from "@vantaloom/workbench-kernel"

import type { PromptCommandItem } from "../modules/composer/api"
import type { ComposerCommandSource } from "../modules/conversation/extension-points"
import { chatTokenRaw } from "../modules/composer/prompt-token-parse"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"

const RECENT = 5
const LIMIT = 12

export function chatReferenceSource(ctx: Context): ComposerCommandSource {
  return {
    id: "conversation-references",
    order: 20,
    trigger: "at",
    search(query, { conversationId }) {
      const q = query.trim().replace(/^chat:?/i, "").trim().toLowerCase()
      const others = ctx.conversations
        .list()
        .filter((c) => c.id !== conversationId && c.title.trim())
        .sort((a, b) => (b.updatedAt ?? b.createdAt ?? 0) - (a.updatedAt ?? a.createdAt ?? 0))
      const picked = q ? others.filter((c) => c.title.toLowerCase().includes(q)).slice(0, LIMIT) : others.slice(0, RECENT)
      return picked.map(
        (c): PromptCommandItem => ({
          id: `chat:${c.id}`,
          kind: "chat",
          insert: chatTokenRaw(c.id, c.title),
          display: c.title,
          description: c.archived ? t(NS, "at.archived") : undefined,
          group: t(NS, "at.chats"),
        })
      )
    },
  }
}
