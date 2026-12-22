// 收件箱常驻的那一块（挂在外框插槽 innerSidebar.aside，和左内侧栏在同一个定位容器里）：
//   · 每路来源一个收集组件，把通知收进 InboxState（入口上的未读数一直要用，所以面板关着也收）；
//   · 打开着的会话里已经在眼前的通知记为已读（页面可见时）；清单到手后清掉不在了的已读记录、删掉了的会话的静音；
//   · 浮出面板：贴在一级内侧栏右边、同高，不论一级固定还是悬浮都是浮层。从一级的右边沿「抽出来」——左边沿裁在
//     一级的右边沿，内容从左往右平移进来同时淡入（进 250ms，退 150ms，可中途反向）。面板开着就挽留悬浮的一级；
//     一级不再显示会话面板（收起、换了左轨面板）时面板跟着收。

import * as React from "react"
import { BellIcon, BellOffIcon, CheckIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { useContributions, useShellState, useWorkbench } from "@vantaloom/workbench-kernel"
import { useConversationList, useConversationListStatus } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { INNER_SIDEBAR_WIDTH, innerSidebarShownPanel } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { CONVERSATIONS_RAIL_ID } from "../../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { INBOX_LISTS, type InboxItem, type InboxSource } from "../modules/inbox/extension-points"
import { NS } from "./i18n"
import { type InboxFilter, type InboxState, useInboxSnapshot } from "./inbox-state"
import { conversationOfRoute, isItemMuted, itemsShownIn, orderItems, relativeAge } from "./read-state"
import { usePanelDismiss } from "./use-panel-dismiss"

const RETAIN_KEY = "builtin.inbox.panel"
const PANEL_WIDTH = 360
const PANEL_MIN_WIDTH = 280

/** 一路来源一个：调它的钩子，把结果交给 InboxState。 */
function SourceProbe({ source, state }: { source: InboxSource; state: InboxState }) {
  const items = source.useItems()
  const ready = source.useReady ? source.useReady() : true
  React.useEffect(() => {
    state.setSource(source.id, items, ready)
  }, [state, source.id, items, ready])
  React.useEffect(() => () => state.removeSource(source.id), [state, source.id])
  return null
}

/** 打开着的会话里已经在眼前的通知记为已读；页面藏起来时不算，回来再算。 */
function useMarkShownAsRead(state: InboxState, items: readonly InboxItem[]) {
  const shell = useShellState()
  const current = conversationOfRoute(shell.currentRoute)
  const [visible, setVisible] = React.useState(() => typeof document === "undefined" || document.visibilityState === "visible")
  React.useEffect(() => {
    const onChange = () => setVisible(document.visibilityState === "visible")
    document.addEventListener("visibilitychange", onChange)
    return () => document.removeEventListener("visibilitychange", onChange)
  }, [])
  React.useEffect(() => {
    if (!visible) return
    const ids = itemsShownIn(items, current)
    if (ids.length > 0) state.markRead(ids)
  }, [state, items, current, visible])
}

export function InboxHost({ state }: { state: InboxState }) {
  const sources = useContributions<InboxSource>(INBOX_LISTS.sources)
  const ordered = React.useMemo(() => [...sources].sort((a, b) => (a.order ?? 0) - (b.order ?? 0)), [sources])
  const snap = useInboxSnapshot(state)
  const records = useConversationList()
  const listStatus = useConversationListStatus()

  useMarkShownAsRead(state, snap.items)

  // 清单到手后：不在了的通知的已读记录、删掉了的会话的静音都清掉。
  React.useEffect(() => {
    if (snap.ready) state.pruneRead(new Set(snap.items.map((item) => item.id)))
  }, [state, snap.ready, snap.items])
  React.useEffect(() => {
    if (listStatus === "ready") state.pruneMuted(new Set(records.map((r) => r.id)))
  }, [state, listStatus, records])

  // 一级内侧栏不再显示会话面板（收起、换到别的左轨面板）：面板跟着收。
  const shell = useShellState()
  const conversationsShown = innerSidebarShownPanel(shell) === CONVERSATIONS_RAIL_ID
  React.useEffect(() => {
    if (!conversationsShown) state.setOpen(false)
  }, [state, conversationsShown])

  return (
    <>
      {ordered.map((source) => (
        <SourceProbe key={source.id} source={source} state={state} />
      ))}
      <InboxFlyout state={state} open={snap.open && conversationsShown} />
    </>
  )
}

/** 面板的挂载与进退场：打开时先挂在收起的位置、下一帧再滑出来；收起的过渡走完才卸下。 */
function useFlyoutPresence(open: boolean, exitMs: number): { mounted: boolean; shown: boolean } {
  const [mounted, setMounted] = React.useState(open)
  const [shown, setShown] = React.useState(false)
  React.useEffect(() => {
    if (open) {
      setMounted(true)
      let raf2 = 0
      const raf1 = requestAnimationFrame(() => {
        raf2 = requestAnimationFrame(() => setShown(true))
      })
      return () => {
        cancelAnimationFrame(raf1)
        cancelAnimationFrame(raf2)
      }
    }
    setShown(false)
    const timer = setTimeout(() => setMounted(false), exitMs)
    return () => clearTimeout(timer)
  }, [open, exitMs])
  return { mounted, shown }
}

function InboxFlyout({ state, open }: { state: InboxState; open: boolean }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const { mounted, shown } = useFlyoutPresence(open, 150)

  // 面板开着就挽留悬浮的一级内侧栏；收起后放手（指针不在一级上时一级照常收，先二级后一级）。
  React.useEffect(() => {
    ctx.shell.retainHoverPanel(RETAIN_KEY, open)
  }, [ctx, open])
  React.useEffect(() => () => ctx.shell.retainHoverPanel(RETAIN_KEY, false), [ctx])

  const panelRef = React.useRef<HTMLDivElement>(null)
  const getTrigger = React.useCallback(() => state.trigger, [state])
  const dismiss = React.useCallback(() => state.setOpen(false), [state])
  usePanelDismiss({ open, panelRef, getTrigger, onDismiss: dismiss })

  if (!mounted) return null
  return (
    <div
      // 外层定在最终位置，只裁左边（面板从一级的右边沿抽出来），上右下留出投影。
      className="pointer-events-none absolute top-0 bottom-1.5 z-20 [clip-path:inset(-48px_-48px_-48px_0)]"
      style={{
        left: INNER_SIDEBAR_WIDTH,
        width: `clamp(${PANEL_MIN_WIDTH}px, calc(100% - ${INNER_SIDEBAR_WIDTH + 8}px), ${PANEL_WIDTH}px)`,
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-label={_t("panel.title")}
        aria-modal={false}
        data-open={shown ? "" : undefined}
        data-slot="inbox-panel"
        onPointerEnter={() => ctx.shell.enterFlyoutSurface()}
        onPointerLeave={() => ctx.shell.scheduleCloseHoverPanel(125)}
        className={cn(
          "pointer-events-auto flex h-full flex-col overflow-hidden rounded-r-[var(--surface-window-radius)] border border-l-0 border-border bg-background shadow-float",
          // Tailwind 4 的 translate-x-* 写的是独立的 translate 属性，不是 transform：过渡要列 translate。
          "transition-[translate,opacity]",
          shown ? "translate-x-0 opacity-100 duration-250 ease-smooth-out" : "-translate-x-full opacity-0 duration-150 ease-in"
        )}
      >
        <InboxPanelContent state={state} />
      </div>
    </div>
  )
}

function FilterSwitch({ value, onChange }: { value: InboxFilter; onChange: (next: InboxFilter) => void }) {
  const _t = useT(NS)
  const item = (key: InboxFilter, label: string) => (
    <button
      type="button"
      role="radio"
      aria-checked={value === key}
      onClick={() => onChange(key)}
      className={cn(
        "flex h-6 items-center rounded-md px-2 text-label outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-ring/40",
        value === key ? "bg-background font-medium text-foreground shadow-raised" : "text-muted-foreground hover:text-foreground"
      )}
    >
      {label}
    </button>
  )
  return (
    <div role="radiogroup" aria-label={_t("filter.aria")} className="flex shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5">
      {item("all", _t("filter.all"))}
      {item("unread", _t("filter.unread"))}
    </div>
  )
}

function InboxPanelContent({ state }: { state: InboxState }) {
  const _t = useT(NS)
  const snap = useInboxSnapshot(state)
  const records = useConversationList()
  const recordOf = React.useMemo(() => new Map(records.map((r) => [r.id, r])), [records])
  const parentOf = React.useMemo(() => new Map(records.map((r) => [r.id, r.parentConversationId || undefined])), [records])
  const ctx = useWorkbench()

  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000)
    return () => clearInterval(timer)
  }, [])

  const visible = React.useMemo(() => {
    const all = orderItems(snap.items)
    if (snap.filter === "all") return all
    return all.filter((item) => !snap.read.has(item.id) && !isItemMuted(item, snap.muted, parentOf))
  }, [snap.items, snap.filter, snap.read, snap.muted, parentOf])

  const listRef = React.useRef<HTMLDivElement>(null)
  // 键盘打开的：挂上后焦点进第一条（没有条目时进筛选）。
  React.useEffect(() => {
    if (!state.focusOnOpen) return
    state.focusOnOpen = false
    const first = listRef.current?.querySelector<HTMLElement>("[data-inbox-row]")
    ;(first ?? listRef.current?.parentElement?.querySelector<HTMLElement>("[role='radio']"))?.focus({ preventScroll: true })
  }, [state])

  const titleOf = (conversationId: string): string => {
    const rec = recordOf.get(conversationId)
    const title = rec?.title || conversationId
    const parent = rec?.parentConversationId ? recordOf.get(rec.parentConversationId) : undefined
    return parent ? `${parent.title || parent.id} › ${title}` : title
  }

  const openItem = (item: InboxItem) => {
    state.markRead([item.id])
    state.setOpen(false)
    if (item.open) item.open()
    else ctx.shell.navigate(`/conversations/${item.conversationId}`)
  }

  const ageText = (createdAt: number | undefined) => {
    const age = relativeAge(createdAt, now)
    return age.key === "justNow" ? _t("age.justNow") : _t(`age.${age.key}`, { n: age.n })
  }

  return (
    <div
      className="flex min-h-0 flex-1 flex-col"
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.preventDefault()
          event.stopPropagation()
          state.setOpen(false)
          state.trigger?.focus({ preventScroll: true })
          return
        }
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return
        const rows = [...(listRef.current?.querySelectorAll<HTMLElement>("[data-inbox-row]") ?? [])]
        if (rows.length === 0) return
        event.preventDefault()
        const at = rows.findIndex((row) => row === document.activeElement)
        const next = event.key === "ArrowDown" ? (at < 0 ? 0 : Math.min(rows.length - 1, at + 1)) : at <= 0 ? 0 : at - 1
        rows[next]?.focus()
      }}
    >
      <header className="flex h-10 shrink-0 items-center gap-2 border-b border-border px-3">
        <span className="min-w-0 flex-1 truncate text-body font-medium text-foreground">{_t("panel.title")}</span>
        <FilterSwitch value={snap.filter} onChange={(next) => state.setFilter(next)} />
      </header>
      <div ref={listRef} role="list" className="vtl-scrollbar-hidden min-h-0 flex-1 overflow-y-auto p-1">
        {visible.length === 0 ? (
          <EmptyState compact description={snap.filter === "all" ? _t("empty.all") : _t("empty.unread")} className="min-h-40" />
        ) : (
          <ChunkedRows
            items={visible}
            rowEstimate={64}
            render={(item) => (
              <InboxRow
                key={item.id}
                item={item}
                title={titleOf(item.conversationId)}
                age={ageText(item.createdAt)}
                unread={!snap.read.has(item.id)}
                muted={isItemMuted(item, snap.muted, parentOf)}
                conversationMuted={snap.muted.has(item.conversationId)}
                onOpen={() => openItem(item)}
                onMarkRead={() => state.markRead([item.id])}
                onToggleMute={() => state.toggleMuted(item.conversationId)}
              />
            )}
          />
        )}
      </div>
    </div>
  )
}

function InboxRow({
  item,
  title,
  age,
  unread,
  muted,
  conversationMuted,
  onOpen,
  onMarkRead,
  onToggleMute,
}: {
  item: InboxItem
  title: string
  age: string
  unread: boolean
  /** 这条被静音了（它的会话或上面某一层主会话被静音）。 */
  muted: boolean
  /** 它自己的会话被静音了（按钮写「取消静音」）。 */
  conversationMuted: boolean
  onOpen: () => void
  onMarkRead: () => void
  onToggleMute: () => void
}) {
  const _t = useT(NS)
  const Icon = item.icon
  const showUnread = unread && !muted
  return (
    <div role="listitem" className="group relative">
      <button
        type="button"
        data-inbox-row=""
        onClick={onOpen}
        className={cn(
          "flex w-full min-w-0 flex-col gap-0.5 rounded-lg py-2 pr-2 pl-5 text-left outline-none transition-colors duration-150 hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-ring/40",
          muted && "opacity-60"
        )}
      >
        {showUnread ? (
          <span aria-label={_t("item.unread")} role="img" className="absolute top-3.5 left-2 size-1.5 rounded-full bg-info" />
        ) : null}
        <span className="flex min-w-0 items-center gap-1.5">
          <span className={cn("min-w-0 flex-1 truncate text-body", showUnread ? "font-semibold text-foreground" : "font-medium text-foreground/85")}>
            {title}
          </span>
          {muted ? <BellOffIcon aria-label={_t("item.muted")} className="size-3 shrink-0 text-muted-foreground" /> : null}
          <span className="shrink-0 text-caption tabular-nums text-muted-foreground/70 group-hover:invisible group-focus-within:invisible">
            {age}
          </span>
        </span>
        {item.summary ? <span className="min-w-0 truncate text-label text-muted-foreground">{item.summary}</span> : null}
        <span className="flex min-w-0 items-center gap-1 text-caption text-warning-ink">
          <Icon className="size-3 shrink-0" />
          <span className="truncate">{item.status}</span>
        </span>
      </button>
      <span className="absolute top-1.5 right-1.5 flex items-center gap-0.5 opacity-0 transition-opacity duration-150 group-hover:opacity-100 group-focus-within:opacity-100">
        {unread ? (
          <Hint label={_t("action.markRead")} side="top">
            <button
              type="button"
              aria-label={_t("action.markRead")}
              onClick={onMarkRead}
              className="vtl-press grid size-6 place-items-center rounded-md text-muted-foreground hover:bg-background hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 outline-none"
            >
              <CheckIcon className="size-3.5" />
            </button>
          </Hint>
        ) : null}
        <Hint label={conversationMuted ? _t("action.unmute") : _t("action.mute")} side="top">
          <button
            type="button"
            aria-label={conversationMuted ? _t("action.unmute") : _t("action.mute")}
            aria-pressed={conversationMuted}
            onClick={onToggleMute}
            className="vtl-press grid size-6 place-items-center rounded-md text-muted-foreground hover:bg-background hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 outline-none"
          >
            {conversationMuted ? <BellIcon className="size-3.5" /> : <BellOffIcon className="size-3.5" />}
          </button>
        </Hint>
      </span>
    </div>
  )
}
