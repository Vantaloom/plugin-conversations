import * as React from "react"

import {
  findTopAnchor,
  type TopAnchor,
} from "../agent-conversation-flow/earlier-prefetch"
import { rowByKey } from "../agent-conversation-flow/row-index"
import {
  cubicBezierEase,
  parseCubicBezier,
} from "../agent-conversation-flow/tail-overscroll"
import type { AgentConversationFlowEvent } from "../agent-conversation-flow/types"

export type FlowVirtualRow = {
  event: AgentConversationFlowEvent
  rowKey: string
  index: number
  offset: number
  height: number
  autoOpen: boolean
  showActions: boolean
}

export type FlowScrollMemory = {
  top: number
  atBottom: boolean
  anchor?: TopAnchor & { eventIds: string[] }
  heights?: Record<string, number>
}

export const SCROLL_MEMORY = new Map<string, FlowScrollMemory>()
export const SCROLL_MEMORY_LIMIT = 64
export const MAX_PARKED_ROW_HEIGHTS = 20000

export function readMotionDurationMs(name: string, fallback: number): number {
  if (typeof window === "undefined") return fallback
  const raw = getComputedStyle(document.documentElement)
    .getPropertyValue(name)
    .trim()
  const value = Number.parseFloat(raw)
  if (!Number.isFinite(value)) return fallback
  return raw.endsWith("ms") ? value : raw.endsWith("s") ? value * 1000 : fallback
}

export function readMotionEase(name: string): (x: number) => number {
  const raw =
    typeof window === "undefined"
      ? ""
      : getComputedStyle(document.documentElement).getPropertyValue(name)
  return cubicBezierEase(parseCubicBezier(raw) ?? [0.2, 0, 0, 1])
}

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    Boolean(window.matchMedia?.("(prefers-reduced-motion: reduce)").matches)
  )
}

export function rawEventIdsOf(event: AgentConversationFlowEvent): string[] {
  const ids: string[] = []
  const walk = (entry: AgentConversationFlowEvent) => {
    if (entry.groupedEvents?.length) {
      for (const child of entry.groupedEvents) walk(child)
    } else if (entry.id) {
      ids.push(entry.id)
    }
  }
  walk(event)
  return ids
}

export function anchorRowKeyForRowId(
  rows: ReadonlyArray<{ rowKey: string; event: AgentConversationFlowEvent }>,
  rowId: string
): string | undefined {
  for (const row of rows) {
    if (rowId === row.rowKey || rowId.startsWith(`${row.rowKey}:`)) {
      return row.rowKey
    }
  }
  const inSubtree = (event: AgentConversationFlowEvent): boolean =>
    rowId === event.id ||
    rowId.startsWith(`${event.id}:`) ||
    (event.groupedEvents ?? []).some(inSubtree)
  for (const row of rows) {
    if ((row.event.groupedEvents ?? []).some(inSubtree)) {
      return row.rowKey
    }
  }
  return undefined
}

export function useTailOverscroll(
  tailOverscroll: number | undefined,
  viewportRef: React.RefObject<HTMLDivElement | null>,
  writeScrollTop: (viewport: HTMLElement, top: number) => void
) {
  const [shownOverscroll, setShownOverscroll] = React.useState(0)
  const overscrollRef = React.useRef(0)
  overscrollRef.current = shownOverscroll
  const overscrollReleaseRef = React.useRef<number | null>(null)

  React.useLayoutEffect(() => {
    const next = Math.max(0, Math.round(tailOverscroll ?? 0))
    if (overscrollReleaseRef.current !== null) {
      window.cancelAnimationFrame(overscrollReleaseRef.current)
      overscrollReleaseRef.current = null
    }
    const shown = overscrollRef.current
    if (next >= shown) {
      if (next !== shown) setShownOverscroll(next)
      return
    }
    const viewport = viewportRef.current
    const target = viewport
      ? Math.max(0, viewport.scrollHeight - (shown - next) - viewport.clientHeight)
      : 0
    const from = viewport?.scrollTop ?? 0
    if (!viewport || from <= target + 0.5 || prefersReducedMotion()) {
      if (viewport && from > target) writeScrollTop(viewport, target)
      setShownOverscroll(next)
      return
    }
    const duration = readMotionDurationMs("--motion-duration-enter", 250)
    const ease = readMotionEase("--motion-ease-standard")
    let start: number | null = null
    const step = (now: number) => {
      start ??= now
      const progress = Math.min(1, (now - start) / duration)
      writeScrollTop(viewport, from + (target - from) * ease(progress))
      if (progress < 1) {
        overscrollReleaseRef.current = window.requestAnimationFrame(step)
        return
      }
      overscrollReleaseRef.current = null
      setShownOverscroll(next)
    }
    overscrollReleaseRef.current = window.requestAnimationFrame(step)
  }, [tailOverscroll, viewportRef, writeScrollTop])

  React.useEffect(
    () => () => {
      if (overscrollReleaseRef.current !== null) {
        window.cancelAnimationFrame(overscrollReleaseRef.current)
      }
    },
    []
  )

  return { shownOverscroll, overscrollRef }
}

export function useFlowScrollMemory({
  scrollRestoreKey,
  viewportRef,
  virtualRowsRef,
  measuredHeightsRef,
  shouldFollowBottomRef,
  lastAtBottomRef,
  measureContentTop,
  bumpHeights,
}: {
  scrollRestoreKey?: string
  viewportRef: React.RefObject<HTMLDivElement | null>
  virtualRowsRef: React.RefObject<FlowVirtualRow[]>
  measuredHeightsRef: React.RefObject<Map<string, number> | null>
  shouldFollowBottomRef: React.MutableRefObject<boolean>
  lastAtBottomRef: React.MutableRefObject<boolean | null>
  measureContentTop: () => number
  bumpHeights: () => void
}) {
  const restoreKeyRef = React.useRef<string | undefined>(undefined)
  const pendingRestoreRef = React.useRef<number | null>(null)
  const pendingAnchorRestoreRef = React.useRef<TopAnchor | null>(null)
  const [scrollWindowKey, setScrollWindowKey] = React.useState<
    string | undefined | null
  >(null)
  const anchorIdsCacheRef = React.useRef<{ rowKey: string; ids: string[] } | null>(
    null
  )

  const rememberScroll = React.useCallback(
    (full = false) => {
      const key = restoreKeyRef.current
      const viewport = viewportRef.current
      if (!key || !viewport) return
      const anchor = findTopAnchor(
        virtualRowsRef.current,
        viewport.scrollTop,
        measureContentTop()
      )
      const anchorRow = anchor
        ? rowByKey(virtualRowsRef.current, anchor.rowKey)
        : undefined
      let eventIds: string[] | undefined
      if (anchor && anchorRow) {
        const cached = anchorIdsCacheRef.current
        eventIds =
          cached && cached.rowKey === anchor.rowKey
            ? cached.ids
            : rawEventIdsOf(anchorRow.event)
        anchorIdsCacheRef.current = { rowKey: anchor.rowKey, ids: eventIds }
      }
      const previous = SCROLL_MEMORY.get(key)
      SCROLL_MEMORY.delete(key)
      SCROLL_MEMORY.set(key, {
        top: viewport.scrollTop,
        atBottom: shouldFollowBottomRef.current,
        anchor: anchor && eventIds ? { ...anchor, eventIds } : undefined,
        heights: full
          ? Object.fromEntries(measuredHeightsRef.current!)
          : previous?.heights,
      })
      if (SCROLL_MEMORY.size > SCROLL_MEMORY_LIMIT) {
        const oldest = SCROLL_MEMORY.keys().next().value
        if (oldest !== undefined) SCROLL_MEMORY.delete(oldest)
      }
    },
    [
      measureContentTop,
      measuredHeightsRef,
      shouldFollowBottomRef,
      viewportRef,
      virtualRowsRef,
    ]
  )

  React.useLayoutEffect(() => {
    setScrollWindowKey(scrollRestoreKey)
    if (restoreKeyRef.current === scrollRestoreKey) {
      return
    }
    rememberScroll(true)
    restoreKeyRef.current = scrollRestoreKey
    const remembered = scrollRestoreKey
      ? SCROLL_MEMORY.get(scrollRestoreKey)
      : undefined
    if (remembered && !remembered.atBottom) {
      pendingRestoreRef.current = remembered.top
      pendingAnchorRestoreRef.current = remembered.anchor ?? null
      shouldFollowBottomRef.current = false
    } else {
      pendingRestoreRef.current = null
      pendingAnchorRestoreRef.current = null
      shouldFollowBottomRef.current = true
    }
    if (remembered?.heights && Object.keys(remembered.heights).length > 0) {
      const current = measuredHeightsRef.current!
      for (const [key, height] of Object.entries(remembered.heights)) {
        if (!current.has(key)) current.set(key, height)
      }
      bumpHeights()
    }
    lastAtBottomRef.current = null
  }, [
    bumpHeights,
    lastAtBottomRef,
    measuredHeightsRef,
    rememberScroll,
    scrollRestoreKey,
    shouldFollowBottomRef,
  ])

  React.useEffect(() => () => rememberScroll(true), [rememberScroll])

  return {
    scrollWindowKey,
    pendingRestoreRef,
    pendingAnchorRestoreRef,
    rememberScroll,
  }
}
