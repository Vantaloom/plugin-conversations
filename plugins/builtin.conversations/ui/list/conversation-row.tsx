// 会话行（sidebar.conversation.row 默认实现）与会话文件树节点构造器。

import * as React from "react"
import {
  AlertTriangleIcon, ArchiveIcon, ArchiveRestoreIcon, LoaderCircleIcon,
  MoreHorizontalIcon, PencilIcon, PinIcon, PinOffIcon, Trash2Icon,
} from "lucide-react"

import {
  ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { MarqueeText } from "@vantaloom/ui/components/marquee-text"
import { cn } from "@vantaloom/ui/lib/utils"
import { Seam, Slot, useSlotCount } from "@vantaloom/workbench-kernel"
import {
  FOLDER_TREE_DRAG_ATTRS,
  useDragClickGuard,
  useLongPressDrag,
  useWorkbenchDragSnapshot,
  type WorkbenchDragPayload,
} from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { formatAgo } from "@vantaloom/plugin-sdk/shared/time-ago"
import type { SidebarConversation } from "../modules/conversation-list/contract"

import {
  CONVERSATION_LIST_SEAMS,
  CONVERSATION_LIST_SLOTS,
  type ConversationMenuContext,
  type ConversationRowActions,
  type ConversationRowAppearance,
  type ConversationRowProps,
  type ConversationTitleAfterContext,
  DEFAULT_ROW_APPEARANCE,
  type MenuItemComponent,
} from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { TREE_DOT_X, type TreeNode, useFlyoutRetain } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { PrStatusIcon } from "@vantaloom/plugin-sdk/shared/pr-status"
import { RowAgentIcon, RowBadges, RowMachine, RowStateDot } from "./status-indicators"

type MenuParts = { Item: MenuItemComponent; Separator: React.ComponentType }

const DROPDOWN_PARTS: MenuParts = {
  Item: DropdownMenuItem as MenuItemComponent,
  Separator: DropdownMenuSeparator,
}
const CONTEXT_PARTS: MenuParts = {
  Item: ContextMenuItem as MenuItemComponent,
  Separator: ContextMenuSeparator,
}

function ConversationMenuItems({
  conversation,
  actions,
  scope,
  onStartRename,
  parts: { Item, Separator },
}: {
  conversation: SidebarConversation
  actions: ConversationRowActions
  scope: ConversationRowProps["scope"]
  onStartRename?: () => void
  parts: MenuParts
}) {
  const _t = useT(NS)
  return (
    <>
      <Slot<ConversationMenuContext>
        id={CONVERSATION_LIST_SLOTS.conversationMenu}
        context={{ conversation, scope, Item, Separator }}
      />
      {actions.onRename && onStartRename ? (
        <Item onSelect={onStartRename}>
          <PencilIcon />
          <span className="flex-1">{_t("action.rename")}</span>
        </Item>
      ) : null}
      {actions.onTogglePin ? (
        <Item onSelect={actions.onTogglePin}>
          {conversation.pinned ? <PinOffIcon /> : <PinIcon />}
          <span className="flex-1">{conversation.pinned ? _t("action.unpin") : _t("group.pinned")}</span>
        </Item>
      ) : null}
      {actions.onDelete || actions.onToggleArchive ? (
        <>
          <Separator />
          {actions.onDelete ? (
            <Item variant="destructive" onSelect={actions.onDelete}>
              <Trash2Icon />
              <span className="flex-1">{_t("action.deleteConversation")}</span>
            </Item>
          ) : null}
          {actions.onToggleArchive ? (
            <Item
              onSelect={actions.onToggleArchive}
              className="text-warning-ink focus:bg-warning/15 focus:text-warning-ink data-[highlighted]:bg-warning/15 data-[highlighted]:text-warning-ink [&_svg:not([class*='text-'])]:text-warning-ink"
            >
              {conversation.archived ? <ArchiveRestoreIcon /> : <ArchiveIcon />}
              <span className="flex-1">{conversation.archived ? _t("action.unarchive") : _t("action.archive")}</span>
            </Item>
          ) : null}
        </>
      ) : null}
    </>
  )
}

/** sidebar.conversation.row 的默认实现。 */
export const ConversationRow = React.memo(function ConversationRow({
  conversation,
  active,
  onOpen,
  actions,
  scope,
  appearance = DEFAULT_ROW_APPEARANCE,
  dragSection = "loose",
  buildDragPayload,
}: ConversationRowProps) {
  const _t = useT(NS)
  const retainDropdown = useFlyoutRetain()
  const retainContext = useFlyoutRetain()
  const dragSnap = useWorkbenchDragSnapshot()
  const shouldSuppressClick = useDragClickGuard()
  const isBeingDragged =
    dragSnap.active &&
    dragSnap.item?.sidebarScope === "conversations" &&
    dragSnap.item?.sidebarNodeKind !== "folder" &&
    dragSnap.item?.id === conversation.id
  const pluginMenuItems = useSlotCount(CONVERSATION_LIST_SLOTS.conversationMenu)
  const titleAfter = React.useMemo<ConversationTitleAfterContext>(() => ({ conversation }), [conversation])
  const unread = Boolean(conversation.unread) && !active
  const isForking = conversation.forkStatus === "running"
  const isFaulted = conversation.forkStatus === "failed" || conversation.forkStatus === "corrupted"
  const forkPct = Math.max(5, Math.min(99, conversation.forkProgressPct ?? 12))
  const [renaming, setRenaming] = React.useState(false)
  const [draftTitle, setDraftTitle] = React.useState(conversation.title)
  const rowElRef = React.useRef<HTMLDivElement>(null)
  const renameInputRef = React.useRef<HTMLInputElement>(null)
  const renameStartedAtRef = React.useRef(0)
  const cancelRenameRef = React.useRef(false)

  const handlePointerDown = useLongPressDrag({
    enabled: !renaming && !isForking && scope.kind === "agents" && Boolean(buildDragPayload),
    getRowElement: () => rowElRef.current,
    buildPayload: () => buildDragPayload?.() ?? null,
  })

  const startRename = React.useCallback(() => {
    setDraftTitle(conversation.title)
    cancelRenameRef.current = false
    renameStartedAtRef.current = performance.now()
    setRenaming(true)
    window.setTimeout(() => {
      renameInputRef.current?.focus()
      renameInputRef.current?.select()
    }, 40)
  }, [conversation.title])

  const commitRename = React.useCallback(() => {
    if (performance.now() - renameStartedAtRef.current < 180) {
      window.requestAnimationFrame(() => {
        renameInputRef.current?.focus()
        renameInputRef.current?.select()
      })
      return
    }
    setRenaming(false)
    if (cancelRenameRef.current) {
      cancelRenameRef.current = false
      return
    }
    const clean = draftTitle.trim()
    if (clean && clean !== conversation.title) actions.onRename?.(clean)
  }, [actions, conversation.title, draftTitle])

  const hasMenu =
    !isForking &&
    (pluginMenuItems > 0 ||
      Boolean(actions.onRename || actions.onTogglePin || actions.onToggleArchive || actions.onDelete))

  const dragRowAttrs =
    !isForking && scope.kind === "agents" && buildDragPayload
      ? {
          [FOLDER_TREE_DRAG_ATTRS.rowId]: conversation.id,
          [FOLDER_TREE_DRAG_ATTRS.rowKind]: "item",
          [FOLDER_TREE_DRAG_ATTRS.rowSection]: dragSection,
          [FOLDER_TREE_DRAG_ATTRS.rowFolder]: conversation.folderId ?? "",
        }
      : {}

  const row = (
    <div
      ref={rowElRef}
      data-conversation-row={conversation.id}
      {...dragRowAttrs}
      className={cn(
        "group relative isolate flex items-center text-body transition-[color,opacity,transform] duration-150 before:pointer-events-none before:absolute before:inset-y-0 before:right-0 before:-z-10 before:rounded-lg before:transition-colors",
        appearance.statusDot ? "before:left-[22px]" : "before:left-0",
        isBeingDragged && "scale-[0.98] opacity-35 before:bg-muted/70 before:ring-1 before:ring-dashed before:ring-border",
        active
          ? "text-foreground before:bg-muted"
          : "text-foreground/80 hover:text-foreground hover:before:bg-muted active:before:bg-muted has-[[data-slot=sidebar-row-menu][aria-expanded=true]]:text-foreground has-[[data-slot=sidebar-row-menu][aria-expanded=true]]:before:bg-muted data-[state=open]:text-foreground data-[state=open]:before:bg-muted"
      )}
    >
      {renaming ? (
        <div className="flex min-w-0 flex-1 items-center gap-2 rounded-lg px-3 py-1 text-left">
          {appearance.statusDot ? <RowStateDot conversation={conversation} active={active} /> : null}
          <RowAgentIcon conversation={conversation} />
          {appearance.badges ? <RowBadges conversation={conversation} /> : null}
          <input
            ref={renameInputRef}
            type="text"
            value={draftTitle}
            aria-label={_t("action.rename")}
            onClick={(event) => event.stopPropagation()}
            onChange={(event) => setDraftTitle(event.target.value)}
            onBlur={commitRename}
            onKeyDown={(event) => {
              event.stopPropagation()
              if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                event.preventDefault()
                renameStartedAtRef.current = 0
                commitRename()
              } else if (event.key === "Escape") {
                event.preventDefault()
                cancelRenameRef.current = true
                setRenaming(false)
              }
            }}
            className="min-w-0 flex-1 rounded-sm bg-background/80 px-1 text-body text-foreground ring-1 ring-ring/40 outline-none select-text"
          />
        </div>
      ) : isForking ? (
        <Hint label={_t("fork.runningHint", { pct: forkPct })} side="right">
          <div aria-disabled="true" className="flex min-w-0 flex-1 cursor-not-allowed flex-col gap-1 rounded-lg px-3 py-1.5 text-left opacity-90 select-none">
            <div className="flex min-w-0 items-center gap-2">
              <LoaderCircleIcon className="size-3.5 shrink-0 animate-spin text-primary" />
              <RowAgentIcon conversation={conversation} />
              <MarqueeText className="flex-1 text-foreground/85">{conversation.title}</MarqueeText>
              <span className="shrink-0 text-micro font-medium leading-none text-primary tabular-nums">
                {_t("fork.runningBadge", { pct: forkPct })}
              </span>
            </div>
            <div role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={forkPct} className="ml-6 h-1 overflow-hidden rounded-full bg-muted-foreground/20">
              <div className="h-full rounded-full bg-primary transition-[width] duration-250" style={{ width: `${forkPct}%` }} />
            </div>
          </div>
        </Hint>
      ) : (
        <button
          type="button"
          onPointerDown={handlePointerDown}
          onClick={(event) => {
            if (shouldSuppressClick()) {
              event.preventDefault()
              return
            }
            onOpen()
          }}
          aria-current={active ? "page" : undefined}
          className="flex min-w-0 flex-1 items-center gap-2 rounded-lg px-3 py-1 text-left"
        >
          {appearance.statusDot ? <RowStateDot conversation={conversation} active={active} /> : null}
          <RowAgentIcon conversation={conversation} />
          {isFaulted ? (
            <Hint label={conversation.forkErrorMessage || _t("fork.faultHint")} side="top">
              <span className="flex shrink-0">
                <AlertTriangleIcon className="size-3.5 text-warning-ink" />
              </span>
            </Hint>
          ) : null}
          {appearance.badges ? <RowBadges conversation={conversation} /> : null}
          <span className="flex min-w-0 flex-1 items-center gap-1">
            <MarqueeText className={cn("min-w-0", unread && "font-semibold text-foreground")}>
              {conversation.title}
            </MarqueeText>
            <Slot<ConversationTitleAfterContext> id={CONVERSATION_LIST_SLOTS.conversationTitleAfter} context={titleAfter} />
          </span>
          {appearance.machine && conversation.machine ? (
            <RowMachine
              id={conversation.machine}
              className="group-hover:hidden group-has-[[data-slot=sidebar-row-menu][aria-expanded=true]]:hidden"
            />
          ) : null}
          {appearance.pr && conversation.pr ? <PrStatusIcon status={conversation.pr} /> : null}
          {appearance.lastActive ? (
            <span className="shrink-0 text-micro leading-none text-muted-foreground/60 tabular-nums">
              {formatAgo(conversation.minutesAgo)}
            </span>
          ) : null}
        </button>
      )}
      {hasMenu ? (
        <DropdownMenu onOpenChange={retainDropdown}>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={_t("action.more")}
              data-slot="sidebar-row-menu"
              data-drag-ignore
              className="mr-1 shrink-0 rounded-md p-1 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 hover:bg-background/70 hover:text-foreground focus-visible:opacity-100 aria-expanded:opacity-100"
            >
              <MoreHorizontalIcon className="size-4" />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" sideOffset={4} className="min-w-44">
            <ConversationMenuItems
              conversation={conversation}
              actions={actions}
              scope={scope}
              onStartRename={startRename}
              parts={DROPDOWN_PARTS}
            />
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </div>
  )

  if (!hasMenu) return row
  return (
    <ContextMenu onOpenChange={retainContext}>
      <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
      <ContextMenuContent className="min-w-44">
        <ConversationMenuItems
          conversation={conversation}
          actions={actions}
          scope={scope}
          onStartRename={startRename}
          parts={CONTEXT_PARTS}
        />
      </ContextMenuContent>
    </ContextMenu>
  )
})

export interface ConversationTreeOptions {
  items: SidebarConversation[]
  activeRoute: string
  routeOf: (conversation: SidebarConversation) => string
  onOpen: (conversation: SidebarConversation) => void
  actionsFor: (conversation: SidebarConversation) => ConversationRowActions
  scope: ConversationRowProps["scope"]
  appearance?: ConversationRowAppearance
  revealChildren?: boolean
  dragSection?: ConversationRowProps["dragSection"]
  buildDragPayload?: (
    conversation: SidebarConversation,
    dragSection: NonNullable<ConversationRowProps["dragSection"]>
  ) => WorkbenchDragPayload | null
}

function flattenUnrevealedConversations(
  items: ReadonlyArray<SidebarConversation>
): SidebarConversation[] {
  const visited = new Set<string>()
  const out: SidebarConversation[] = []
  const walk = (list: ReadonlyArray<SidebarConversation>, expectedArchived?: boolean) => {
    for (const c of list) {
      if (visited.has(c.id)) continue
      visited.add(c.id)
      const isArch = Boolean(c.archived)
      if (expectedArchived === undefined || isArch === expectedArchived) {
        out.push({ ...c, children: undefined })
      }
      if (c.children && c.children.length > 0) {
        walk(c.children, expectedArchived ?? isArch)
      }
    }
  }
  walk(items)
  return out
}

/** 把会话（连同分支 / 子代理）变成文件树节点；行走 sidebar.conversation.row 缝。 */
export function conversationTreeNodes(options: ConversationTreeOptions): TreeNode[] {
  const {
    items, activeRoute, routeOf, onOpen, actionsFor, scope, appearance,
    dragSection = "loose", buildDragPayload,
  } = options
  const revealChildren = options.revealChildren ?? true
  const effectiveItems =
    !revealChildren && items.some((c) => c.children && c.children.length > 0)
      ? flattenUnrevealedConversations(items)
      : items
  return effectiveItems.map((conversation) => ({
    key: conversation.id,
    anchorX: TREE_DOT_X,
    anchorHalf: 3,
    makeWaySlot:
      scope.kind === "agents" && buildDragPayload
        ? {
            scope: "conversations",
            rowKind: "item",
            id: conversation.id,
            section: dragSection,
            folderId: conversation.folderId ?? "",
          }
        : undefined,
    row: (
      <Seam<ConversationRowProps>
        id={CONVERSATION_LIST_SEAMS.conversationRow}
        props={{
          conversation,
          active: activeRoute === routeOf(conversation),
          onOpen: () => onOpen(conversation),
          actions: actionsFor(conversation),
          scope,
          appearance,
          dragSection,
          buildDragPayload: buildDragPayload ? () => buildDragPayload(conversation, dragSection) : undefined,
        }}
      />
    ),
    children:
      revealChildren && conversation.children && conversation.children.length > 0
        ? conversationTreeNodes({ ...options, items: conversation.children })
        : undefined,
  }))
}
