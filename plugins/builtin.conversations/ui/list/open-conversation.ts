// 打开一个会话——在侧栏「会话」里点它的那一下（L55：回复里的会话链接也走这里，打开得一模一样）：Fork 还在复制的不开；
// 没读过的标成已读；主画布跳到会话路由。

import type { Context } from "@vantaloom/workbench-kernel"

import type { ConversationRecord } from "../modules/conversation-data/api"

import { conversationRoute } from "./conversation-tree-query"

export type OpenableConversation = Pick<ConversationRecord, "id" | "title" | "unread" | "forkStatus">

/** 打开了给 true；Fork 还在复制、打不开给 false。 */
export function openConversation(ctx: Context, c: OpenableConversation): boolean {
  if (c.forkStatus === "running") return false
  if (c.unread) ctx.conversations.update(c.id, { unread: false })
  ctx.shell.navigate(conversationRoute(c))
  ctx.shell.record("conversations", `打开会话 -> ${c.title}`)
  return true
}
