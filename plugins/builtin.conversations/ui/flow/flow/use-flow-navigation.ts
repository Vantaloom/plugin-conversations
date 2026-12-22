import * as React from "react"

import {
  startPendingJump,
  type PendingJump,
} from "../agent-conversation-flow/pending-jump"
import {
  guardRoundDirection,
  readingLine,
  roundAtLine,
} from "../agent-conversation-flow/reading-line"
import { firstRowEndingAfter } from "../agent-conversation-flow/row-index"
import { contentBottomScrollTop } from "../agent-conversation-flow/tail-overscroll"
import type { AgentConversationFlowHandle } from "../agent-conversation-flow/types"

import type { FlowVirtualRow } from "./scroll-memory"

export type AnchorRounds = {
  starts: number[]
  ids: string[]
  indexOf: Map<string, number>
}

export function useFlowNavigation({
  ref,
  arrowKeyNav,
  viewportRef,
  virtualRowsRef,
  overscrollRef,
  shouldFollowBottomRef,
  lastAtBottomRef,
  onAtBottomChangeRef,
  pendingJumpRef,
  laterRef,
  anchorRounds,
  contentTopCacheRef,
  landOnEvent,
  onActiveEventChange,
  writeScrollTop,
  setScrollTop,
}: {
  ref: React.ForwardedRef<AgentConversationFlowHandle>
  arrowKeyNav?: boolean
  viewportRef: React.RefObject<HTMLDivElement | null>
  virtualRowsRef: React.RefObject<FlowVirtualRow[]>
  overscrollRef: React.RefObject<number>
  shouldFollowBottomRef: React.MutableRefObject<boolean>
  lastAtBottomRef: React.MutableRefObject<boolean | null>
  onAtBottomChangeRef: React.RefObject<((atBottom: boolean) => void) | undefined>
  pendingJumpRef: React.MutableRefObject<PendingJump | null>
  laterRef: React.RefObject<{
    hasMore?: boolean
    loadingLater?: boolean
    onLoadLater?: () => void
  }>
  anchorRounds: AnchorRounds
  contentTopCacheRef: React.RefObject<number>
  landOnEvent: (eventId: string, at?: "top" | "reading") => boolean
  onActiveEventChange?: (eventId: string | undefined) => void
  writeScrollTop: (viewport: HTMLElement, top: number) => void
  setScrollTop: React.Dispatch<React.SetStateAction<number>>
}) {
  const anchorRoundsRef = React.useRef(anchorRounds)
  anchorRoundsRef.current = anchorRounds

  const [flashRowKey, setFlashRowKey] = React.useState<string | null>(null)
  React.useEffect(() => {
    if (!flashRowKey) return undefined
    const timer = window.setTimeout(() => setFlashRowKey(null), 1200)
    return () => window.clearTimeout(timer)
  }, [flashRowKey])

  React.useEffect(() => {
    if (!arrowKeyNav) return undefined
    const isEditableTarget = (target: EventTarget | null): boolean => {
      if (!(target instanceof HTMLElement)) return false
      if (target.isContentEditable) return true
      const tag = target.tagName
      return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT"
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return
      if (
        event.defaultPrevented ||
        event.altKey ||
        event.ctrlKey ||
        event.metaKey ||
        event.shiftKey ||
        event.isComposing ||
        isEditableTarget(event.target)
      ) {
        return
      }
      const viewport = viewportRef.current
      if (!viewport || !viewport.isConnected) return
      const target = event.target
      if (
        target instanceof HTMLElement &&
        target !== document.body &&
        target !== document.documentElement &&
        !viewport.contains(target)
      ) {
        return
      }
      const userRows = virtualRowsRef.current.filter(
        (row) => row.event.kind === "user"
      )
      if (userRows.length === 0) return
      const top = viewport.scrollTop
      let targetRow: (typeof userRows)[number] | undefined
      if (event.key === "ArrowUp") {
        for (const row of userRows) {
          if (row.offset < top - 4) targetRow = row
          else break
        }
        if (!targetRow) targetRow = userRows[0]
      } else {
        targetRow = userRows.find((row) => row.offset > top + 4)
      }
      event.preventDefault()
      if (!targetRow) {
        shouldFollowBottomRef.current = true
        writeScrollTop(
          viewport,
          contentBottomScrollTop(
            viewport.scrollHeight,
            viewport.clientHeight,
            overscrollRef.current
          )
        )
        setScrollTop(viewport.scrollTop)
        return
      }
      shouldFollowBottomRef.current = false
      const before = viewport.scrollTop
      writeScrollTop(viewport, Math.max(0, targetRow.offset))
      if (event.key === "ArrowDown" && viewport.scrollTop === before) {
        shouldFollowBottomRef.current = true
        writeScrollTop(
          viewport,
          contentBottomScrollTop(
            viewport.scrollHeight,
            viewport.clientHeight,
            overscrollRef.current
          )
        )
        setScrollTop(viewport.scrollTop)
        return
      }
      setScrollTop(viewport.scrollTop)
      setFlashRowKey(targetRow.rowKey)
    }
    document.addEventListener("keydown", onKeyDown)
    return () => document.removeEventListener("keydown", onKeyDown)
  }, [
    arrowKeyNav,
    overscrollRef,
    setScrollTop,
    shouldFollowBottomRef,
    viewportRef,
    virtualRowsRef,
    writeScrollTop,
  ])

  const landOnEventRef = React.useRef(landOnEvent)
  landOnEventRef.current = landOnEvent

  React.useImperativeHandle(
    ref,
    () => ({
      scrollToEvent: (eventId: string) => {
        if (landOnEventRef.current(eventId)) {
          pendingJumpRef.current = null
          return true
        }
        pendingJumpRef.current = startPendingJump(eventId, Date.now())
        return false
      },
      scrollToReading: (eventId: string) => {
        if (landOnEventRef.current(eventId, "reading")) {
          pendingJumpRef.current = null
          return true
        }
        pendingJumpRef.current = startPendingJump(eventId, Date.now(), "reading")
        return false
      },
      scrollBy: (dy: number) => {
        const viewport = viewportRef.current
        if (!viewport || !dy) return
        viewport.scrollTop += dy
      },
      scrollToBottom: () => {
        const viewport = viewportRef.current
        if (!viewport) return
        shouldFollowBottomRef.current = true
        if (laterRef.current.hasMore && laterRef.current.onLoadLater) {
          laterRef.current.onLoadLater()
        }
        writeScrollTop(
          viewport,
          contentBottomScrollTop(
            viewport.scrollHeight,
            viewport.clientHeight,
            overscrollRef.current
          )
        )
        setScrollTop(viewport.scrollTop)
        if (!laterRef.current.hasMore && lastAtBottomRef.current !== true) {
          lastAtBottomRef.current = true
          onAtBottomChangeRef.current?.(true)
        }
      },
    }),
    [
      lastAtBottomRef,
      laterRef,
      onAtBottomChangeRef,
      overscrollRef,
      pendingJumpRef,
      setScrollTop,
      shouldFollowBottomRef,
      viewportRef,
      writeScrollTop,
    ]
  )

  const lastActiveEventIdRef = React.useRef<string | undefined>(undefined)
  const lastReadingRef = React.useRef<{ id: string; scrollTop: number } | null>(
    null
  )
  const reportActiveEvent = React.useCallback(() => {
    if (!onActiveEventChange) return
    const viewport = viewportRef.current
    if (!viewport) return
    const rounds = anchorRoundsRef.current
    const top = viewport.scrollTop
    const maxScroll =
      viewport.scrollHeight - overscrollRef.current - viewport.clientHeight
    const line =
      readingLine(top, viewport.clientHeight, maxScroll) -
      contentTopCacheRef.current
    let activeId: string | undefined
    if (rounds.ids.length > 0) {
      const previous = lastReadingRef.current
      const previousIndex = previous ? (rounds.indexOf.get(previous.id) ?? -1) : -1
      const index = guardRoundDirection(
        previousIndex,
        roundAtLine(rounds.starts, line),
        previous && previousIndex >= 0 ? top - previous.scrollTop : 0
      )
      activeId = rounds.ids[index]
      lastReadingRef.current =
        activeId === undefined ? null : { id: activeId, scrollTop: top }
    } else {
      const rows = virtualRowsRef.current
      const at = Math.min(rows.length - 1, firstRowEndingAfter(rows, line))
      activeId = rows[Math.max(0, at)]?.event.id
    }
    if (activeId !== lastActiveEventIdRef.current) {
      lastActiveEventIdRef.current = activeId
      onActiveEventChange(activeId)
    }
  }, [contentTopCacheRef, onActiveEventChange, overscrollRef, viewportRef, virtualRowsRef])

  return {
    flashRowKey,
    reportActiveEvent,
  }
}
