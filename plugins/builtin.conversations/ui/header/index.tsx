// 对话顶栏插件：
//   · 缝 CONVERSATION_SEAMS.header 的默认实现（header.tsx）与标题缝 CONVERSATION_SEAMS.title（单击改名）；
//   · 「…」会话菜单的内置分区 / 条目 / 统计行（贡献列表，builtin-session.tsx）；
//   · 属性菜单的内置五行（插槽 headerProperties，properties-menu.tsx）；
//   · 标题后面的「已完成」小标（插槽 headerBadges）；
//   · 右侧标签页区收起时的「打开」按钮（插槽 headerActions）。
// 菜单里的东西全是贡献：别的插件往同样的列表 / 插槽里加，就出现在菜单里、也能被菜单顶上的搜索搜到。

import "./header.css"

import { CheckIcon } from "lucide-react"

import type { Context } from "@vantaloom/workbench-kernel"

import {
  CONVERSATION_LISTS,
  CONVERSATION_SEAMS,
  CONVERSATION_SLOTS,
  type ConversationHeaderContext,
  type ConversationPaneProps,
  type SessionActionEntry,
  type SessionMenuSectionEntry,
  type SessionStatEntry,
} from "../modules/conversation/extension-points"

import { BUILTIN_SESSION_ACTIONS, BUILTIN_SESSION_SECTIONS, BUILTIN_SESSION_STATS } from "./builtin-session"
import { DefaultConversationHeader } from "./header"
import { OpenTabsPaneButton } from "./open-tabs-button"
import { BUILTIN_PROPERTIES } from "./properties-menu"
import { TitleEditor } from "./title-editor"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS, MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"


export const inject = ["ui", "shell", "conversations", "tabs"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.defineSeam(CONVERSATION_SEAMS.header, DefaultConversationHeader)
  ctx.ui.defineSeam(CONVERSATION_SEAMS.title, TitleEditor)

  for (const section of BUILTIN_SESSION_SECTIONS) {
    ctx.ui.contribute<SessionMenuSectionEntry>(CONVERSATION_LISTS.sessionSections, section)
  }
  for (const action of BUILTIN_SESSION_ACTIONS) {
    ctx.ui.contribute<SessionActionEntry>(CONVERSATION_LISTS.sessionActions, action)
  }
  for (const stat of BUILTIN_SESSION_STATS) {
    ctx.ui.contribute<SessionStatEntry>(CONVERSATION_LISTS.sessionStats, stat)
  }
  for (const { id, order, Row } of BUILTIN_PROPERTIES) {
    ctx.ui.contributeSlot<ConversationHeaderContext>(CONVERSATION_SLOTS.headerProperties, {
      id,
      order,
      render: (c) => <Row {...c} />,
    })
  }

  ctx.ui.contributeSlot<ConversationPaneProps>(CONVERSATION_SLOTS.headerActions, {
    id: "open-tabs-pane",
    order: 1000,
    render: () => <OpenTabsPaneButton />,
  })

  ctx.ui.contributeSlot<ConversationHeaderContext>(CONVERSATION_SLOTS.headerBadges, {
    id: "done",
    order: 10,
    render: ({ snapshot }) =>
      snapshot.record.done ? (
        <span className="flex shrink-0 items-center gap-1 rounded-md bg-muted px-1.5 text-caption leading-5 text-muted-foreground">
          <CheckIcon className="size-3" />
          {t(NS, "badge.done")}</span>
      ) : null,
  })
}
