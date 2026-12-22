// 会话内侧栏的长按拖拽、落位处理与嵌套文件夹树构造钩子。

import * as React from "react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import {
  type ConversationFolder,
  useConversations,
} from "../modules/conversation-data/api"
import type {
  SidebarDropTarget,
  WorkbenchDragPayload,
} from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { chatTokenRaw } from "../modules/composer/prompt-tokens"
import type { SidebarConversation } from "../modules/conversation-list/contract"
import {
  collectFolderSubtreeIds,
  computeReorderedSortOrders,
} from "@vantaloom/plugin-sdk/shared/workbench-drag"

import { CONVERSATION_FLOW_TAB_KIND } from "./conversation-tree-query"
import type { ConversationRowProps } from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { folderTreeNode, type TreeNode, type ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"

export type ConversationDragSection = NonNullable<ConversationRowProps["dragSection"]>

export interface UseSidebarConversationDndOptions {
  running: readonly SidebarConversation[]
  pinned: readonly SidebarConversation[]
  rest: readonly SidebarConversation[]
  /** 另列各栏（临时会话…）里的会话：放进文件夹、在文件夹里排序时也算它们。 */
  categoryMembers?: readonly SidebarConversation[]
  loose: readonly SidebarConversation[]
  archivedItems: readonly SidebarConversation[]
  sortedFolders: readonly ConversationFolder[]
  safeFolderParents: ReadonlyMap<string, string>
  openFolders: ReadonlySet<string>
  toggleFolder: (id: string) => void
  view: ViewState
  setView: React.Dispatch<React.SetStateAction<ViewState>>
  setOpenFolders: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>
}

export function useSidebarConversationDnd({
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
}: UseSidebarConversationDndOptions) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const inFolders = React.useMemo(
    () => (categoryMembers && categoryMembers.length > 0 ? [...rest, ...categoryMembers] : rest),
    [categoryMembers, rest]
  )

  const handleConversationSidebarDrop = React.useCallback(
    (item: SidebarConversation, target: SidebarDropTarget) => {
      switch (target.kind) {
        case "folder": {
          const members = inFolders.filter((c) => c.folderId === target.folderId)
          const updates = computeReorderedSortOrders(members, item.id, null, "after")
          for (const u of updates) {
            if (u.id === item.id) {
              conversations.update(u.id, {
                folderId: target.folderId,
                pinned: false,
                archived: false,
                sortOrder: u.sortOrder,
              })
            } else {
              conversations.update(u.id, { sortOrder: u.sortOrder })
            }
          }
          setOpenFolders((prev) => new Set(prev).add(target.folderId))
          ctx.shell.record("conversations", `移入文件夹「${target.folderName}」 -> ${item.title}`)
          return
        }

        case "outside-folder": {
          const updates = computeReorderedSortOrders(loose, item.id, null, "after")
          for (const u of updates) {
            if (u.id === item.id) {
              conversations.update(u.id, {
                folderId: "",
                pinned: false,
                archived: false,
                sortOrder: u.sortOrder,
              })
            } else {
              conversations.update(u.id, { sortOrder: u.sortOrder })
            }
          }
          ctx.shell.record("conversations", `移出文件夹 -> ${item.title}`)
          return
        }

        case "reorder": {
          if (target.rowKind !== "item") return
          const siblings: readonly SidebarConversation[] =
            target.section === "pinned"
              ? pinned
              : target.section === "archived"
                ? archivedItems
                : target.section === "folder"
                  ? inFolders.filter((c) => c.folderId === target.folderId)
                  : target.section === "running"
                    ? running
                    : loose

          const updates = computeReorderedSortOrders(
            siblings,
            item.id,
            target.targetId,
            target.placement
          )
          const nextPinned = target.section === "pinned"
          const nextArchived = target.section === "archived"
          const nextFolderId = target.section === "folder" ? target.folderId : ""

          for (const u of updates) {
            if (u.id === item.id) {
              conversations.update(u.id, {
                folderId: nextFolderId,
                pinned: nextArchived ? false : nextPinned,
                archived: nextArchived,
                sortOrder: u.sortOrder,
              })
            } else {
              conversations.update(u.id, { sortOrder: u.sortOrder })
            }
          }
          if (view.sort !== "manual") {
            setView((prev) => ({ ...prev, sort: "manual" }))
          }
          ctx.shell.record("conversations", `拖拽排序会话 -> ${item.title}`)
          return
        }
      }
    },
    [archivedItems, conversations, ctx, inFolders, loose, pinned, running, setOpenFolders, setView, view.sort]
  )

  const handleFolderSidebarDrop = React.useCallback(
    (folder: ConversationFolder, target: SidebarDropTarget) => {
      const forbidden = collectFolderSubtreeIds(folder.id, sortedFolders)
      const folderById = new Map(sortedFolders.map((f) => [f.id, f]))

      switch (target.kind) {
        case "folder": {
          if (forbidden.has(target.folderId)) return
          const siblings = sortedFolders.filter(
            (f) => (safeFolderParents.get(f.id) ?? "") === target.folderId
          )
          const updates = computeReorderedSortOrders(siblings, folder.id, null, "after")
          for (const u of updates) {
            const existing = folderById.get(u.id)
            if (!existing) continue
            conversations.upsertFolder(existing.name, existing.id, {
              parentFolderId: u.id === folder.id ? target.folderId : safeFolderParents.get(u.id) ?? "",
              sortOrder: u.sortOrder,
            })
          }
          setOpenFolders((prev) => new Set(prev).add(target.folderId))
          ctx.shell.record(
            "conversations",
            `嵌套文件夹「${folder.name}」 -> 「${target.folderName}」`
          )
          return
        }

        case "outside-folder": {
          const siblings = sortedFolders.filter(
            (f) => (safeFolderParents.get(f.id) ?? "") === ""
          )
          const updates = computeReorderedSortOrders(siblings, folder.id, null, "after")
          for (const u of updates) {
            const existing = folderById.get(u.id)
            if (!existing) continue
            conversations.upsertFolder(existing.name, existing.id, {
              parentFolderId: "",
              sortOrder: u.sortOrder,
            })
          }
          ctx.shell.record("conversations", `移出至顶层文件夹 -> ${folder.name}`)
          return
        }

        case "reorder": {
          if (target.rowKind !== "folder") return
          const nextParentId = target.folderId
          if (nextParentId && forbidden.has(nextParentId)) return
          const siblings = sortedFolders.filter(
            (f) => (safeFolderParents.get(f.id) ?? "") === nextParentId
          )
          const updates = computeReorderedSortOrders(
            siblings,
            folder.id,
            target.targetId,
            target.placement
          )
          for (const u of updates) {
            const existing = folderById.get(u.id)
            if (!existing) continue
            conversations.upsertFolder(existing.name, existing.id, {
              parentFolderId: u.id === folder.id ? nextParentId : safeFolderParents.get(u.id) ?? "",
              sortOrder: u.sortOrder,
            })
          }
          ctx.shell.record("conversations", `调整文件夹顺序 -> ${folder.name}`)
          return
        }
      }
    },
    [conversations, ctx, safeFolderParents, setOpenFolders, sortedFolders]
  )

  const buildConversationDragPayload = React.useCallback(
    (c: SidebarConversation, dragSection: ConversationDragSection): WorkbenchDragPayload => ({
      id: c.id,
      title: c.title,
      iconKind: c.running ? "dot-live" : "dot-idle",
      sidebarScope: "conversations",
      sidebarNodeKind: "item",
      section: dragSection,
      folderId: c.folderId ?? "",
      pinned: c.pinned,
      archived: c.archived,
      running: c.running,
      composerToken: chatTokenRaw(c.id, c.title),
      canDropOnTabs: true,
      tabDropLabel: _t("drag.openFlowInTab"),
      onDropToTabs: (groupId) => {
        ctx.tabs.ensureGroup(groupId)
        ctx.tabs.setPaneOpen(true)
        if (!ctx.tabs.getLayout().fits) ctx.tabs.setPeek(true)
        ctx.tabs.open(groupId, CONVERSATION_FLOW_TAB_KIND, {
          key: c.id,
          title: c.title,
          params: { conversationId: c.id, title: c.title },
        })
        ctx.shell.record("conversations", `在标签页打开会话流 -> ${c.title}`)
      },
      onDropInSidebar: (target) => handleConversationSidebarDrop(c, target),
    }),
    [_t, ctx, handleConversationSidebarDrop]
  )

  /**
   * 文件夹树。options：members = 放进文件夹的会话（默认「最近」里的）；folderIds = 只列这些文件夹（默认全部；要含祖先，
   * placeFolders 给的就是）。
   */
  const buildFolderTree = React.useCallback(
    (
      renderConvs: (convs: SidebarConversation[], section: ConversationDragSection) => TreeNode[],
      options?: { members?: readonly SidebarConversation[]; folderIds?: ReadonlySet<string> }
    ): TreeNode[] => {
      if (sortedFolders.length === 0) return []
      const members = options?.members ?? rest
      const childrenByParent = new Map<string, ConversationFolder[]>()
      for (const f of sortedFolders) {
        if (options?.folderIds && !options.folderIds.has(f.id)) continue
        const pid = safeFolderParents.get(f.id) ?? ""
        const arr = childrenByParent.get(pid) ?? []
        arr.push(f)
        childrenByParent.set(pid, arr)
      }

      const buildNode = (folder: ConversationFolder): { node: TreeNode; totalCount: number } => {
        const builtSubs = (childrenByParent.get(folder.id) ?? []).map(buildNode)
        const directConvs = members.filter((c) => c.folderId === folder.id)
        const totalCount = directConvs.length + builtSubs.reduce((acc, item) => acc + item.totalCount, 0)
        const parentId = safeFolderParents.get(folder.id) ?? ""

        const node = folderTreeNode({
          id: folder.id,
          name: folder.name,
          parentFolderId: parentId,
          scope: "conversations",
          open: openFolders.has(folder.id),
          onToggle: () => toggleFolder(folder.id),
          onRename: (newName) => {
            conversations.upsertFolder(newName, folder.id)
            ctx.shell.record("conversations", `重命名文件夹 -> ${newName}`)
          },
          onCreateSubfolder: () => {
            const subName = _t("action.newFolderName", { n: sortedFolders.length + 1 })
            const created = conversations.upsertFolder(subName, undefined, { parentFolderId: folder.id })
            setOpenFolders((prev) => {
              const next = new Set(prev)
              next.add(folder.id)
              next.add(created.id)
              return next
            })
            ctx.shell.record("conversations", `新建子文件夹 -> ${subName}`)
          },
          onDelete: () => {
            conversations.deleteFolder(folder.id)
            ctx.shell.record("conversations", `删除文件夹 -> ${folder.name}`)
          },
          buildDragPayload: () => ({
            id: folder.id,
            title: folder.name,
            iconKind: "folder",
            sidebarScope: "conversations",
            sidebarNodeKind: "folder",
            section: "folder-list",
            folderId: parentId,
            forbiddenFolderIds: collectFolderSubtreeIds(folder.id, sortedFolders),
            onDropInSidebar: (target) => handleFolderSidebarDrop(folder, target),
          }),
          members: [...builtSubs.map((s) => s.node), ...renderConvs(directConvs, "folder")],
          count: totalCount,
        })
        return { node, totalCount }
      }

      return (childrenByParent.get("") ?? []).map((f) => buildNode(f).node)
    },
    [
      _t, conversations, ctx.shell, handleFolderSidebarDrop, openFolders,
      rest, safeFolderParents, setOpenFolders, sortedFolders, toggleFolder,
    ]
  )

  return {
    handleConversationSidebarDrop,
    handleFolderSidebarDrop,
    buildConversationDragPayload,
    buildFolderTree,
  }
}
