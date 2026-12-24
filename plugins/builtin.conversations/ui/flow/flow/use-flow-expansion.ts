import { useUiState } from "@vantaloom/plugin-sdk/plugins/settings/api"
import * as React from "react"

import type { PendingJump } from "../agent-conversation-flow/pending-jump"
import { scrollTopForReadingLine } from "../agent-conversation-flow/reading-line"
import { rowByKey } from "../agent-conversation-flow/row-index"
import { createFlowRowOpenStore } from "../../modules/conversation-flow/row-open-state"

import { anchorRowKeyForRowId, type FlowVirtualRow } from "./scroll-memory"

export const EXPAND_ANCHOR_HOLD_MS = 420
export const USER_EXPAND_INTENT_MS = 700

export type ExpandAnchorState = {
  rowKey: string
  viewportOffset: number
  expiresAt: number
}

export function useFlowExpansion({
  scrollRestoreKey,
  viewportRef,
  virtualRowsRef,
  overscrollRef,
  shouldFollowBottomRef,
  measureContentTopRef,
  writeScrollTop,
  setScrollTop,
  reportAtBottom,
}: {
  scrollRestoreKey?: string
  viewportRef: React.RefObject<HTMLDivElement | null>
  virtualRowsRef: React.RefObject<FlowVirtualRow[]>
  overscrollRef: React.RefObject<number>
  shouldFollowBottomRef: React.MutableRefObject<boolean>
  measureContentTopRef: React.RefObject<() => number>
  writeScrollTop: (viewport: HTMLElement, top: number) => void
  setScrollTop: React.Dispatch<React.SetStateAction<number>>
  reportAtBottom: () => void
}) {
  const rowOpenStore = React.useState(createFlowRowOpenStore)[0]
  const [rows, writeRows] = useUiState({ namespace: "builtin.conversations.rows", backendOnly: true },
    "choices", decodeChoices)
  const saved = React.useMemo(() => new Map(rows.filter(row => row[0] === scrollRestoreKey)
    .map(([, id, open]) => [id, open])), [rows, scrollRestoreKey])
  const last = React.useRef<typeof saved | undefined>(undefined)
  rowOpenStore.rebind(scrollRestoreKey, last.current !== saved ? saved : undefined)
  last.current = saved
  React.useLayoutEffect(() => {
    rowOpenStore.flushRebind()
  })

  const readOpen = React.useCallback(
    (key: string, fallback: boolean) => rowOpenStore.read(key, fallback),
    [rowOpenStore]
  )

  const pendingJumpRef = React.useRef<PendingJump | null>(null)
  const jumpHoldRef = React.useRef(false)
  const expandAnchorRef = React.useRef<ExpandAnchorState | null>(null)
  const expandAnchorTimerRef = React.useRef<number | null>(null)

  const lastUserIntentAtRef = React.useRef(0)
  const noteUserIntent = React.useCallback(() => {
    lastUserIntentAtRef.current = Date.now()
  }, [])

  const releaseExpandAnchor = React.useCallback(() => {
    expandAnchorRef.current = null
    jumpHoldRef.current = false
    const viewport = viewportRef.current
    if (!viewport) return
    const distanceToBottom =
      viewport.scrollHeight -
      overscrollRef.current -
      viewport.scrollTop -
      viewport.clientHeight
    shouldFollowBottomRef.current = distanceToBottom < 96
    setScrollTop(viewport.scrollTop)
    reportAtBottom()
  }, [
    overscrollRef,
    reportAtBottom,
    setScrollTop,
    shouldFollowBottomRef,
    viewportRef,
  ])

  const landOnEvent = React.useCallback(
    (eventId: string, at: "top" | "reading" = "top") => {
      const viewport = viewportRef.current
      if (!viewport) return false
      const row = virtualRowsRef.current.find(
        (entry) => entry.event.id === eventId
      )
      if (!row) return false

      shouldFollowBottomRef.current = false
      const contentTop = measureContentTopRef.current()
      const maxScroll =
        viewport.scrollHeight - overscrollRef.current - viewport.clientHeight
      const top =
        at === "reading"
          ? Math.max(
              0,
              Math.round(
                scrollTopForReadingLine(
                  row.offset + contentTop + 1,
                  viewport.clientHeight,
                  maxScroll
                )
              )
            )
          : Math.max(0, row.offset)
      writeScrollTop(viewport, top)
      setScrollTop(top)
      jumpHoldRef.current = true
      expandAnchorRef.current = {
        rowKey: row.rowKey,
        viewportOffset: at === "reading" ? row.offset + contentTop - top : 0,
        expiresAt: Date.now() + EXPAND_ANCHOR_HOLD_MS,
      }
      if (expandAnchorTimerRef.current !== null) {
        window.clearTimeout(expandAnchorTimerRef.current)
      }
      expandAnchorTimerRef.current = window.setTimeout(() => {
        expandAnchorTimerRef.current = null
        releaseExpandAnchor()
      }, EXPAND_ANCHOR_HOLD_MS)
      return true
    },
    [
      measureContentTopRef,
      overscrollRef,
      releaseExpandAnchor,
      setScrollTop,
      shouldFollowBottomRef,
      viewportRef,
      virtualRowsRef,
      writeScrollTop,
    ]
  )

  const handleRowToggle = React.useCallback(
    (rowId: string) => {
      const viewport = viewportRef.current
      if (!viewport) return
      const rows = virtualRowsRef.current
      const rowKey = anchorRowKeyForRowId(rows, rowId)
      const row = rowKey ? rowByKey(rows, rowKey) : undefined
      if (!row || !rowKey) return
      jumpHoldRef.current = false
      expandAnchorRef.current = {
        rowKey,
        viewportOffset: row.offset - viewport.scrollTop,
        expiresAt: Date.now() + EXPAND_ANCHOR_HOLD_MS,
      }
      if (expandAnchorTimerRef.current !== null) {
        window.clearTimeout(expandAnchorTimerRef.current)
      }
      expandAnchorTimerRef.current = window.setTimeout(() => {
        expandAnchorTimerRef.current = null
        releaseExpandAnchor()
      }, EXPAND_ANCHOR_HOLD_MS)
    },
    [releaseExpandAnchor, viewportRef, virtualRowsRef]
  )

  React.useLayoutEffect(() => {
    rowOpenStore.setToggleHandler((id, next) => {
      handleRowToggle(id)
      if (scrollRestoreKey) writeRows(old => {
        const kept = old.filter(row => row[0] !== scrollRestoreKey || row[1] !== id)
        kept.push([scrollRestoreKey, id, next])
        return kept.slice(-1024)
      })
    })
    return () => rowOpenStore.setToggleHandler(undefined)
  }, [rowOpenStore, handleRowToggle, scrollRestoreKey, writeRows])

  React.useEffect(
    () => () => {
      if (expandAnchorTimerRef.current !== null) {
        window.clearTimeout(expandAnchorTimerRef.current)
        expandAnchorTimerRef.current = null
      }
    },
    []
  )

  return {
    rowOpenStore,
    readOpen,
    pendingJumpRef,
    jumpHoldRef,
    expandAnchorRef,
    expandAnchorTimerRef,
    lastUserIntentAtRef,
    noteUserIntent,
    releaseExpandAnchor,
    landOnEvent,
  }
}

function decodeChoices(raw: unknown): [string, string, boolean][] {
  return Array.isArray(raw) ? raw.filter(item => Array.isArray(item) && typeof item[0] === "string" &&
    typeof item[1] === "string" && typeof item[2] === "boolean") : []
}
