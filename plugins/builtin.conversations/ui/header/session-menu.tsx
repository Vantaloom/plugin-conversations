// 「…」会话菜单的外壳：顶上能搜，下面按分区（CONVERSATION_LISTS.sessionSections）摆条目
// （CONVERSATION_LISTS.sessionActions），最底下是统计行（CONVERSATION_LISTS.sessionStats）。
// 菜单里有什么全由贡献列表决定——内置的那些也是这个插件自己登记的（builtin-session.tsx）。
// 样子用全局右键菜单那一套（26px 一行、宽度随内容）。

import * as React from "react"
import { EllipsisIcon, SearchIcon } from "lucide-react"

import {
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuShortcut,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { Slot, useContributions } from "@vantaloom/workbench-kernel"

import {
  CONVERSATION_LISTS,
  type ConversationPaneProps,
  type SessionActionContext,
  type SessionActionEntry,
  type SessionMenuBadgeEntry,
  type SessionMenuSectionEntry,
  type SessionStatEntry,
} from "../modules/conversation/extension-points"
import { PaneIconButton } from "@vantaloom/plugin-sdk/shared/pane-icon-button"

import { InfoTip } from "./info-tip"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

interface ResolvedAction {
  action: SessionActionEntry
  /** 所在二级菜单的名字（搜索结果里写成「复制 › 会话链接」）。 */
  group?: string
}

const labelOf = (action: SessionActionEntry, c: SessionActionContext) =>
  typeof action.label === "function" ? action.label(c) : action.label

/** 「…」上的提醒（sessionMenuBadges）：这个会话亮着的各条提示，一行一条；都不亮为空。 */
function useBadgeLines(conversationId: string): string[] {
  const entries = useContributions<SessionMenuBadgeEntry>(CONVERSATION_LISTS.sessionMenuBadges)
  const subscribe = React.useCallback(
    (listener: () => void) => {
      const offs = entries.map((entry) => entry.subscribe(listener))
      return () => {
        for (const off of offs) off()
      }
    },
    [entries]
  )
  const joined = React.useSyncExternalStore(
    subscribe,
    () =>
      entries
        .map((entry) => entry.badgeFor(conversationId)?.join("\n") ?? "")
        .filter(Boolean)
        .join("\n"),
    () => ""
  )
  return React.useMemo(() => (joined ? joined.split("\n") : []), [joined])
}

export function SessionMenu({ context }: { context: SessionActionContext }) {
  const _t = useT(NS)
  const translateLabel = useTranslateLabel()
  const sections = useContributions<SessionMenuSectionEntry>(CONVERSATION_LISTS.sessionSections)
  const actions = useContributions<SessionActionEntry>(CONVERSATION_LISTS.sessionActions)
  const stats = useContributions<SessionStatEntry>(CONVERSATION_LISTS.sessionStats)
  const [open, setOpen] = React.useState(false)
  const [query, setQuery] = React.useState("")
  const searchRef = React.useRef<HTMLInputElement>(null)
  const badgeLines = useBadgeLines(context.snapshot.record.id)

  React.useEffect(() => {
    if (!open) {
      setQuery("")
      return
    }
    const timer = window.setTimeout(() => searchRef.current?.focus(), 0)
    return () => window.clearTimeout(timer)
  }, [open])

  const inSection = (section: SessionMenuSectionEntry) => actions.filter((action) => action.section === section.id)
  const groupName = (section: SessionMenuSectionEntry) => (section.label ? translateLabel(section.label) : undefined)
  const all: ResolvedAction[] = sections.flatMap((section) =>
    inSection(section).map((action) => ({ action, group: section.kind === "submenu" ? groupName(section) : undefined }))
  )

  const q = query.trim().toLowerCase()
  const matches = q
    ? all.filter(({ action, group }) =>
        `${group ?? ""}${labelOf(action, context)}${translateLabel(labelOf(action, context))}`
          .toLowerCase()
          .includes(q)
      )
    : []
  const isDisabled = (action: SessionActionEntry) => action.disabled?.(context) ?? false

  const item = ({ action, group }: ResolvedAction, showGroup = false) => (
    <DropdownMenuItem
      key={`${group ?? ""}-${action.id}`}
      variant={action.destructive ? "destructive" : "default"}
      disabled={isDisabled(action)}
      onSelect={() => action.run(context)}
    >
      {action.icon ?? <span className="size-4" />}
      <span className="min-w-0 flex-1 truncate">
        {showGroup && group ? <span className="text-muted-foreground">{group} › </span> : null}
        {translateLabel(labelOf(action, context))}
      </span>
      {action.shortcut ? <DropdownMenuShortcut>{action.shortcut}</DropdownMenuShortcut> : null}
      {action.info ? <InfoTip text={translateLabel(action.info)} /> : null}
    </DropdownMenuItem>
  )

  const section = (entry: SessionMenuSectionEntry) => {
    const items = inSection(entry)
    if (entry.kind === "submenu") {
      return (
        <DropdownMenuSub key={entry.id}>
          <DropdownMenuSubTrigger>
            {entry.icon}
            {groupName(entry)}
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent>
            {items.map((action) => item({ action, group: groupName(entry) }))}
            {entry.slot ? <Slot<ConversationPaneProps> id={entry.slot} context={context.pane} /> : null}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      )
    }
    if (items.length === 0) return null
    return (
      <React.Fragment key={entry.id}>
        {entry.separatorBefore ? <DropdownMenuSeparator /> : null}
        {items.map((action) => item({ action }))}
      </React.Fragment>
    )
  }

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger asChild>
        <PaneIconButton
          label={badgeLines.length > 0 ? [_t("menu.button"), ...badgeLines].join("\n") : _t("menu.button")}
          className="relative"
        >
          <EllipsisIcon />
          {badgeLines.length > 0 ? (
            <span aria-hidden className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-destructive" />
          ) : null}
        </PaneIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <label className="flex h-6.5 items-center gap-2 px-2.5">
          <SearchIcon className="size-4 shrink-0 text-muted-foreground" />
          <input
            ref={searchRef}
            value={query}
            placeholder={_t("menu.searchPlaceholder")}
            aria-label={_t("menu.searchAria")}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              // 打字留在输入框里（菜单自带的「按字母跳到条目」会把焦点抢走）；回车执行第一个结果，↓ 进列表。
              const first = matches[0]
              if (event.key === "Enter" && first && !isDisabled(first.action)) {
                event.preventDefault()
                first.action.run(context)
                setOpen(false)
                return
              }
              if (event.key === "ArrowDown") {
                event.preventDefault()
                event.currentTarget
                  .closest("[data-slot=dropdown-menu-content]")
                  ?.querySelector<HTMLElement>("[role=menuitem]:not([data-disabled])")
                  ?.focus()
                return
              }
              if (event.key !== "Escape") event.stopPropagation()
            }}
            className="min-w-0 flex-1 bg-transparent text-body text-foreground outline-none placeholder:text-muted-foreground"
          />
        </label>
        <DropdownMenuSeparator className="mx-0" />
        {q ? (
          matches.length > 0 ? (
            matches.map((resolved) => item(resolved, true))
          ) : (
            <div className="px-2.5 py-2 text-body text-muted-foreground">{_t("menu.noMatches")}</div>
          )
        ) : (
          <>
            {sections.map(section)}
            {stats.length > 0 ? (
              <dl className="vtl-session-stats">
                {stats.map((stat) => (
                  <div key={stat.id}>
                    <dt>{translateLabel(stat.label)}</dt>
                    <dd>{stat.value(context.snapshot)}</dd>
                  </div>
                ))}
              </dl>
            ) : null}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** 复用同一份会话操作列表渲染右键菜单内容（给对话顶栏整条使用）。 */
export function SessionContextMenuContent({ context }: { context: SessionActionContext }) {
  const translateLabel = useTranslateLabel()
  const sections = useContributions<SessionMenuSectionEntry>(CONVERSATION_LISTS.sessionSections)
  const actions = useContributions<SessionActionEntry>(CONVERSATION_LISTS.sessionActions)

  const inSection = (section: SessionMenuSectionEntry) => actions.filter((action) => action.section === section.id)
  const isDisabled = (action: SessionActionEntry) => action.disabled?.(context) ?? false

  const item = (action: SessionActionEntry) => (
    <ContextMenuItem
      key={action.id}
      variant={action.destructive ? "destructive" : "default"}
      disabled={isDisabled(action)}
      onSelect={() => action.run(context)}
    >
      {action.icon ?? <span className="size-4" />}
      <span className="min-w-0 flex-1 truncate">{translateLabel(labelOf(action, context))}</span>
      {action.shortcut ? <ContextMenuShortcut>{action.shortcut}</ContextMenuShortcut> : null}
    </ContextMenuItem>
  )

  return (
    <ContextMenuContent menuTarget={{ kind: "conversations.session", id: context.snapshot.record.id }} className="min-w-48">
      {sections.map((entry) => {
        const items = inSection(entry)
        if (items.length === 0) return null
        if (entry.kind === "submenu") {
          return (
            <ContextMenuSub key={entry.id}>
              <ContextMenuSubTrigger>
                {entry.icon}
                {entry.label ? translateLabel(entry.label) : null}
              </ContextMenuSubTrigger>
              <ContextMenuSubContent className="min-w-44">
                {items.map(item)}
              </ContextMenuSubContent>
            </ContextMenuSub>
          )
        }
        return (
          <React.Fragment key={entry.id}>
            {entry.separatorBefore ? <ContextMenuSeparator /> : null}
            {items.map(item)}
          </React.Fragment>
        )
      })}
    </ContextMenuContent>
  )
}
