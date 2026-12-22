import * as React from "react"
import type { FlowRollbackAction } from "../agent-conversation-flow/types"

import {
  findTopAnchor,
  type TopAnchor,
} from "../agent-conversation-flow/earlier-prefetch"
import type { ShellOutputReader } from "../agent-conversation-flow/shell-output-window"
import type {
  AgentConversationFlowContextEdit,
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  AgentConversationFlowLabels,
  AgentDeliverableContext,
  FlowArtifact,
} from "../agent-conversation-flow/types"

import { type FlowVirtualRow, useTailOverscroll } from "./scroll-memory"

export type AgentConversationFlowProps = {
  events: AgentConversationFlowEvent[]
  labels?: AgentConversationFlowLabels
  contextEdit?: AgentConversationFlowContextEdit | null
  running?: boolean
  modelOutputAt?: number | null
  modelActivity?: string | null
  readShellOutput?: ShellOutputReader
  runStartedAt?: number
  bottomInset?: number
  className?: string
  contentClassName?: string
  hasEarlier?: boolean
  loadingEarlier?: boolean
  onLoadEarlier?: (reason?: { userInitiated: boolean }) => void
  hasMore?: boolean
  loadingLater?: boolean
  onLoadLater?: () => void
  onOpenFile?: (file: AgentConversationFlowFile) => void
  replyScrollTop?: boolean
  deliverable?: AgentDeliverableContext
  rollbackActions?: readonly FlowRollbackAction[]
  onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
  onRetry?: (event: AgentConversationFlowEvent) => void
  onContinue?: () => void
  onActiveEventChange?: (eventId: string | undefined) => void
  anchorEventIds?: ReadonlySet<string>
  onAtBottomChange?: (atBottom: boolean) => void
  footer?: React.ReactNode
  arrowKeyNav?: boolean
  scrollRestoreKey?: string
  shellOutputKey?: string
  tailOverscroll?: number
  roundTokens?: ReadonlyMap<string, number>
  /** 这个会话的产物（L68）：每轮交付的挂成那一轮最后一行下面的卡片行。 */
  artifacts?: readonly FlowArtifact[]
}

export function useFlowViewport({
  tailOverscroll,
  hasMore,
  onAtBottomChange,
}: {
  tailOverscroll?: number
  hasMore?: boolean
  onAtBottomChange?: (atBottom: boolean) => void
}) {
  const viewportRef = React.useRef<HTMLDivElement>(null)
  const contentRef = React.useRef<HTMLDivElement>(null)
  const measureContentTopRef = React.useRef<() => number>(() => 0)
  const virtualRowsRef = React.useRef<FlowVirtualRow[]>([])
  const topAnchorRef = React.useRef<TopAnchor | null>(null)
  const windowTopShiftRef = React.useRef({ amount: 0, at: 0 })
  const contentTopCacheRef = React.useRef(0)

  const ownWriteRef = React.useRef({ value: -1, at: 0 })
  const ownScrollDebtRef = React.useRef(0)
  const writeScrollTop = React.useCallback((viewport: HTMLElement, top: number) => {
    const stale =
      performance.now() - ownWriteRef.current.at > 250 ||
      ownWriteRef.current.value < 0
    ownScrollDebtRef.current =
      (stale ? 0 : ownScrollDebtRef.current) + top - viewport.scrollTop
    ownWriteRef.current = { value: top, at: performance.now() }
    viewport.scrollTop = top
    topAnchorRef.current = findTopAnchor(
      virtualRowsRef.current,
      top,
      measureContentTopRef.current()
    )
  }, [])

  const { shownOverscroll, overscrollRef } = useTailOverscroll(
    tailOverscroll,
    viewportRef,
    writeScrollTop
  )

  const shouldFollowBottomRef = React.useRef(true)
  const lastAtBottomRef = React.useRef<boolean | null>(true)
  const onAtBottomChangeRef = React.useRef(onAtBottomChange)
  onAtBottomChangeRef.current = onAtBottomChange
  const [scrollTop, setScrollTop] = React.useState(0)
  const scrollSpeedRef = React.useRef(0)
  const lastScrollTopRef = React.useRef(0)
  const lastScrollHeightRef = React.useRef(0)
  const scrollDirectionRef = React.useRef(0)
  const lastUserScrollAtRef = React.useRef(0)
  const fastScrollStreakRef = React.useRef(0)
  const [viewportHeight, setViewportHeight] = React.useState(0)
  const windowHeight = Math.max(viewportHeight, 520)

  React.useLayoutEffect(() => {
    const viewport = viewportRef.current
    if (!viewport) return undefined
    const updateViewportHeight = () => setViewportHeight(viewport.clientHeight)
    updateViewportHeight()
    const observer = new ResizeObserver(updateViewportHeight)
    observer.observe(viewport)
    return () => observer.disconnect()
  }, [])

  const measureContentTop = React.useCallback(() => {
    const viewport = viewportRef.current
    const content = contentRef.current
    if (!viewport || !content) return 0
    return (
      content.getBoundingClientRect().top -
      viewport.getBoundingClientRect().top +
      viewport.scrollTop
    )
  }, [])
  measureContentTopRef.current = measureContentTop

  const reportAtBottom = React.useCallback(() => {
    const viewport = viewportRef.current
    if (!viewport) return
    const maxScroll =
      viewport.scrollHeight - overscrollRef.current - viewport.clientHeight
    const distanceToBottom = maxScroll - viewport.scrollTop
    const next = !hasMore && (maxScroll <= 1 || distanceToBottom < 96)
    if (next !== lastAtBottomRef.current) {
      lastAtBottomRef.current = next
      onAtBottomChange?.(next)
    }
  }, [hasMore, onAtBottomChange, overscrollRef])

  return {
    viewportRef,
    contentRef,
    measureContentTopRef,
    virtualRowsRef,
    topAnchorRef,
    windowTopShiftRef,
    contentTopCacheRef,
    ownWriteRef,
    ownScrollDebtRef,
    writeScrollTop,
    shownOverscroll,
    overscrollRef,
    shouldFollowBottomRef,
    lastAtBottomRef,
    onAtBottomChangeRef,
    scrollTop,
    setScrollTop,
    scrollSpeedRef,
    lastScrollTopRef,
    lastScrollHeightRef,
    scrollDirectionRef,
    lastUserScrollAtRef,
    fastScrollStreakRef,
    viewportHeight,
    windowHeight,
    measureContentTop,
    reportAtBottom,
  }
}
