// 会话与工程两块面板：左轨上各一个按钮，悬停浮出 / 点按钮展开都是这两块面板；面板里的行、
// 「新建对话」的加号菜单是缝，标题行按钮、行菜单是插槽（extension-points.ts）。内侧栏的外框、标题行与账号栏在 core.sidebar。

import { MessageSquareIcon, PlusIcon } from "lucide-react"
import { type Context, Seam } from "@vantaloom/workbench-kernel"

import { folderTreeDropTarget } from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import { DROP_TARGETS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { SEARCH_PROVIDERS, type SearchProviderEntry } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"
import { RailHomeGlyph, RailProjectFolderGlyph } from "@vantaloom/plugin-sdk/shared/sidebar-icons"

import { ConversationRow } from "./conversation-row"
import { ConversationsInnerPanel } from "./conversations-panel"
import { CONVERSATION_LIST_SEAMS, CONVERSATION_LIST_SLOTS, CONVERSATIONS_RAIL_ID } from "../modules/conversation-list/extension-points"
import { MESSAGES, NS } from "./i18n"
import {
  DefaultAgentRuntimeItems,
  DefaultNewConversationMenu,
  NewConversationButton,
  pickAndOpenNewConversation,
} from "./new-conversation"
import { ProjectsInnerPanel } from "./projects-panel"

export const inject = ["ui", "shell", "conversations", "tabs", "machines"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.contribute(DROP_TARGETS, folderTreeDropTarget("conversations"))

  // 顶栏搜索框里的「会话」：按标题找（含子会话）；没输入时给最近的几个
  ctx.ui.contribute<SearchProviderEntry>(SEARCH_PROVIDERS, {
    id: "conversations",
    order: 10,
    title: () => t(NS, "search.conversations"),
    search: (query) => {
      const needle = query.toLowerCase()
      const all = ctx.conversations.list().filter((c) => !c.archived)
      const hits = needle ? all.filter((c) => c.title.toLowerCase().includes(needle)) : all
      return hits.map((conversation) => ({
        id: conversation.id,
        label: conversation.title,
        icon: MessageSquareIcon,
        run: () => ctx.shell.navigate(`/conversations/${conversation.id}`),
      }))
    },
  })

  ctx.ui.defineSeam(CONVERSATION_LIST_SEAMS.conversationsPanel, ConversationsInnerPanel)
  ctx.ui.defineSeam(CONVERSATION_LIST_SEAMS.projectsPanel, ProjectsInnerPanel)
  ctx.ui.defineSeam(CONVERSATION_LIST_SEAMS.conversationRow, ConversationRow)
  ctx.ui.defineSeam(CONVERSATION_LIST_SEAMS.newConversationMenu, DefaultNewConversationMenu)
  ctx.ui.defineSeam(CONVERSATION_LIST_SEAMS.agentRuntimeItems, DefaultAgentRuntimeItems)

  // 会话面板标题行：新建对话（新建自定义智能体由 智能体预设 放在它前面；「…」视图菜单由面板自己放在最后）。
  // 加号点开菜单：哪台机器 ▸ 哪个 agent 运行时，点完就建好跳过去。
  ctx.ui.contributeSlot(CONVERSATION_LIST_SLOTS.conversationsHeaderActions, {
    id: "new-conversation",
    order: 20,
    render: () => (
      <NewConversationButton
        label={t(NS, "action.newConversation")}
        runtimeItemMenu
        onPick={(target) => pickAndOpenNewConversation(ctx, target)}
      >
        <PlusIcon />
      </NewConversationButton>
    ),
  })

  // #2：会话 = 旧版侧栏的「智能体」段（不属于工程的 agent 对话）
  ctx.shell.registerRailItem({
    id: CONVERSATIONS_RAIL_ID,
    label: t(NS, "panel.conversations"),
    i18nNs: NS,
    section: "primary",
    order: 10,
    icon: ({ active }) => <RailHomeGlyph active={active} />,
    panel: () => <Seam id={CONVERSATION_LIST_SEAMS.conversationsPanel} />,
  })

  // #3：工程（L58）：工程列表与模板、共享文件夹等由 builtin.projects 提供，这里是面板本身。
  ctx.shell.registerRailItem({
    id: "projects",
    label: t(NS, "panel.projects"),
    i18nNs: NS,
    section: "primary",
    order: 20,
    icon: ({ active }) => <RailProjectFolderGlyph active={active} />,
    panel: () => <Seam id={CONVERSATION_LIST_SEAMS.projectsPanel} />,
  })
}
