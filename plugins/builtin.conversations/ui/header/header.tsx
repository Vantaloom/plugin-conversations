// 缝 CONVERSATION_SEAMS.header 的默认实现：对话这半边的顶栏（44px）。
//   左：标题（缝 CONVERSATION_SEAMS.title）→ 标题紧后面的小标（插槽 headerBadges）→ 小件（插槽 headerMeta）；
//   右：图标按钮（插槽 headerActions）→ 属性菜单 → 「…」会话菜单。
// 「…」菜单条目带的快捷键（matchKey）由这里统一监听：命中哪条就执行哪条。

import * as React from "react"

import { ContextMenu, ContextMenuTrigger } from "@vantaloom/ui/components/context-menu"
import { Seam, Slot, useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { useConversation } from "../modules/conversation-data/api"
import {
  CONVERSATION_LISTS,
  CONVERSATION_SEAMS,
  CONVERSATION_SLOTS,
  type ConversationHeaderContext,
  type ConversationPaneProps,
  type ConversationTitleProps,
  type SessionActionContext,
  type SessionActionEntry,
} from "../modules/conversation/extension-points"

import { PropertiesMenu } from "./properties-menu"
import { SessionContextMenuContent, SessionMenu } from "./session-menu"

export function DefaultConversationHeader(pane: ConversationPaneProps) {
  const ctx = useWorkbench()
  const snapshot = useConversation(pane.conversation.id)
  const record = snapshot.record
  const [renaming, setRenaming] = React.useState(false)
  const rename = React.useCallback(() => setRenaming(true), [])
  const actions = useContributions<SessionActionEntry>(CONVERSATION_LISTS.sessionActions)

  const actionContext = React.useMemo<SessionActionContext>(
    () => ({ ctx, snapshot, pane, rename }),
    [ctx, snapshot, pane, rename]
  )
  const headerContext = React.useMemo<ConversationHeaderContext>(
    () => ({ pane, snapshot, rename }),
    [pane, snapshot, rename]
  )

  // 快捷键：只挂一个监听，按下时读最新的条目与上下文。
  const latest = React.useRef({ actions, actionContext })
  latest.current = { actions, actionContext }
  React.useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return
      const { actions, actionContext } = latest.current
      const hit = actions.find((action) => action.matchKey?.(event))
      if (!hit) return
      event.preventDefault()
      if (!hit.disabled?.(actionContext)) hit.run(actionContext)
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <header className="flex h-11 shrink-0 items-center gap-2 pr-1 pl-2.5">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <Seam<ConversationTitleProps>
              id={CONVERSATION_SEAMS.title}
              props={{ conversationId: record.id, title: record.title, open: renaming, onOpenChange: setRenaming }}
            />
            <Slot<ConversationHeaderContext> id={CONVERSATION_SLOTS.headerBadges} context={headerContext} />
            <div className="flex shrink-0 items-center gap-1 empty:hidden">
              <Slot<ConversationPaneProps> id={CONVERSATION_SLOTS.headerMeta} context={pane} />
            </div>
          </div>
          <div className="flex shrink-0 items-center">
            <Slot<ConversationPaneProps> id={CONVERSATION_SLOTS.headerActions} context={pane} />
            <PropertiesMenu context={headerContext} />
            <SessionMenu context={actionContext} />
          </div>
        </header>
      </ContextMenuTrigger>
      <SessionContextMenuContent context={actionContext} />
    </ContextMenu>
  )
}
