// 会话行的动作（重命名、置顶、归档、删除）：会话面板和工程面板里的会话行用同一套（L58：工程里的会话与普通会话平权）。

import * as React from "react"

import { useShellState, useWorkbench } from "@vantaloom/workbench-kernel"
import { useConversations } from "../modules/conversation-data/api"
import type { SidebarConversation } from "../modules/conversation-list/contract"

import { conversationRoute } from "./conversation-tree-query"
import type { ConversationRowActions } from "../modules/conversation-list/extension-points"

export function useConversationRowActions(): (c: SidebarConversation) => ConversationRowActions {
  const ctx = useWorkbench()
  const conversations = useConversations()
  const shell = useShellState()
  return React.useCallback(
    (c: SidebarConversation): ConversationRowActions => ({
      onRename: (newTitle: string) => {
        conversations.update(c.id, { title: newTitle })
        ctx.shell.record("conversations", `重命名会话 -> ${newTitle}`)
      },
      onTogglePin: c.archived
        ? undefined
        : () => conversations.update(c.id, { pinned: !c.pinned }),
      onToggleArchive: () =>
        conversations.update(c.id, { archived: !c.archived, pinned: false }),
      onDelete: () => {
        const wasActive = shell.currentRoute === conversationRoute(c)
        void conversations.deleteConversation(c.id)
        if (wasActive) ctx.shell.navigate("/factory/overview")
        ctx.shell.record("conversations", `删除会话 -> ${c.title}`)
      },
    }),
    [conversations, ctx, shell.currentRoute]
  )
}
