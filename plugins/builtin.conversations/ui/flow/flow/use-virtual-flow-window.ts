import * as React from "react"

import type { TopAnchor } from "../agent-conversation-flow/earlier-prefetch"
import {
  FLING_SETTLE_MS,
  isFlinging,
  pickRealRows,
} from "../agent-conversation-flow/fling-rows"
import {
  OVERSCAN_ENTER,
  OVERSCAN_EXIT,
  overscanForSide,
  retainedTrailingBase,
  windowTopFromAnchor,
} from "../agent-conversation-flow/flow-window"
import {
  type ConversationStatusTailState,
  estimateEventHeight,
  lastNonReadIndex,
  shouldAutoOpenEvent,
  STATUS_TAIL_RESERVE,
} from "../agent-conversation-flow/helpers"
import {
  adoptRowIndex,
  firstRowEndingAtOrAfter,
  firstRowStartingAfter,
  rowByKey,
} from "../agent-conversation-flow/row-index"
import {
  getEventRowKey,
  type AgentConversationFlowEvent,
} from "../agent-conversation-flow/types"

import { type FlowVirtualRow, SCROLL_MEMORY } from "./scroll-memory"
import type { RowPrediction } from "./use-row-height-predictor"

export function useVirtualFlowWindow({
  displayEvents,
  finalReplyIds,
  anchorEventIds,
  measuredHeights,
  parkedHeightsRef,
  predictionsRef,
  validPrediction,
  heightsVersion,
  rowWidth,
  measureEpoch,
  predictVersion,
  scrollRestoreKey,
  scrollWindowKey,
  scrollTop,
  windowHeight,
  bottomInset,
  topAnchorRef,
  windowTopShiftRef,
  lastUserScrollAtRef,
  scrollSpeedRef,
  scrollDirectionRef,
  fastScrollStreakRef,
  statusTail,
  footer,
  virtualRowsRef,
}: {
  displayEvents: AgentConversationFlowEvent[]
  finalReplyIds: ReadonlySet<string>
  anchorEventIds?: ReadonlySet<string>
  measuredHeights: Map<string, number>
  parkedHeightsRef: React.RefObject<Map<string, number>>
  predictionsRef: React.RefObject<WeakMap<AgentConversationFlowEvent, RowPrediction>>
  validPrediction: (record: RowPrediction | undefined) => RowPrediction | undefined
  heightsVersion: number
  rowWidth: number
  measureEpoch: number
  predictVersion: number
  scrollRestoreKey?: string
  scrollWindowKey: string | undefined | null
  scrollTop: number
  windowHeight: number
  bottomInset: number
  topAnchorRef: React.RefObject<TopAnchor | null>
  windowTopShiftRef: React.RefObject<{ amount: number; at: number }>
  lastUserScrollAtRef: React.RefObject<number>
  scrollSpeedRef: React.RefObject<number>
  scrollDirectionRef: React.RefObject<number>
  fastScrollStreakRef: React.RefObject<number>
  statusTail: ConversationStatusTailState | null
  footer?: React.ReactNode
  virtualRowsRef: React.MutableRefObject<FlowVirtualRow[]>
}) {
  const lastNonRead = React.useMemo(
    () => lastNonReadIndex(displayEvents),
    [displayEvents]
  )

  const virtualModel = React.useMemo(
    () =>
      displayEvents.reduce<{
        rows: FlowVirtualRow[]
        totalHeight: number
      }>(
        (model, event, index) => {
          const rowKey = getEventRowKey(event, index)
          const height =
            measuredHeights.get(rowKey) ??
            parkedHeightsRef.current.get(rowKey) ??
            validPrediction(predictionsRef.current.get(event))?.height ??
            estimateEventHeight(event)

          model.rows.push({
            event,
            rowKey,
            index,
            offset: model.totalHeight,
            height,
            autoOpen: shouldAutoOpenEvent(event, index, lastNonRead),
            showActions: finalReplyIds.has(event.id),
          })
          model.totalHeight += height

          return model
        },
        { rows: [], totalHeight: 0 }
      ),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      heightsVersion,
      measuredHeights,
      displayEvents,
      finalReplyIds,
      lastNonRead,
      rowWidth,
      measureEpoch,
      predictVersion,
    ]
  )

  const lastWindowTopRef = React.useRef(0)
  const fallbackWindowTop = (byScroll: number): number => {
    const shift = windowTopShiftRef.current
    const shifted =
      shift.amount !== 0 && performance.now() - shift.at <= 400
        ? byScroll + shift.amount
        : byScroll
    return Math.max(0, Math.max(lastWindowTopRef.current - windowHeight, shifted))
  }

  const retainedRowKeysRef = React.useRef<Set<string>>(new Set())
  const realRowKeysRef = React.useRef<ReadonlySet<string>>(new Set())
  const [, setUpgradeTick] = React.useState(0)

  const retainedRowKeys = retainedRowKeysRef.current
  const nextRetainedRowKeys = new Set<string>()

  const restoreMemory =
    scrollWindowKey !== scrollRestoreKey && scrollRestoreKey
      ? SCROLL_MEMORY.get(scrollRestoreKey)
      : undefined
  const restoreAnchorRow =
    restoreMemory?.anchor && !restoreMemory.atBottom
      ? rowByKey(virtualModel.rows, restoreMemory.anchor.rowKey)
      : undefined
  const windowScrollTop =
    scrollWindowKey === scrollRestoreKey
      ? scrollTop
      : restoreAnchorRow && restoreMemory?.anchor
        ? Math.max(0, restoreAnchorRow.offset - restoreMemory.anchor.delta)
        : restoreMemory && !restoreMemory.atBottom
          ? restoreMemory.top
          : Math.max(
              0,
              virtualModel.totalHeight + Math.max(0, bottomInset) - windowHeight
            )

  const anchorTop =
    scrollWindowKey === scrollRestoreKey
      ? windowTopFromAnchor(topAnchorRef.current, virtualModel.rows)
      : null
  const windowTop = anchorTop ?? fallbackWindowTop(windowScrollTop)
  lastWindowTopRef.current = windowTop

  const speed =
    performance.now() - lastUserScrollAtRef.current > FLING_SETTLE_MS
      ? 0
      : scrollSpeedRef.current
  const direction = scrollDirectionRef.current

  const marginsFor = (retained: boolean) => {
    const base = retained ? OVERSCAN_EXIT : OVERSCAN_ENTER
    const trailingBase = retained ? retainedTrailingBase(speed) : base
    return {
      above: overscanForSide({
        speed,
        toward: direction < 0,
        base: direction < 0 ? base : trailingBase,
      }),
      below: overscanForSide({
        speed,
        toward: direction > 0,
        base: direction > 0 ? base : trailingBase,
      }),
    }
  }
  const enterMargins = marginsFor(false)
  const retainedMargins = marginsFor(true)

  const visibleRows: FlowVirtualRow[] = []
  {
    const rows = virtualModel.rows
    const from = firstRowEndingAtOrAfter(
      rows,
      windowTop - Math.max(enterMargins.above, retainedMargins.above)
    )
    const to = firstRowStartingAfter(
      rows,
      windowTop +
        windowHeight +
        Math.max(enterMargins.below, retainedMargins.below)
    )
    for (let i = from; i < to; i++) {
      const row = rows[i]!
      const { above, below } = retainedRowKeys.has(row.rowKey)
        ? retainedMargins
        : enterMargins
      if (
        row.offset + row.height >= windowTop - above &&
        row.offset <= windowTop + windowHeight + below
      ) {
        nextRetainedRowKeys.add(row.rowKey)
        visibleRows.push(row)
      }
    }
  }
  retainedRowKeysRef.current = nextRetainedRowKeys

  const flinging = isFlinging({
    fastStreak: fastScrollStreakRef.current,
    sinceUserScrollMs: performance.now() - lastUserScrollAtRef.current,
  })
  const { real: realRowKeys, pending: pendingRealRows } = pickRealRows({
    rows: visibleRows,
    realBefore: realRowKeysRef.current,
    flinging,
    viewTop: windowTop,
    viewBottom: windowTop + windowHeight,
  })
  realRowKeysRef.current = realRowKeys

  React.useEffect(() => {
    if (flinging) {
      const timer = window.setTimeout(
        () => setUpgradeTick((n) => n + 1),
        FLING_SETTLE_MS
      )
      return () => window.clearTimeout(timer)
    }
    if (pendingRealRows > 0) {
      const frame = window.requestAnimationFrame(() =>
        setUpgradeTick((n) => n + 1)
      )
      return () => window.cancelAnimationFrame(frame)
    }
    return undefined
  })

  const statusTailReserve = statusTail ? STATUS_TAIL_RESERVE : 0
  const hasFooter = footer !== undefined && footer !== null && footer !== false
  const [footerHeight, setFooterHeight] = React.useState(0)
  const footerWrapRef = React.useRef<HTMLDivElement | null>(null)
  React.useLayoutEffect(() => {
    if (!hasFooter) {
      setFooterHeight(0)
      return undefined
    }
    const el = footerWrapRef.current
    if (!el) return undefined
    const measure = () => setFooterHeight(el.offsetHeight)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [hasFooter])

  const footerReserve = hasFooter ? footerHeight : 0
  const scrollHeight =
    virtualModel.totalHeight +
    Math.max(0, bottomInset) +
    statusTailReserve +
    footerReserve

  const modelEventsRef = React.useRef<{
    events: unknown
    rows: FlowVirtualRow[]
  } | null>(null)
  if (
    modelEventsRef.current?.events === displayEvents &&
    modelEventsRef.current.rows !== virtualModel.rows
  ) {
    adoptRowIndex(virtualModel.rows, modelEventsRef.current.rows)
  }
  modelEventsRef.current = { events: displayEvents, rows: virtualModel.rows }
  virtualRowsRef.current = virtualModel.rows

  const anchorRounds = React.useMemo(() => {
    const starts: number[] = []
    const ids: string[] = []
    const indexOf = new Map<string, number>()
    if (anchorEventIds && anchorEventIds.size > 0) {
      for (const row of virtualModel.rows) {
        if (!anchorEventIds.has(row.event.id)) continue
        indexOf.set(row.event.id, ids.length)
        starts.push(row.offset)
        ids.push(row.event.id)
      }
    }
    return { starts, ids, indexOf }
  }, [virtualModel.rows, anchorEventIds])

  return {
    virtualModel,
    visibleRows,
    realRowKeys,
    hasFooter,
    footerWrapRef,
    statusTailReserve,
    scrollHeight,
    anchorRounds,
  }
}
