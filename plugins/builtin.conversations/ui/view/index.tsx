// 核心对话插件：主画布的对话视图——对话（顶栏 + 拼装层）| 分隔线 | 右侧标签页区，
// 并把「会话路由 → 对话视图」登记进主画布（shell 的 STAGE_VIEWS）。
//
// 它只拼装：顶栏、对话流、输入框、标签页区都经缝向别的插件要（对话顶栏 /
// 对话流 / 输入框 / core.tabs），数据经服务 `conversations`。
// 其余插件只用 extension-points.ts 里的公开扩展点就能改它的任何一块。

import { ArrowUpRightIcon, MessageSquareDashedIcon, MessageSquareIcon } from "lucide-react"
import {
  type Context,
  Seam,
  type TabRenderProps,
  useWorkbench,
} from "@vantaloom/workbench-kernel"

import {
  type ConversationRecord,
  useConversation,
  useConversationList,
  useConversationListStatus,
} from "../modules/conversation-data/api"
import { STAGE_VIEWS, type StageViewEntry } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { PaneIconButton } from "@vantaloom/plugin-sdk/shared/pane-icon-button"
import { TabHeader, TabHeaderSpacer, TabHeaderTitle } from "@vantaloom/plugin-sdk/shared/tab-header"

import {
  DefaultConversationPanel,
  DefaultConversationView,
  EmptyConversationStageView,
  queueComposerInsertIfUnmounted,
} from "./conversation-pane"
import {
  CONVERSATION_EVENTS,
  CONVERSATION_LISTS,
  CONVERSATION_SEAMS,
  type ConversationPaneProps,
  type ComposerCommandSource,
  type ConversationViewProps,
  type RollbackActionEntry,
} from "../modules/conversation/extension-points"
import { chatReferenceSource } from "./chat-reference-source"
import { clearComposerSessionEphemeral } from "./composer-session-store"
import { conversationIdFromRoute, isConversationOverviewRoute } from "./routes"
import { CONVERSATION_TAB_KIND } from "../modules/conversation/api"
import { MESSAGES, NS } from "./i18n"
import { registerMessages, t, useT } from "@vantaloom/plugin-sdk/shared/i18n"


function ActiveConversationRoute({ conversation }: { conversation: ConversationRecord }) {
  const snapshot = useConversation(conversation.id)
  return <Seam<ConversationViewProps> id={CONVERSATION_SEAMS.view} props={{ conversation: snapshot.record }} />
}

function ConversationRoute({ route }: { route: string }) {
  const id = conversationIdFromRoute(route)
  const list = useConversationList()
  const listPhase = useConversationListStatus()
  const matched = id ? list.find((c) => c.id === id) : undefined
  if (!id || (!matched && listPhase === "ready")) {
    return <EmptyConversationStageView />
  }
  return <ActiveConversationRoute conversation={matched ?? { id, title: "" }} />
}

function ConversationFlowTabView({ tab, groupId }: TabRenderProps) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const targetId = typeof tab.params?.conversationId === "string" ? tab.params.conversationId : ""
  const readOnly = tab.params?.readOnly === true
  const fallbackTitle = typeof tab.params?.title === "string" ? tab.params.title : _t("section.conversation")
  const snapshot = useConversation(targetId)
  const title = snapshot.record.title || fallbackTitle

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <TabHeader>
        <TabHeaderTitle icon={<MessageSquareIcon className="text-info-ink" />}>
          {title}
        </TabHeaderTitle>
        <TabHeaderSpacer />
        {targetId ? (
          <PaneIconButton
            label={_t("tab.openInMain")}
            onClick={() => ctx.shell.navigate(`/conversations/${targetId}`)}
          >
            <ArrowUpRightIcon />
          </PaneIconButton>
        ) : null}
      </TabHeader>
      <div className="flex min-h-0 flex-1 flex-col">
        <Seam<ConversationPaneProps>
          id={CONVERSATION_SEAMS.panel}
          props={{
            conversation: snapshot.record,
            groupId,
            composerId: `tab:${groupId}:${targetId}`,
            readOnly,
          }}
        />
      </div>
    </div>
  )
}

export const inject = ["ui", "shell", "tabs", "conversations", "shellLayout", "machines"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES))
  ctx.ui.defineSeam(CONVERSATION_SEAMS.view, DefaultConversationView)
  ctx.on("backend/account-switched", (_next, prev) => {
    clearComposerSessionEphemeral()
    if (prev !== "local") {
      ctx.shell.navigate("/conversations")
    }
  })
  // 输入框没挂着的会话收到的插入先攒着（输入框挂上时放进去）。
  ctx.on(CONVERSATION_EVENTS.insertIntoComposer, (groupId, text) => {
    if (text) queueComposerInsertIfUnmounted(groupId, text)
  })
  ctx.ui.defineSeam(CONVERSATION_SEAMS.panel, DefaultConversationPanel)

  // 多标签页中的「会话流」标签类型（从侧边栏长按拖拽会话到右侧标签页区时打开）
  ctx.tabs.registerKind({
    id: CONVERSATION_TAB_KIND,
    persistParams: ["conversationId", "readOnly"],
    title: () => t(NS, "section.conversation"),
    icon: <MessageSquareIcon />,
    launcher: false,
    singleton: false,
    titleOf: (tab) => {
      const cid = typeof tab.params?.conversationId === "string" ? tab.params.conversationId : ""
      const liveTitle = cid ? ctx.conversations.list().find((c) => c.id === cid)?.title : undefined
      const paramTitle = typeof tab.params?.title === "string" ? tab.params.title : ""
      return liveTitle || paramTitle || t(NS, "section.conversation")
    },
    render: (props) => <ConversationFlowTabView {...props} />,
  })

  // 输入框「@」：引用别的会话（chat-reference-source.ts）。
  ctx.ui.contribute<ComposerCommandSource>(CONVERSATION_LISTS.commandSources, chatReferenceSource(ctx))

  // 用户消息的回退菜单：内置「回退上下文」——会话截到这条消息之前，智能体下一轮按剩下的历史重建上下文（各智能体通用，
  // 见 acp-host RollbackContext）；被回退的那条消息放回输入框。
  ctx.ui.contribute<RollbackActionEntry>(CONVERSATION_LISTS.rollbackActions, {
    id: "context",
    order: 10,
    label: () => t(NS, "rollback.title"),
    icon: MessageSquareDashedIcon,
    run: async ({ openPreview }) => openPreview(),
  })

  // 主画布：会话路由与初始概览页 → 对话视图（未选中任何会话时展示占位面板）
  ctx.ui.contribute<StageViewEntry>(STAGE_VIEWS, {
    id: "conversation",
    order: 100,
    match: (route) => isConversationOverviewRoute(route) || conversationIdFromRoute(route) !== null,
    render: (route) => <ConversationRoute route={route} />,
  })
}
