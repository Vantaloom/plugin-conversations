import * as React from "react"
import { flushSync } from "react-dom"

import { ownScrollDelta } from "../agent-conversation-flow/above-viewport-adjust"
import {
  findTopAnchor,
  scrollTopForAnchor,
  shouldPrefetchEarlier,
  upwardVelocity,
  type ScrollSample,
  type TopAnchor,
} from "../agent-conversation-flow/earlier-prefetch"
import {
  FLING_SETTLE_MS,
  isFastScroll,
} from "../agent-conversation-flow/fling-rows"
import {
  decayedSpeed,
  isOwnScrollWrite,
  isShrinkClamp,
} from "../agent-conversation-flow/flow-window"
import type { ConversationStatusTailState } from "../agent-conversation-flow/helpers"
import {
  settlePendingJump,
  type PendingJump,
} from "../agent-conversation-flow/pending-jump"
import { rowByKey } from "../agent-conversation-flow/row-index"
import { contentBottomScrollTop } from "../agent-conversation-flow/tail-overscroll"
import type { AgentConversationFlowEvent } from "../agent-conversation-flow/types"

import type { FlowVirtualRow } from "./scroll-memory"
import {
  type ExpandAnchorState,
  USER_EXPAND_INTENT_MS,
} from "./use-flow-expansion"

export function useFlowScrollSync({
  viewportRef,
  virtualRowsRef,
  virtualModel,
  displayEvents,
  renderedEventCount,
  bottomInset,
  viewportHeight,
  statusTail,
  scrollHeight,
  hasEarlier,
  loadingEarlier,
  onLoadEarlier,
  hasMore,
  loadingLater,
  laterRef,
  overscrollRef,
  shouldFollowBottomRef,
  topAnchorRef,
  windowTopShiftRef,
  ownWriteRef,
  ownScrollDebtRef,
  scrollSpeedRef,
  lastScrollTopRef,
  lastScrollHeightRef,
  scrollDirectionRef,
  lastUserScrollAtRef,
  fastScrollStreakRef,
  pendingRestoreRef,
  pendingAnchorRestoreRef,
  pendingJumpRef,
  jumpHoldRef,
  expandAnchorRef,
  expandAnchorTimerRef,
  lastUserIntentAtRef,
  contentTopCacheRef,
  releaseExpandAnchor,
  landOnEvent,
  measureContentTop,
  writeScrollTop,
  setScrollTop,
  reportActiveEvent,
  reportAtBottom,
  rememberScroll,
}: {
  viewportRef: React.RefObject<HTMLDivElement | null>
  virtualRowsRef: React.RefObject<FlowVirtualRow[]>
  virtualModel: { rows: FlowVirtualRow[]; totalHeight: number }
  displayEvents: AgentConversationFlowEvent[]
  renderedEventCount: number
  bottomInset: number
  viewportHeight: number
  statusTail: ConversationStatusTailState | null
  scrollHeight: number
  hasEarlier?: boolean
  loadingEarlier?: boolean
  onLoadEarlier?: (reason?: { userInitiated: boolean }) => void
  hasMore?: boolean
  loadingLater?: boolean
  laterRef: React.RefObject<{
    hasMore?: boolean
    loadingLater?: boolean
    onLoadLater?: () => void
  }>
  overscrollRef: React.RefObject<number>
  shouldFollowBottomRef: React.MutableRefObject<boolean>
  topAnchorRef: React.MutableRefObject<TopAnchor | null>
  windowTopShiftRef: React.MutableRefObject<{ amount: number; at: number }>
  ownWriteRef: React.RefObject<{ value: number; at: number }>
  ownScrollDebtRef: React.MutableRefObject<number>
  scrollSpeedRef: React.MutableRefObject<number>
  lastScrollTopRef: React.MutableRefObject<number>
  lastScrollHeightRef: React.MutableRefObject<number>
  scrollDirectionRef: React.MutableRefObject<number>
  lastUserScrollAtRef: React.MutableRefObject<number>
  fastScrollStreakRef: React.MutableRefObject<number>
  pendingRestoreRef: React.MutableRefObject<number | null>
  pendingAnchorRestoreRef: React.MutableRefObject<TopAnchor | null>
  pendingJumpRef: React.MutableRefObject<PendingJump | null>
  jumpHoldRef: React.MutableRefObject<boolean>
  expandAnchorRef: React.MutableRefObject<ExpandAnchorState | null>
  expandAnchorTimerRef: React.MutableRefObject<number | null>
  lastUserIntentAtRef: React.RefObject<number>
  contentTopCacheRef: React.MutableRefObject<number>
  releaseExpandAnchor: () => void
  landOnEvent: (eventId: string, at?: "top" | "reading") => boolean
  measureContentTop: () => number
  writeScrollTop: (viewport: HTMLElement, top: number) => void
  setScrollTop: React.Dispatch<React.SetStateAction<number>>
  reportActiveEvent: () => void
  reportAtBottom: () => void
  rememberScroll: (full?: boolean) => void
}) {
  function lookedLikeOwnWrite(top: number): boolean {
    const own = ownWriteRef.current
    return isOwnScrollWrite({
      current: top,
      written: own.value,
      sinceWriteMs: performance.now() - own.at,
      windowMs: 250,
    })
  }

  const prevFirstEventIdRef = React.useRef<string | undefined>(undefined)
  const prevTotalHeightRef = React.useRef(0)
  const prevContentTopRef = React.useRef<number | null>(null)

  React.useLayoutEffect(() => {
    const viewport = viewportRef.current
    const firstId = displayEvents[0]?.id
    const prevFirstId = prevFirstEventIdRef.current
    const prevTotalHeight = prevTotalHeightRef.current
    const contentTop = measureContentTop()
    const prevContentTop = prevContentTopRef.current

    const prepended =
      prevFirstId !== undefined &&
      firstId !== prevFirstId &&
      displayEvents.some((event) => event.id === prevFirstId)
    const contentTopMoved =
      prevContentTop !== null && Math.abs(contentTop - prevContentTop) >= 1

    if (
      viewport &&
      (prepended || contentTopMoved) &&
      !shouldFollowBottomRef.current
    ) {
      const anchor = topAnchorRef.current
      const anchored = anchor
        ? scrollTopForAnchor(virtualModel.rows, anchor, contentTop)
        : null
      if (anchored !== null) {
        writeScrollTop(viewport, anchored)
        setScrollTop(viewport.scrollTop)
      } else if (prepended) {
        const grewBy = virtualModel.totalHeight - prevTotalHeight
        if (grewBy > 0) {
          windowTopShiftRef.current = { amount: grewBy, at: performance.now() }
          const top = viewport.scrollTop + grewBy
          writeScrollTop(viewport, top)
          setScrollTop(top)
        }
      }
    }

    prevFirstEventIdRef.current = firstId
    prevTotalHeightRef.current = virtualModel.totalHeight
    prevContentTopRef.current = contentTop
  }, [
    displayEvents,
    virtualModel.totalHeight,
    virtualModel.rows,
    hasEarlier,
    measureContentTop,
    setScrollTop,
    shouldFollowBottomRef,
    topAnchorRef,
    viewportRef,
    windowTopShiftRef,
    writeScrollTop,
  ])

  const followSnapshotRef = React.useRef<{
    bottomInset: number
    rowCount: number
    viewportHeight: number
    hasStatusTail: boolean
    scrollHeight: number
    lastRowKey?: string
    lastRowHeight: number
  } | null>(null)

  React.useLayoutEffect(() => {
    const viewport = viewportRef.current
    const rows = virtualRowsRef.current
    const lastRow = rows.length > 0 ? rows[rows.length - 1] : undefined
    const snapshot = {
      bottomInset,
      rowCount: renderedEventCount,
      viewportHeight,
      hasStatusTail: Boolean(statusTail),
      scrollHeight,
      lastRowKey: lastRow?.rowKey,
      lastRowHeight: lastRow?.height ?? 0,
    }
    const prev = followSnapshotRef.current
    followSnapshotRef.current = snapshot

    if (pendingRestoreRef.current !== null && viewport && rows.length > 0) {
      const maxScroll = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
      const anchor = pendingAnchorRestoreRef.current
      const anchored = anchor
        ? scrollTopForAnchor(rows, anchor, measureContentTop())
        : null
      writeScrollTop(
        viewport,
        Math.min(anchored ?? pendingRestoreRef.current, maxScroll)
      )
      pendingRestoreRef.current = null
      pendingAnchorRestoreRef.current = null
      setScrollTop(viewport.scrollTop)
      reportActiveEvent()
      reportAtBottom()
      return
    }

    const pendingJump = pendingJumpRef.current
    const jumpVerdict = settlePendingJump(
      pendingJump,
      (eventId) => rows.some((entry) => entry.event.id === eventId),
      Date.now()
    )
    if (jumpVerdict === "expire") {
      pendingJumpRef.current = null
    } else if (jumpVerdict === "land" && pendingJump) {
      pendingJumpRef.current = null
      landOnEvent(pendingJump.eventId, pendingJump.at)
    }

    const anchor = expandAnchorRef.current
    if (anchor && viewport) {
      if (Date.now() <= anchor.expiresAt) {
        const anchorRow = rowByKey(rows, anchor.rowKey)
        if (anchorRow) {
          const maxScroll = Math.max(
            0,
            viewport.scrollHeight - viewport.clientHeight
          )
          const next = Math.min(
            Math.max(0, anchorRow.offset - anchor.viewportOffset),
            maxScroll
          )
          if (Math.abs(viewport.scrollTop - next) >= 0.5) {
            writeScrollTop(viewport, next)
          }
          setScrollTop(viewport.scrollTop)
        }
        reportActiveEvent()
        reportAtBottom()
        return
      }
      expandAnchorRef.current = null
    }

    if (!viewport || !renderedEventCount || !shouldFollowBottomRef.current) {
      reportActiveEvent()
      reportAtBottom()
      return
    }

    if (
      Date.now() - lastUserIntentAtRef.current <= USER_EXPAND_INTENT_MS &&
      prev &&
      prev.bottomInset === snapshot.bottomInset &&
      prev.rowCount === snapshot.rowCount &&
      prev.viewportHeight === snapshot.viewportHeight &&
      prev.hasStatusTail === snapshot.hasStatusTail &&
      prev.lastRowKey === snapshot.lastRowKey &&
      prev.lastRowHeight === snapshot.lastRowHeight &&
      prev.scrollHeight !== snapshot.scrollHeight
    ) {
      updateScrollState()
      return
    }

    writeScrollTop(
      viewport,
      Math.max(
        viewport.scrollTop,
        contentBottomScrollTop(
          viewport.scrollHeight,
          viewport.clientHeight,
          overscrollRef.current
        )
      )
    )
    setScrollTop(viewport.scrollTop)
    reportActiveEvent()
    reportAtBottom()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    bottomInset,
    renderedEventCount,
    scrollHeight,
    viewportHeight,
    statusTail,
    reportActiveEvent,
    reportAtBottom,
    measureContentTop,
    landOnEvent,
    writeScrollTop,
  ])

  const earlierRef = React.useRef({ hasEarlier, loadingEarlier, onLoadEarlier })
  earlierRef.current = { hasEarlier, loadingEarlier, onLoadEarlier }
  const scrollSampleRef = React.useRef<ScrollSample | null>(null)
  const scrollVelocityRef = React.useRef(0)
  const earlierRequestedAtRef = React.useRef(0)
  const laterRequestedAtRef = React.useRef(0)

  const maybePrefetchEarlier = React.useCallback(
    (userInitiated = false) => {
      const viewport = viewportRef.current
      const { hasEarlier: more, loadingEarlier: busy, onLoadEarlier: load } =
        earlierRef.current
      if (!viewport || !more || busy || !load) return
      if (Date.now() - earlierRequestedAtRef.current < 1500) return
      if (
        !shouldPrefetchEarlier({
          scrollTop: viewport.scrollTop,
          viewportHeight: viewport.clientHeight,
          velocity: scrollVelocityRef.current,
        })
      ) {
        return
      }
      earlierRequestedAtRef.current = Date.now()
      load({ userInitiated })
    },
    [viewportRef]
  )

  const maybePrefetchLater = React.useCallback(() => {
    const viewport = viewportRef.current
    const { hasMore: more, loadingLater: busy, onLoadLater: load } =
      laterRef.current
    if (!viewport || !more || busy || !load) return
    if (Date.now() - laterRequestedAtRef.current < 1200) return
    const distanceToBottom =
      viewport.scrollHeight -
      overscrollRef.current -
      viewport.scrollTop -
      viewport.clientHeight
    if (distanceToBottom <= Math.max(480, viewport.clientHeight * 1.5)) {
      laterRequestedAtRef.current = Date.now()
      load()
    }
  }, [laterRef, overscrollRef, viewportRef])

  const handleWheelForEarlier = React.useCallback(
    (event: React.WheelEvent<HTMLDivElement>) => {
      pendingJumpRef.current = null
      if (jumpHoldRef.current) {
        if (expandAnchorTimerRef.current !== null) {
          window.clearTimeout(expandAnchorTimerRef.current)
          expandAnchorTimerRef.current = null
        }
        releaseExpandAnchor()
      }
      const viewport = viewportRef.current
      if (!viewport) return
      if (event.deltaY < 0 && viewport.scrollTop <= 8) {
        maybePrefetchEarlier(true)
      } else if (event.deltaY > 0) {
        maybePrefetchLater()
      }
    },
    [
      expandAnchorTimerRef,
      jumpHoldRef,
      maybePrefetchEarlier,
      maybePrefetchLater,
      pendingJumpRef,
      releaseExpandAnchor,
      viewportRef,
    ]
  )

  const noteScrollForEarlier = React.useCallback(
    (top: number) => {
      const sample = { top, at: performance.now() }
      scrollVelocityRef.current = upwardVelocity(scrollSampleRef.current, sample)
      scrollSampleRef.current = sample
      topAnchorRef.current = findTopAnchor(
        virtualRowsRef.current,
        top,
        measureContentTop()
      )
      maybePrefetchEarlier(scrollVelocityRef.current > 0)
      if (scrollDirectionRef.current >= 0) {
        maybePrefetchLater()
      }
    },
    [
      maybePrefetchEarlier,
      maybePrefetchLater,
      measureContentTop,
      scrollDirectionRef,
      topAnchorRef,
      virtualRowsRef,
    ]
  )

  React.useEffect(() => {
    if (loadingEarlier) return undefined
    earlierRequestedAtRef.current = 0
    const frame = window.requestAnimationFrame(() => maybePrefetchEarlier(false))
    return () => window.cancelAnimationFrame(frame)
  }, [loadingEarlier, hasEarlier, maybePrefetchEarlier])

  React.useEffect(() => {
    if (loadingLater) return undefined
    laterRequestedAtRef.current = 0
    const frame = window.requestAnimationFrame(() => maybePrefetchLater())
    return () => window.cancelAnimationFrame(frame)
  }, [loadingLater, hasMore, maybePrefetchLater])

  const inFlushSyncRef = React.useRef(false)
  function updateScrollState(syncWindow?: unknown) {
    const viewport = viewportRef.current
    if (!viewport) return
    const delta = viewport.scrollTop - lastScrollTopRef.current
    const ownDebt = ownScrollDebtRef.current
    let userDelta = delta
    if (ownDebt !== 0) {
      userDelta = delta - ownScrollDelta({ delta, ownDelta: ownDebt })
      ownScrollDebtRef.current = 0
    }
    const clampedByShrink = isShrinkClamp({
      delta: userDelta,
      scrollHeightBefore: lastScrollHeightRef.current,
      scrollHeightAfter: viewport.scrollHeight,
      scrollTop: viewport.scrollTop,
      clientHeight: viewport.clientHeight,
      overscroll: overscrollRef.current,
    })
    if (clampedByShrink) {
      userDelta = 0
      scrollSampleRef.current = {
        top: viewport.scrollTop,
        at: performance.now(),
      }
    }
    scrollSpeedRef.current = decayedSpeed(scrollSpeedRef.current, userDelta)
    if (Math.abs(userDelta) > 0.5) {
      scrollDirectionRef.current = userDelta > 0 ? 1 : -1
      const at = performance.now()
      fastScrollStreakRef.current =
        isFastScroll(userDelta, viewport.clientHeight) &&
        at - lastUserScrollAtRef.current < FLING_SETTLE_MS
          ? fastScrollStreakRef.current + 1
          : isFastScroll(userDelta, viewport.clientHeight)
            ? 1
            : 0
      lastUserScrollAtRef.current = at
    }
    lastScrollTopRef.current = viewport.scrollTop
    lastScrollHeightRef.current = viewport.scrollHeight
    const own = lookedLikeOwnWrite(viewport.scrollTop)
    if (!expandAnchorRef.current && !own) {
      const distanceToBottom =
        viewport.scrollHeight -
        overscrollRef.current -
        viewport.scrollTop -
        viewport.clientHeight
      shouldFollowBottomRef.current = !hasMore && distanceToBottom < 96
    }
    noteScrollForEarlier(viewport.scrollTop)
    if (
      syncWindow &&
      !inFlushSyncRef.current &&
      Math.abs(userDelta) > viewport.clientHeight
    ) {
      inFlushSyncRef.current = true
      try {
        flushSync(() => setScrollTop(viewport.scrollTop))
      } finally {
        inFlushSyncRef.current = false
      }
    } else {
      setScrollTop(viewport.scrollTop)
    }
    reportActiveEvent()
    reportAtBottom()
    rememberScroll()
  }

  React.useLayoutEffect(() => {
    const viewport = viewportRef.current
    if (!viewport) return
    const contentTop = measureContentTop()
    contentTopCacheRef.current = contentTop
    topAnchorRef.current = findTopAnchor(
      virtualRowsRef.current,
      viewport.scrollTop,
      contentTop
    )
  })

  return {
    updateScrollState,
    handleWheelForEarlier,
  }
}
