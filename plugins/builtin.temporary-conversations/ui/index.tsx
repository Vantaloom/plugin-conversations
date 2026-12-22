// 临时会话（builtin.temporary-conversations，与同名后端插件一对，L65）：
//   · 新建会话菜单里右键智能体 →「新建临时会话」（插槽 sidebar.new-conversation.runtime-item-menu）；
//   · 会话侧栏里单独一栏「临时会话」（贡献列表 sidebar.conversation.categories），文件夹照常嵌套；
//   · 会话名后面与字同高的计时图标 + 剩余天数（不到一天显示小时），悬停写多久不发消息会被清理；没清理成功写原因
//     （插槽 sidebar.conversation.title-after）；
//   · 会话「…」/ 右键菜单里「转为正式会话」（插槽 sidebar.conversation.menu）；
//   · 「设置 → 存储」里的清理天数（插槽 storage.page.cards）。
// 计时与清理在后端插件（到期按手动删除同一条路删）；这个插件停用 = 临时会话按普通会话显示。

import { TimerIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import {
  type AgentRuntimeItemMenuContext,
  CONVERSATION_CATEGORIES,
  CONVERSATION_LIST_SLOTS,
  type ConversationCategoryEntry,
  type ConversationMenuContext,
  type ConversationTitleAfterContext,
} from "../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { STORAGE_SLOTS } from "../../builtin.conversations/ui/modules/storage/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { TemporarySettingsClient } from "./settings-client"
import { TemporaryStore } from "./temporary-store"
import { MakePermanentItem, NewTemporaryItem, TemporaryBadge, ThresholdCard } from "./views"

const PLUGIN_ID = "builtin.temporary-conversations"

export const inject = ["ui", "backend", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, PLUGIN_ID))
  const client = new TemporarySettingsClient(ctx)
  const store = new TemporaryStore(ctx, client)

  ctx.ui.contribute<ConversationCategoryEntry>(CONVERSATION_CATEGORIES, {
    id: "temporary",
    order: 10,
    label: () => t(NS, "category.label"),
    icon: <TimerIcon />,
    includes: (record) => Boolean(record.temporary),
  })
  ctx.ui.contributeSlot<ConversationTitleAfterContext>(CONVERSATION_LIST_SLOTS.conversationTitleAfter, {
    id: "temporary-countdown",
    order: 20,
    render: ({ conversation }) => <TemporaryBadge store={store} conversationId={conversation.id} />,
  })
  ctx.ui.contributeSlot<ConversationMenuContext>(CONVERSATION_LIST_SLOTS.conversationMenu, {
    id: "temporary-conversations.make-permanent",
    order: 6,
    render: (menuCtx) => <MakePermanentItem {...menuCtx} store={store} />,
  })
  ctx.ui.contributeSlot<AgentRuntimeItemMenuContext>(CONVERSATION_LIST_SLOTS.agentRuntimeItemMenu, {
    id: "temporary-conversations.new",
    order: 10,
    render: (menuCtx) => <NewTemporaryItem {...menuCtx} />,
  })
  ctx.ui.contributeSlot(STORAGE_SLOTS.cards, {
    id: "temporary-conversations.threshold",
    order: 10,
    render: () => <ThresholdCard client={client} store={store} />,
  })
}
