// 右侧卡片「轨迹」：当前对话的每一次工具调用，一行一次、事无巨细。
// 每一种调用长什么样来自贡献列表 TRACE_KINDS（extension-points.ts），这里只管列表、选择、筛选与布局。

import * as React from "react"
import {
  LoaderCircleIcon,
  MoonIcon,
  PlayIcon,
  SearchIcon,
  XIcon,
} from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { Slot, useContributions } from "@vantaloom/workbench-kernel"
import { CompanionPanel } from "@vantaloom/plugin-sdk/plugins/companion/api"
import { useCurrentConversationId, useCurrentMachineName } from "../../builtin.conversations/ui/modules/conversation/api"
import { useConversation, useConversations } from "../../builtin.conversations/ui/modules/conversation-data/api"
import { HeaderIconButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  TRACE_KINDS,
  TRACE_SLOTS,
  type TraceKindEntry,
  type TraceToolbarContext,
} from "./modules/companion-trace/extension-points"
import { NS } from "./i18n"
import {
  buildTraceGroups,
  filterTraceGroups,
  isEmptyFilter,
  latestTasks,
  planTasks,
  parseTraceFilter,
} from "./model"
import {
  DETAIL_MIN_HEIGHT,
  LIST_MIN_HEIGHT,
  TaskPane,
  TraceDetailPane,
} from "./trace-detail-pane"
import { useUiState } from "@vantaloom/plugin-sdk/plugins/settings/api"
import { decodeDetailHeight, DETAIL_HEIGHT_KEY, TRACE_UI_STATE } from "./ui-state"
import { computeTraceFilterFacets, TraceFilterMenu } from "./trace-filter-menu"
import { TRACE_ROW_PX, TraceGroupView, traceRowHeight } from "./trace-row-and-group"
import { useTraceRevealRequest } from "./reveal-store"
import { newestFoldedRound } from "./round-groups"

function useNow(intervalMs: number): number {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(timer)
  }, [intervalMs])
  return now
}

function TraceView({ conversationId }: { conversationId: string }) {
  const _t = useT(NS)
  const conversations = useConversations()
  const snapshot = useConversation(conversationId)
  // 折起来的轮不带里面的调用，要另外取。会话的内容可能比面板晚到，跑完的一轮也会折起来，所以跟着最新那轮走。
  const newestFolded = React.useMemo(() => newestFoldedRound(snapshot.events), [snapshot.events])
  const requestedFor = React.useRef("")
  React.useEffect(() => {
    if (!newestFolded) return
    const first = requestedFor.current !== conversationId
    requestedFor.current = conversationId
    conversations.requestTraceEvents?.(conversationId, first ? undefined : { maxRounds: 1 })
  }, [conversations, conversationId, newestFolded])
  const entries = useContributions<TraceKindEntry>(TRACE_KINDS)
  const now = useNow(30_000)

  const groups = React.useMemo(() => buildTraceGroups(snapshot.events, entries), [snapshot.events, entries])
  const [query, setQuery] = React.useState("")
  const filter = React.useMemo(() => parseTraceFilter(query), [query])
  React.useEffect(() => {
    if (!isEmptyFilter(filter)) {
      conversations.requestTraceEvents?.(conversationId, { all: true })
    }
  }, [conversations, conversationId, filter])
  const visible = React.useMemo(() => filterTraceGroups(groups, filter), [groups, filter])
  const order = React.useMemo(
    () => visible.flatMap((group) => (group.head ? [group.head, ...group.rows] : group.rows)),
    [visible]
  )
  const allRows = React.useMemo(
    () => groups.flatMap((group) => (group.head ? [group.head, ...group.rows] : group.rows)),
    [groups]
  )

  const { types, statusCounts } = React.useMemo(
    () => computeTraceFilterFacets(groups, entries),
    [groups, entries]
  )

  const [follow, setFollow] = React.useState(true)
  const [pickedId, setPickedId] = React.useState<string | undefined>(undefined)
  // 从别处要求选中某一条（对话流里点了计划那一行）：停止跟随最新，选中它（滚动定位由下面的选中效果负责）。
  const reveal = useTraceRevealRequest()
  const handledReveal = React.useRef(0)
  React.useEffect(() => {
    if (!reveal || reveal.nonce === handledReveal.current || reveal.conversationId !== conversationId) return
    handledReveal.current = reveal.nonce
    setFollow(false)
    setPickedId(reveal.eventId)
  }, [reveal, conversationId])
  const tasks = React.useMemo(() => latestTasks(snapshot.events), [snapshot.events])
  const showTasks = follow && !snapshot.running && Boolean(tasks?.length)
  const selectedId = showTasks ? undefined : follow ? order[order.length - 1]?.id : pickedId
  const selectedRow =
    order.find((row) => row.id === selectedId) ?? allRows.find((row) => row.id === selectedId)
  const index = selectedRow ? order.indexOf(selectedRow) : -1
  // 选中的是一次计划调用：底栏换成任务清单（和空闲时那份同一个样子），显示这次调用之后的计划。
  const selectedPlanTasks = React.useMemo(
    () => (selectedRow?.event.kind === "plan" && selectedRow.event.planSteps?.length ? planTasks(selectedRow.event) : undefined),
    [selectedRow]
  )
  const [inspect, setInspect] = React.useState(false)

  const select = React.useCallback((id: string) => {
    setFollow(false)
    setPickedId(id)
  }, [])
  const inspectRow = React.useCallback((id: string) => {
    setFollow(false)
    setPickedId(id)
    setInspect(true)
  }, [])
  const step = (to: "prev" | "next" | "first" | "last") => {
    if (order.length === 0) return
    const from = index >= 0 ? index : order.length
    const next =
      to === "first"
        ? 0
        : to === "last"
          ? order.length - 1
          : Math.min(order.length - 1, Math.max(0, from + (to === "next" ? 1 : -1)))
    select(order[next]!.id)
  }

  const listRef = React.useRef<HTMLDivElement>(null)
  React.useLayoutEffect(() => {
    const list = listRef.current
    if (!list) return
    if (follow) {
      list.scrollTop = list.scrollHeight
      return
    }
    if (!selectedId) return
    const find = () => list.querySelector<HTMLElement>(`[data-trace-id="${CSS.escape(selectedId)}"]`)
    const el = find()
    if (el) {
      el.scrollIntoView({ block: "nearest" })
      return
    }
    const rowIdx = order.findIndex((row) => row.id === selectedId)
    if (rowIdx < 0) return
    list.scrollTop = Math.max(0, (rowIdx / Math.max(1, order.length)) * list.scrollHeight - list.clientHeight / 2)
    const timer = window.setTimeout(() => find()?.scrollIntoView({ block: "nearest" }), 120)
    return () => window.clearTimeout(timer)
  }, [follow, selectedId, order])

  const bodyRef = React.useRef<HTMLDivElement>(null)
  // 记住的高度在后端界面状态（L73）；拖的时候只改这一处，松手才写后端。
  const [savedHeight, setSavedHeight] = useUiState(TRACE_UI_STATE, DETAIL_HEIGHT_KEY, decodeDetailHeight)
  const [dragHeight, setDragHeight] = React.useState<number | null>(null)
  const paneHeight = dragHeight ?? savedHeight
  const clampHeight = (value: number) => {
    const total = bodyRef.current?.clientHeight ?? 0
    const max = total > 0 ? Math.max(DETAIL_MIN_HEIGHT, total - LIST_MIN_HEIGHT - 40) : value
    return Math.round(Math.min(Math.max(value, DETAIL_MIN_HEIGHT), max))
  }
  const resize = (delta: number) => setDragHeight((value) => clampHeight((value ?? savedHeight) + delta))
  const resizeEnd = () => {
    if (dragHeight !== null) setSavedHeight(() => dragHeight)
    setDragHeight(null)
  }

  const toolbarContext = React.useMemo<TraceToolbarContext>(() => ({ conversationId }), [conversationId])

  return (
    <div ref={bodyRef} className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-0.5 pr-2 pb-1.5 pl-2">
        <label className="mr-1 flex h-8 min-w-0 flex-1 items-center gap-2 rounded-lg border border-border bg-background px-2.5 focus-within:border-ring/60">
          <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <input
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Escape" && query) {
                event.stopPropagation()
                setQuery("")
              }
            }}
            placeholder={_t("search.placeholder")}
            className="min-w-0 flex-1 bg-transparent text-body text-foreground outline-none placeholder:text-muted-foreground/70"
          />
          {query ? (
            <Hint label={_t("action.clear")} side="top">
              <button
                type="button"
                aria-label={_t("action.clear")}
                onClick={() => setQuery("")}
                className="grid size-5 shrink-0 place-items-center rounded text-muted-foreground hover:text-foreground [&_svg]:size-3.5"
              >
                <XIcon />
              </button>
            </Hint>
          ) : null}
        </label>
        <TraceFilterMenu query={query} onQueryChange={setQuery} types={types} statusCounts={statusCounts} />
        <HeaderIconButton
          label={follow ? _t("follow.activeHint") : _t("follow.label")}
          pressed={follow}
          onClick={() => setFollow((value) => !value)}
          className={cn(follow && "bg-muted text-foreground")}
        >
          <PlayIcon />
        </HeaderIconButton>
        <Slot<TraceToolbarContext> id={TRACE_SLOTS.toolbar} context={toolbarContext} />
      </div>

      <div
        ref={listRef}
        role="listbox"
        aria-label={_t("list.aria")}
        tabIndex={0}
        onScroll={(event) => {
          if (event.currentTarget.scrollTop < 160) {
            conversations.requestTraceEvents?.(conversationId)
          }
        }}
        onKeyDown={(event) => {
          const keys: Record<string, "prev" | "next" | "first" | "last"> = {
            ArrowUp: "prev",
            ArrowDown: "next",
            Home: "first",
            End: "last",
          }
          const to = keys[event.key]
          if (!to) return
          event.preventDefault()
          step(to)
        }}
        className="min-h-0 flex-1 overflow-y-auto pb-1 outline-none"
      >
        {allRows.length === 0 ? (
          <EmptyState compact description={_t("empty.noCalls")} className="h-full" />
        ) : visible.length === 0 ? (
          <EmptyState
            compact
            description={_t("empty.noMatches")}
            action={
              <button type="button" onClick={() => setQuery("")} className="text-label text-info-ink hover:underline">
                {_t("action.clearFilter")}
              </button>
            }
          />
        ) : (
          <ChunkedRows
            items={visible}
            itemEstimate={(group) => group.rows.reduce((sum, row) => sum + traceRowHeight(row), group.head ? TRACE_ROW_PX : 0)}
            render={(group) => (
              <TraceGroupView
                key={group.id}
                group={group}
                selectedId={selectedId}
                now={now}
                onSelect={select}
                onInspect={inspectRow}
              />
            )}
          />
        )}
        {allRows.length > 0 && isEmptyFilter(filter) ? (
          <div className="flex h-[26px] items-center gap-2 pl-3 text-body text-muted-foreground">
            {snapshot.running ? (
              <>
                <LoaderCircleIcon className="size-3.5 shrink-0 animate-spin text-info-ink" />
                {_t("footer.running")}
              </>
            ) : (
              <>
                <MoonIcon className="size-3.5 shrink-0" />
                {_t("footer.waitingReply")}
              </>
            )}
          </div>
        ) : null}
      </div>

      {showTasks && tasks ? (
        <TaskPane tasks={tasks} height={paneHeight} onResize={resize} onResizeEnd={resizeEnd} />
      ) : selectedPlanTasks ? (
        <TaskPane tasks={selectedPlanTasks} height={paneHeight} onResize={resize} onResizeEnd={resizeEnd} />
      ) : selectedRow ? (
        <TraceDetailPane
          height={paneHeight}
          onResize={resize}
          onResizeEnd={resizeEnd}
          row={selectedRow}
          conversationId={conversationId}
          now={now}
          inspect={inspect}
          onInspectChange={setInspect}
          onStep={step}
          canPrev={index > 0}
          canNext={index >= 0 && index < order.length - 1}
        />
      ) : null}
    </div>
  )
}

export function TraceCompanionPanel() {
  const _t = useT(NS)
  const conversationId = useCurrentConversationId()
  const machine = useCurrentMachineName()
  return (
    <CompanionPanel
      header={{
        panelId: "trace",
        machine,
        title: _t("title"),
      }}
      scroll={false}
    >
      {conversationId ? (
        <TraceView key={conversationId} conversationId={conversationId} />
      ) : (
        <EmptyState compact description={_t("empty.openConversation")} className="h-full" />
      )}
    </CompanionPanel>
  )
}
