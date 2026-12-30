import { useExpansion } from "./use-expansion"
// 「会话」内侧栏 = 旧版侧栏的「智能体」段（不属于任何工程的 agent 对话）。
// 标题行：会话 + 图标按钮（新建自定义智能体 / 新建对话，来自插槽）+「…」视图菜单。
// 列表：正在运行 → 置顶 → 最近（支持多层嵌套的文件夹树 + 散放对话）→ 另列的各栏（贡献列表 CONVERSATION_CATEGORIES，
// 例如临时会话；同样是文件夹树 + 散放）→（勾选「显示已归档」时在末尾追加）已归档。

import * as React from "react"
import {
  ArchiveIcon,
  CheckCheckIcon,
  ClockIcon,
  FolderPlusIcon,
  LoaderCircleIcon,
  PinIcon,
  SquarePenIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { DropdownMenuItem } from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { Slot, useContributions, useShellState, useWorkbench } from "@vantaloom/workbench-kernel"
import {
  useConversationFolders,
  useConversationList,
  useConversationListStatus,
  useConversations,
} from "../modules/conversation-data/api"
import { FOLDER_TREE_DRAG_ATTRS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { PanelLoadingState } from "@vantaloom/plugin-sdk/shared/loading-state"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import type { SidebarConversation } from "../modules/conversation-list/contract"

import { useLiveProjectIds } from "../../../builtin.projects/ui/modules/projects/api"

import { useConversationRowActions } from "./conversation-row-actions"
import { NewConversationContextSubMenu, pickAndOpenNewConversation } from "./new-conversation"
import {
  buildSidebarTree,
  collectAppliedConversationTags,
  CONVERSATION_FLOW_TAB_KIND,
  conversationRoute,
  hasUnreadConversations,
  partitionSidebarConversations,
  type SidebarTreeScope,
} from "./conversation-tree-query"
import {
  CONVERSATION_CATEGORIES,
  CONVERSATION_LIST_SLOTS,
  type ConversationCategoryEntry,
  pickRowAppearance,
} from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { openConversation } from "./open-conversation"
import {
  CollapsibleRegion,
  PanelHeaderSeam,
  Section,
  TreeList,
  useFlyoutRetain,
  useSavedView,
  ViewMenu,
} from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { conversationTreeNodes } from "./conversation-row"
import { type ConversationDragSection, useSidebarConversationDnd } from "./use-sidebar-conversation-dnd"
import { CONVERSATION_VIEW, useOriginFilter } from "./view-configs"

export { CONVERSATION_FLOW_TAB_KIND }

export function ConversationsInnerPanel() {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const records = useConversationList()
  const listStatus = useConversationListStatus()
  const folders = useConversationFolders()
  const shell = useShellState()
  const retainBlank = useFlyoutRetain()
  const categoryEntries = useContributions<ConversationCategoryEntry>(CONVERSATION_CATEGORIES)
  const categories = React.useMemo(
    () => [...categoryEntries].sort((a, b) => a.order - b.order),
    [categoryEntries]
  )
  const categoryOf = React.useMemo(
    () =>
      categories.length === 0
        ? undefined
        : (record: (typeof records)[number]) => categories.find((c) => c.includes(record))?.id,
    [categories]
  )
  // L58：现存工程里的会话在工程面板里；工程插件停用（没有现存工程）时它们回到这里。
  const liveProjects = useLiveProjectIds()
  const scope = React.useMemo<SidebarTreeScope>(() => ({ kind: "conversations", liveProjects }), [liveProjects])
  const items = React.useMemo(() => buildSidebarTree(records, categoryOf, scope), [records, categoryOf, scope])
  const hasUnread = React.useMemo(() => hasUnreadConversations(items), [items])
  const [view, setView] = useSavedView(CONVERSATION_VIEW)

  const appliedTags = React.useMemo(
    () => collectAppliedConversationTags(records, view.filters.tags, scope),
    [records, scope, view.filters.tags]
  )
  const viewConfig = useOriginFilter(CONVERSATION_VIEW, appliedTags)
  const rowAppearance = pickRowAppearance(view.appearance)
  const [openFolders, setOpenFolders] = useExpansion("folders")

  const toggleFolder = React.useCallback((id: string) => {
    setOpenFolders((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const {
    sortedFolders,
    safeFolderParents,
    unarchivedVisible,
    running,
    pinned,
    rest,
    loose,
    archivedItems,
    normalFolderIds,
    categorySections,
  } = React.useMemo(
    () => partitionSidebarConversations({ items, folders, view, categories }),
    [categories, folders, items, view]
  )
  const categoryMembers = React.useMemo(() => categorySections.flatMap((c) => c.members), [categorySections])

  const open = React.useCallback((c: SidebarConversation) => void openConversation(ctx, c), [ctx])

  const actionsFor = useConversationRowActions()

  const { buildConversationDragPayload, buildFolderTree } = useSidebarConversationDnd({
    running,
    pinned,
    rest,
    categoryMembers,
    loose,
    archivedItems,
    sortedFolders,
    safeFolderParents,
    openFolders,
    toggleFolder,
    view,
    setView,
    setOpenFolders,
  })

  const treeNodes = React.useCallback(
    (convs: SidebarConversation[], dragSection: ConversationDragSection) =>
      conversationTreeNodes({
        items: convs,
        activeRoute: shell.currentRoute,
        routeOf: conversationRoute,
        onOpen: open,
        actionsFor,
        scope: { kind: "agents" },
        appearance: rowAppearance,
        revealChildren: view.revealChildren,
        dragSection,
        buildDragPayload: buildConversationDragPayload,
      }),
    [actionsFor, buildConversationDragPayload, open, rowAppearance, shell.currentRoute, view.revealChildren]
  )

  const folderTree = React.useMemo(
    () => buildFolderTree(treeNodes, { folderIds: normalFolderIds }),
    [buildFolderTree, normalFolderIds, treeNodes]
  )
  const categoryTrees = React.useMemo(
    () =>
      categorySections.map((section) => ({
        section,
        entry: categories.find((c) => c.id === section.id)!,
        folders: buildFolderTree(treeNodes, { members: section.members, folderIds: section.folderIds }),
      })),
    [buildFolderTree, categories, categorySections, treeNodes]
  )

  const createTopFolder = React.useCallback(
    (logWithTitle: boolean) => {
      const name = _t("action.newFolderName", { n: folders.length + 1 })
      const folder = conversations.upsertFolder(name)
      setOpenFolders((prev) => new Set(prev).add(folder.id))
      ctx.shell.record("conversations", logWithTitle ? `新建文件夹 -> ${name}` : "新建文件夹")
    },
    [_t, conversations, ctx.shell, folders.length]
  )

  const markAllRead = React.useCallback(() => {
    conversations.markAllRead()
    ctx.shell.record("conversations", "全部标为已读")
  }, [conversations, ctx.shell])

  const rowGap = "space-y-0.5"
  const forest = (convs: SidebarConversation[], dragSection: ConversationDragSection) => (
    <TreeList nodes={treeNodes(convs, dragSection)} gapClassName={rowGap} />
  )
  const filtered = unarchivedVisible.length === 0 && items.some((c) => !c.archived)

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PanelHeaderSeam
        title={_t("panel.conversations")}
        titleTrailing={<Slot id={CONVERSATION_LIST_SLOTS.conversationsHeaderTitle} />}
      >
        <Slot id={CONVERSATION_LIST_SLOTS.conversationsHeaderActions} />
        <ViewMenu
          config={viewConfig}
          view={view}
          onChange={setView}
          actionsSlot={CONVERSATION_LIST_SLOTS.conversationsViewMenu}
        >
          <DropdownMenuItem onSelect={() => createTopFolder(false)}>
            <FolderPlusIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.newFolder")}</span>
          </DropdownMenuItem>
          <DropdownMenuItem disabled={!hasUnread} onSelect={markAllRead}>
            <CheckCheckIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.markAllRead")}</span>
          </DropdownMenuItem>
        </ViewMenu>
      </PanelHeaderSeam>

      <ContextMenu onOpenChange={retainBlank}>
        <ContextMenuTrigger asChild>
          <div
            {...{ [FOLDER_TREE_DRAG_ATTRS.sidebar]: "conversations" }}
            className="vtl-scrollbar-hidden min-h-0 flex-1 overflow-y-auto pr-1"
          >
            {(listStatus === "loading" || listStatus === "connecting") && items.length === 0 ? (
              <PanelLoadingState compact label={_t("loading.conversations")} />
            ) : unarchivedVisible.length === 0 && !filtered && folders.length === 0 && !view.showArchived ? (
              <EmptyState compact description={_t("empty.noConversations")} className="min-h-40" />
            ) : (
              <>
                <CollapsibleRegion open={running.length > 0}>
                  <Section icon={<LoaderCircleIcon />} label={_t("group.running")} count={running.length}>
                    <div className={rowGap}>{forest(running, "running")}</div>
                  </Section>
                </CollapsibleRegion>

                <CollapsibleRegion open={pinned.length > 0}>
                  <Section icon={<PinIcon />} label={_t("group.pinned")} count={pinned.length}>
                    <div className={rowGap}>{forest(pinned, "pinned")}</div>
                  </Section>
                </CollapsibleRegion>

                <Section icon={<ClockIcon />} label={_t("group.recent")} count={rest.length}>
                  {folderTree.length > 0 ? (
                    <div className={cn("mb-1.5", rowGap)}>
                      <TreeList gapClassName={rowGap} nodes={folderTree} />
                    </div>
                  ) : null}
                  {loose.length === 0 ? (
                    filtered ? (
                      <EmptyState compact description={_t("empty.noMatchingConversations")} />
                    ) : folderTree.length === 0 ? (
                      <EmptyState compact description={_t("empty.noConversations")} />
                    ) : null
                  ) : (
                    <div className={rowGap}>{forest(loose, "loose")}</div>
                  )}
                </Section>

                {categoryTrees.map(({ section, entry, folders: tree }) => (
                  <CollapsibleRegion key={section.id} open={section.present}>
                    <Section icon={entry.icon} label={entry.label()} count={section.members.length}>
                      {tree.length > 0 ? (
                        <div className={cn(section.loose.length > 0 && "mb-1.5", rowGap)}>
                          <TreeList gapClassName={rowGap} nodes={tree} />
                        </div>
                      ) : null}
                      {section.loose.length > 0 ? (
                        <div className={rowGap}>{forest(section.loose, "loose")}</div>
                      ) : tree.length === 0 && section.present ? (
                        <EmptyState compact description={_t("empty.noMatchingConversations")} />
                      ) : null}
                    </Section>
                  </CollapsibleRegion>
                ))}

                <CollapsibleRegion open={Boolean(view.showArchived)}>
                  <Section icon={<ArchiveIcon />} label={_t("group.archived")} count={archivedItems.length}>
                    {archivedItems.length > 0 ? (
                      <div className={rowGap}>{forest(archivedItems, "archived")}</div>
                    ) : (
                      <EmptyState compact description={_t("empty.noArchivedConversations")} />
                    )}
                  </Section>
                </CollapsibleRegion>
              </>
            )}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "sidebar.conversations" }} className={MENU_CONTENT_CLASS}>
          <NewConversationContextSubMenu
            icon={<SquarePenIcon />}
            label={_t("action.newConversation")}
            onPick={(target) => pickAndOpenNewConversation(ctx, target)}
          />
          <ContextMenuItem onSelect={() => createTopFolder(true)}>
            <FolderPlusIcon />
            {_t("action.newFolder")}
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem disabled={!hasUnread} onSelect={markAllRead}>
            <CheckCheckIcon />
            {_t("action.markAllRead")}
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    </div>
  )
}
