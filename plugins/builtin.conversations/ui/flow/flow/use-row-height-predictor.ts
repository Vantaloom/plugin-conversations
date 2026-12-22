import * as React from "react"

import {
  notePendingRowResize,
  settlePendingRowResizes,
  type PendingRowResize,
} from "../agent-conversation-flow/above-viewport-adjust"
import { FLING_SETTLE_MS } from "../agent-conversation-flow/fling-rows"
import {
  OVERSCAN_ENTER,
  overscanForSide,
} from "../agent-conversation-flow/flow-window"
import { estimateEventHeight } from "../agent-conversation-flow/helpers"
import { getMarkdownBlocks } from "../agent-conversation-flow/markdown-blocks"
import {
  firstRowEndingAtOrAfter,
  firstRowStartingAfter,
  rowByKey,
} from "../agent-conversation-flow/row-index"
import {
  calibrateLineMetrics,
  CSS_LINE_METRICS,
} from "../agent-conversation-flow/row-layout/line-metrics"
import {
  debugListItems,
  markdownBlockBoxes,
} from "../agent-conversation-flow/row-layout/markdown-layout"
import {
  rowLayoutHeight,
  type RowLayoutContext,
} from "../agent-conversation-flow/row-layout/row-layout"
import {
  measureReady,
  measureVersion,
  onMeasureChange,
  PRETEXT_MEASURER,
} from "../agent-conversation-flow/row-layout/text-measure"
import {
  getEventRowKey,
  type AgentConversationFlowEvent,
  type AgentDeliverableContext,
  type SessionLink,
} from "../agent-conversation-flow/types"
import { type FlowRowEntry, pickFlowRow } from "../../modules/conversation-flow/extension-points"

import type { ExpandAnchorState } from "./use-flow-expansion"
import {
  type FlowVirtualRow,
  MAX_PARKED_ROW_HEIGHTS,
  SCROLL_MEMORY,
} from "./scroll-memory"
import { STRESS_PROBE } from "./stress-probe"

export type RowPrediction = {
  height: number | undefined
  exact: boolean
  width: number
  epoch: number
  openKey?: string
  open: boolean
  /** 算的时候会话链接 token 上的字（L55）：标题改了、轮次号到了，字一变这份预测就作废。 */
  links?: ReadonlyArray<readonly [SessionLink, string | null]>
}

const PREDICT_IDLE_SCREENS = 3
const PREDICT_IDLE_SLICE_MS = 5
const PREDICT_QUIET_MS = 300
const PREDICT_DISABLED = Boolean(STRESS_PROBE?.nopredict)
const ROW_GUTTER_PX = 44

const PREDICTION_LOG: Array<Record<string, unknown>> = []
const PREDICTION_STATS = {
  calls: 0,
  ms: 0,
  slowest: 0,
  slowestKey: "",
  widthChanges: 0,
  epochChanges: 0,
  lastWidth: 0,
  lastEpoch: -2,
}

export function useRowHeightPredictor({
  scrollRestoreKey,
  displayEvents,
  rowEntries,
  flowIdentity,
  deliverable,
  readOpen,
  viewportRef,
  contentRef,
  virtualRowsRef,
  shouldFollowBottomRef,
  expandAnchorRef,
  lastUserScrollAtRef,
  scrollSpeedRef,
  scrollDirectionRef,
  scrollTop,
  windowHeight,
  writeScrollTop,
  setScrollTop,
}: {
  scrollRestoreKey?: string
  displayEvents: AgentConversationFlowEvent[]
  rowEntries: readonly FlowRowEntry[]
  flowIdentity: unknown
  deliverable?: AgentDeliverableContext
  readOpen: (key: string, fallback: boolean) => boolean
  viewportRef: React.RefObject<HTMLDivElement | null>
  contentRef: React.RefObject<HTMLDivElement | null>
  virtualRowsRef: React.RefObject<FlowVirtualRow[]>
  shouldFollowBottomRef: React.MutableRefObject<boolean>
  expandAnchorRef: React.RefObject<ExpandAnchorState | null>
  lastUserScrollAtRef: React.RefObject<number>
  scrollSpeedRef: React.RefObject<number>
  scrollDirectionRef: React.RefObject<number>
  scrollTop: number
  windowHeight: number
  writeScrollTop: (viewport: HTMLElement, top: number) => void
  setScrollTop: React.Dispatch<React.SetStateAction<number>>
}) {
  const measuredHeightsRef = React.useRef<Map<string, number> | null>(null)
  if (measuredHeightsRef.current === null) {
    measuredHeightsRef.current = new Map(
      Object.entries(
        scrollRestoreKey ? (SCROLL_MEMORY.get(scrollRestoreKey)?.heights ?? {}) : {}
      )
    )
  }
  const measuredHeights = measuredHeightsRef.current
  const [heightsVersion, setHeightsVersion] = React.useState(0)
  const bumpHeights = React.useCallback(() => setHeightsVersion((v) => v + 1), [])

  const parkedHeightsRef = React.useRef<Map<string, number>>(new Map())
  React.useEffect(() => {
    const live = new Set(
      displayEvents.map((event, index) => getEventRowKey(event, index))
    )
    const parked = parkedHeightsRef.current
    for (const key of live) {
      parked.delete(key)
    }
    const heights = measuredHeightsRef.current!
    let moved = false
    for (const [key, height] of heights) {
      if (live.has(key)) continue
      heights.delete(key)
      parked.delete(key)
      parked.set(key, height)
      moved = true
    }
    if (!moved) return
    while (parked.size > MAX_PARKED_ROW_HEIGHTS) {
      const oldest = parked.keys().next().value
      if (oldest === undefined) break
      parked.delete(oldest)
    }
    bumpHeights()
  }, [displayEvents, bumpHeights])

  const predictionsRef = React.useRef(
    new WeakMap<AgentConversationFlowEvent, RowPrediction>()
  )
  const [measureEpoch, setMeasureEpoch] = React.useState(() =>
    measureReady() ? measureVersion() : -1
  )
  React.useEffect(() => onMeasureChange(() => setMeasureEpoch(measureVersion())), [])
  const [rowWidth, setRowWidth] = React.useState(0)

  const sessionLinks = deliverable?.sessionLinks
  const validPrediction = React.useCallback(
    (record: RowPrediction | undefined) =>
      record &&
      record.width === rowWidth &&
      record.epoch === measureEpoch &&
      (record.openKey === undefined ||
        readOpen(record.openKey, false) === record.open) &&
      (!record.links ||
        record.links.every(([link, label]) => sessionLinks?.label(link) === label))
        ? record
        : undefined,
    [measureEpoch, readOpen, rowWidth, sessionLinks]
  )

  const pendingRowResizesRef = React.useRef<Map<string, PendingRowResize>>(
    new Map()
  )

  const layoutContext = React.useMemo<RowLayoutContext>(
    () => ({
      width: rowWidth,
      header: Boolean(flowIdentity),
      hasDeliverable: Boolean(deliverable),
      sessionLabel: deliverable?.sessionLinks?.label,
      measurer: PRETEXT_MEASURER,
      metrics:
        measureEpoch >= 0 ? calibrateLineMetrics(measureEpoch) : CSS_LINE_METRICS,
      isOpen: (key) => readOpen(key, false),
    }),
    [rowWidth, flowIdentity, deliverable, readOpen, measureEpoch]
  )

  const predictRow = React.useCallback(
    (event: AgentConversationFlowEvent): RowPrediction => {
      // 记下这一行用到的会话链接 token 上的字：字变了（改名、轮次号到了）预测作废（validPrediction）。
      const links: Array<readonly [SessionLink, string | null]> = []
      const context: RowLayoutContext = sessionLinks
        ? {
            ...layoutContext,
            sessionLabel: (link) => {
              const label = sessionLinks.label(link)
              links.push([link, label])
              return label
            },
          }
        : layoutContext
      const result = rowLayoutHeight(
        pickFlowRow(rowEntries, event)?.id,
        event,
        context
      )
      const openKey = event.kind === "user" ? `${event.id}:full` : undefined
      return {
        height: result ? Math.ceil(result.height) : undefined,
        exact: result?.exact ?? false,
        width: layoutContext.width,
        epoch: measureEpoch,
        openKey,
        open: openKey ? readOpen(openKey, false) : false,
        ...(links.length > 0 ? { links } : {}),
      }
    },
    [rowEntries, layoutContext, measureEpoch, readOpen, sessionLinks]
  )

  const predictRows = React.useCallback(
    (
      rows: ReadonlyArray<FlowVirtualRow>,
      viewportTop: number,
      deadline: number,
      source = "render"
    ): { changed: boolean; done: boolean } => {
      const predictions = predictionsRef.current
      const parked = parkedHeightsRef.current
      const follow = shouldFollowBottomRef.current
      let changed = false
      for (const row of rows) {
        if (measuredHeights.has(row.rowKey) || parked.has(row.rowKey)) continue
        if (validPrediction(predictions.get(row.event))) continue
        if (performance.now() > deadline) return { changed, done: false }
        const startedAt = STRESS_PROBE ? performance.now() : 0
        const prediction = predictRow(row.event)
        if (STRESS_PROBE) {
          const spent = performance.now() - startedAt
          PREDICTION_STATS.calls += 1
          PREDICTION_STATS.ms += spent
          if (spent > PREDICTION_STATS.slowest) {
            PREDICTION_STATS.slowest = spent
            PREDICTION_STATS.slowestKey = row.rowKey
          }
        }
        predictions.set(row.event, prediction)
        if (
          prediction.height === undefined ||
          Math.abs(prediction.height - row.height) < 1
        ) {
          continue
        }
        changed = true
        const wholeAbove = row.offset + row.height <= viewportTop
        const straddle = !wholeAbove && row.offset < viewportTop
        if (STRESS_PROBE) {
          PREDICTION_LOG.push({
            t: Math.round(performance.now()),
            source,
            key: row.rowKey,
            from: row.height,
            to: prediction.height,
            offset: Math.round(row.offset),
            top: Math.round(viewportTop),
            wholeAbove,
            straddle,
            follow,
          })
        }
        if (!follow && (wholeAbove || straddle)) {
          notePendingRowResize(
            pendingRowResizesRef.current,
            row.rowKey,
            row.height,
            prediction.height,
            performance.now(),
            row.offset,
            straddle
          )
        }
      }
      return { changed, done: true }
    },
    [measuredHeights, predictRow, shouldFollowBottomRef, validPrediction]
  )

  const predictVersionRef = React.useRef(0)
  if (STRESS_PROBE) {
    if (PREDICTION_STATS.lastWidth !== rowWidth) PREDICTION_STATS.widthChanges += 1
    if (PREDICTION_STATS.lastEpoch !== measureEpoch) {
      PREDICTION_STATS.epochChanges += 1
    }
    PREDICTION_STATS.lastWidth = rowWidth
    PREDICTION_STATS.lastEpoch = measureEpoch
  }
  if (measureEpoch >= 0 && rowWidth > 0 && !PREDICT_DISABLED) {
    const rows = virtualRowsRef.current
    const moving =
      performance.now() - lastUserScrollAtRef.current <= FLING_SETTLE_MS
    const speedNow = moving ? scrollSpeedRef.current : 0
    const toward = scrollDirectionRef.current
    const above = Math.max(
      windowHeight,
      overscanForSide({
        speed: speedNow,
        toward: toward < 0,
        base: OVERSCAN_ENTER,
      }) + windowHeight
    )
    const below = Math.max(
      windowHeight,
      overscanForSide({
        speed: speedNow,
        toward: toward > 0,
        base: OVERSCAN_ENTER,
      }) + windowHeight
    )
    const from = firstRowEndingAtOrAfter(rows, scrollTop - above)
    const to = firstRowStartingAfter(rows, scrollTop + windowHeight + below)
    let missing = false
    for (let i = from; i < to && !missing; i++) {
      const row = rows[i]!
      missing =
        !measuredHeights.has(row.rowKey) &&
        !parkedHeightsRef.current.has(row.rowKey) &&
        !validPrediction(predictionsRef.current.get(row.event))
    }
    if (missing) {
      const ahead = 3 * Math.max(above, below)
      const batchFrom = firstRowEndingAtOrAfter(
        rows,
        scrollTop - above - (toward < 0 ? ahead : 0)
      )
      const batchTo = firstRowStartingAfter(
        rows,
        scrollTop + windowHeight + below + (toward > 0 ? ahead : 0)
      )
      if (
        predictRows(
          rows.slice(batchFrom, batchTo),
          scrollTop,
          Number.POSITIVE_INFINITY
        ).changed
      ) {
        predictVersionRef.current += 1
      }
    }
  }

  React.useLayoutEffect(() => {
    const pending = pendingRowResizesRef.current
    if (pending.size === 0) return
    const viewport = viewportRef.current
    if (!viewport || shouldFollowBottomRef.current) {
      pending.clear()
      return
    }
    const delta = settlePendingRowResizes(
      pending,
      (rowKey) => rowByKey(virtualRowsRef.current, rowKey)?.height,
      performance.now(),
      (rowKey, entry) => {
        if (entry.offset !== undefined) {
          return entry.straddle
            ? entry.offset < viewport.scrollTop
            : entry.offset + entry.from <= viewport.scrollTop
        }
        const row = rowByKey(virtualRowsRef.current, rowKey)
        return (
          row !== undefined && row.offset + entry.from <= viewport.scrollTop
        )
      }
    )
    if (Math.abs(delta) < 0.5) return
    const top = Math.max(0, viewport.scrollTop + delta)
    writeScrollTop(viewport, top)
    setScrollTop(top)
  })

  React.useLayoutEffect(() => {
    const content = contentRef.current
    if (!content) return undefined
    const gutter = flowIdentity ? ROW_GUTTER_PX : 0
    let last = -1
    const update = () => {
      const next = Math.max(0, content.getBoundingClientRect().width - gutter)
      if (next === last) return
      last = next
      setRowWidth(next)
    }
    update()
    const observer = new ResizeObserver(update)
    observer.observe(content)
    return () => observer.disconnect()
  }, [contentRef, flowIdentity])

  React.useEffect(() => {
    if (measureEpoch < 0 || rowWidth <= 0 || PREDICT_DISABLED) return undefined
    const idle: (
      callback: (deadline: { timeRemaining: () => number }) => void
    ) => number =
      typeof window.requestIdleCallback === "function"
        ? (callback) => window.requestIdleCallback(callback, { timeout: 2000 })
        : (callback) =>
            window.setTimeout(
              () => callback({ timeRemaining: () => PREDICT_IDLE_SLICE_MS }),
              60
            )
    const cancelIdle = (handle: number) =>
      typeof window.cancelIdleCallback === "function"
        ? window.cancelIdleCallback(handle)
        : window.clearTimeout(handle)
    let handle = 0
    let quietTimer = 0
    const work = (deadline: { timeRemaining: () => number }) => {
      handle = 0
      const viewport = viewportRef.current
      if (!viewport) return
      const sinceScroll = performance.now() - lastUserScrollAtRef.current
      if (sinceScroll < PREDICT_QUIET_MS) {
        quietTimer = window.setTimeout(() => {
          quietTimer = 0
          handle = idle(work)
        }, PREDICT_QUIET_MS - sinceScroll)
        return
      }
      const rows = virtualRowsRef.current
      const top = viewport.scrollTop
      const height = viewport.clientHeight
      const until =
        performance.now() +
        Math.min(
          PREDICT_IDLE_SLICE_MS,
          Math.max(1, deadline.timeRemaining() - 1)
        )
      let changed = false
      let done = true
      for (const screens of [1, PREDICT_IDLE_SCREENS]) {
        const from = firstRowEndingAtOrAfter(rows, top - screens * height)
        const to = firstRowStartingAfter(rows, top + height + screens * height)
        const result = predictRows(rows.slice(from, to), top, until, "idle")
        changed ||= result.changed
        if (!result.done) {
          done = false
          break
        }
      }
      if (changed) bumpHeights()
      else if (!done) handle = idle(work)
    }
    handle = idle(work)
    return () => {
      if (handle) cancelIdle(handle)
      if (quietTimer) window.clearTimeout(quietTimer)
    }
  })

  React.useEffect(() => {
    if (!STRESS_PROBE) return undefined
    const target = window as unknown as { __vtlFlowProbe?: unknown }
    target.__vtlFlowProbe = {
      predictionLog: () => PREDICTION_LOG.splice(0),
      predictionStats: () => ({ ...PREDICTION_STATS }),
      width: () => rowWidth,
      ready: () => measureEpoch >= 0,
      row: (id: string) => {
        const row =
          rowByKey(virtualRowsRef.current, id) ??
          virtualRowsRef.current.find((candidate) => candidate.event.id === id)
        if (!row) return null
        const entry = pickFlowRow(rowEntries, row.event)
        const result = rowLayoutHeight(entry?.id, row.event, layoutContext)
        return {
          kind: row.event.kind,
          entry: entry?.id ?? null,
          estimate: estimateEventHeight(row.event),
          predicted: result ? Math.ceil(result.height) : null,
          predictedRaw: result?.height ?? null,
          exact: result?.exact ?? null,
          model: row.height,
          text: (row.event.title ?? "").slice(0, 120),
        }
      },
      blocks: (id: string) => {
        const row =
          rowByKey(virtualRowsRef.current, id) ??
          virtualRowsRef.current.find((candidate) => candidate.event.id === id)
        if (!row) return null
        const text = row.event.detail
          ? `${row.event.title}\n\n${row.event.detail}`
          : row.event.title
        return markdownBlockBoxes(
          getMarkdownBlocks(text ?? ""),
          layoutContext.width,
          { ...layoutContext, containerMt: 4 }
        )
      },
      listItems: (id: string) => {
        const row =
          rowByKey(virtualRowsRef.current, id) ??
          virtualRowsRef.current.find((candidate) => candidate.event.id === id)
        if (!row) return null
        const text = row.event.detail
          ? `${row.event.title}\n\n${row.event.detail}`
          : row.event.title
        return debugListItems(
          getMarkdownBlocks(text ?? ""),
          layoutContext.width,
          { ...layoutContext, containerMt: 4 }
        )
      },
    }
    return () => {
      delete target.__vtlFlowProbe
    }
  }, [rowWidth, measureEpoch, rowEntries, layoutContext, virtualRowsRef])

  const recordHeight = React.useCallback(
    (rowKey: string, height: number) => {
      const viewport = viewportRef.current
      const anchor = expandAnchorRef.current
      if (viewport && !shouldFollowBottomRef.current) {
        const row = rowByKey(virtualRowsRef.current, rowKey)
        const firstMeasure =
          !measuredHeightsRef.current!.has(rowKey) &&
          !parkedHeightsRef.current.has(rowKey)
        const wholeAbove =
          row !== undefined && row.offset + row.height <= viewport.scrollTop
        const straddle =
          row !== undefined &&
          !wholeAbove &&
          firstMeasure &&
          row.offset < viewport.scrollTop
        if (row && (wholeAbove || straddle) && (!anchor || anchor.rowKey !== rowKey)) {
          notePendingRowResize(
            pendingRowResizesRef.current,
            rowKey,
            row.height,
            height,
            performance.now(),
            row.offset,
            straddle
          )
        }
      }

      const heights = measuredHeightsRef.current!
      if (Math.abs((heights.get(rowKey) ?? 0) - height) < 1) {
        return
      }
      heights.set(rowKey, height)
      bumpHeights()
    },
    [
      bumpHeights,
      expandAnchorRef,
      shouldFollowBottomRef,
      viewportRef,
      virtualRowsRef,
    ]
  )

  return {
    measuredHeightsRef,
    measuredHeights,
    parkedHeightsRef,
    predictionsRef,
    heightsVersion,
    bumpHeights,
    rowWidth,
    measureEpoch,
    predictVersion: predictVersionRef.current,
    validPrediction,
    recordHeight,
  }
}
