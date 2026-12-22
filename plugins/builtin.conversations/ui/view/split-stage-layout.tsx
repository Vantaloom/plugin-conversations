// 主画布视图：对话 | 分隔线 | 标签页区
// 主画布变窄时先挤对话、再挤标签页；连两边的最小宽度都放不下时标签页区自动收起，点开 = 叠在对话上临时看。

import * as React from "react"
import { PanelRightOpenIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import {
  Seam,
  TABS_DEFAULT_RATIO,
  useTabsLayout,
  useWorkbench,
} from "@vantaloom/workbench-kernel"
import { useWorkbenchDragSnapshot } from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import { stageFits, useShellLayoutValue } from "@vantaloom/plugin-sdk/plugins/shell/api"
import {
  isTabsDropHit,
  TABS_DROP_ATTR,
  TABS_SEAMS,
  type TabsPaneProps,
} from "@vantaloom/plugin-sdk/plugins/tabs/extension-points"
import {
  useAnimateOnChange,
  useJustTurnedOn,
  useLaggedOverlay,
  usePeekDismiss,
} from "@vantaloom/plugin-sdk/shared/dock-overlay"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { useStageMatchedRadius } from "@vantaloom/plugin-sdk/shared/workbench-drag"

import {
  CONVERSATION_SEAMS,
  type ConversationPaneProps,
  type ConversationViewProps,
} from "../modules/conversation/extension-points"
import { ConversationFaultBoundary } from "./fault-and-fork-cards"
import { NS } from "./i18n"

const MIN_CONVERSATION = 360
const MIN_TABS = 320
/** 对话和标签页区并排至少要多宽（两边的最小宽度 + 分隔线）；不够就把标签页区收起来、改成叠放。 */
const SPLIT_MIN_WIDTH = MIN_CONVERSATION + 1 + MIN_TABS
// 开合不对称（docs/ui-standards.md §6）：进场 250ms，退场 150ms。
const OPEN_MS = 250
const CLOSE_MS = 150
/** 叠放且收着时标签页停在右边多远（同左内侧边栏 / 伴随卡片）。 */
const HIDDEN_SHIFT_PX = 12
const EASE_OUT = "cubic-bezier(0.22, 1, 0.36, 1)"
const EASE_STANDARD = "cubic-bezier(0.2, 0, 0, 1)"

// 两栏的内容单独 memo：窗口拖宽拖窄时视图每帧都重算宽度，里面的对话流 / 标签页不跟着重渲染。
const ConversationColumn = React.memo(function ConversationColumn({
  pane,
  body,
  hideHeader = false,
}: {
  pane: ConversationPaneProps
  body?: React.ReactNode
  hideHeader?: boolean
}) {
  return (
    <div className="vtl-view-fade-in flex min-w-[360px] flex-1 flex-col">
      {hideHeader ? null : (
        <Seam<ConversationPaneProps> id={CONVERSATION_SEAMS.header} props={pane} />
      )}
      <div className="flex min-h-0 flex-1 flex-col">
        <ConversationFaultBoundary conversationId={pane.conversation.id}>
          {body ?? (
            <Seam<ConversationPaneProps>
              id={CONVERSATION_SEAMS.panel}
              props={pane}
            />
          )}
        </ConversationFaultBoundary>
      </div>
    </div>
  )
})

export function EmptyConversationStageView() {
  const _t = useT(NS)
  const ctx = useWorkbench()

  React.useEffect(() => {
    ctx.tabs.setFocusedGroup(null)
  }, [ctx])

  return (
    <div
      data-testid="conversation-empty-placeholder"
      className="vtl-view-fade-in flex size-full min-h-0 min-w-0 items-center justify-center p-6"
    >
      <EmptyState description={_t("empty.noConversationSelected")} />
    </div>
  )
}

const TabsColumn = React.memo(function TabsColumn({ groupId }: { groupId: string }) {
  return <Seam<TabsPaneProps> key={groupId} id={TABS_SEAMS.pane} props={{ groupId }} />
})

export function DefaultConversationView({
  conversation,
  body,
  side,
  hideHeader = false,
}: ConversationViewProps & { hideHeader?: boolean }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const layout = useTabsLayout()
  const dragSnap = useWorkbenchDragSnapshot()
  const groupId = conversation.id
  const pane = React.useMemo<ConversationPaneProps>(
    () => ({ conversation, groupId }),
    [conversation, groupId]
  )

  React.useEffect(() => {
    ctx.tabs.ensureGroup(groupId)
    ctx.tabs.setFocusedGroup(groupId)
    return () => ctx.tabs.setFocusedGroup(null)
  }, [ctx, groupId])

  // 主画布的宽度来自外框的布局计划：动画走完以后的目标值，和伴随卡片不占位时的值（标签页按比例算宽度用它）。
  const stageWidth = useShellLayoutValue((plan) => plan.stageWidth)
  const baseWidth = useShellLayoutValue((plan) => plan.stageBaseWidth)
  const innerSidebarDocked = useShellLayoutValue((plan) => plan.innerSidebarDocked)

  // 并排放不下：标签页区自动收起，打开 = 叠在对话右侧临时看，指针移走就收；够宽了自动并排回来。
  const fits = useShellLayoutValue((plan) => stageFits(plan, SPLIT_MIN_WIDTH))
  React.useLayoutEffect(() => {
    ctx.tabs.setFits(fits)
  }, [ctx, fits])
  React.useEffect(() => () => ctx.tabs.setFits(true), [ctx])
  const cramped = !fits && !layout.maximized
  const overlay = useLaggedOverlay(cramped, layout.open && layout.peek, OPEN_MS + 20)
  const dockedOpen = layout.open && !cramped
  const autoRef = React.useRef({ open: layout.open, cramped, auto: false })
  if (autoRef.current.open !== layout.open || autoRef.current.cramped !== cramped) {
    autoRef.current = {
      open: layout.open,
      cramped,
      auto: autoRef.current.open === layout.open,
    }
  }
  const autoChange = autoRef.current.auto
  const split = dockedOpen && !layout.maximized
  const peeking = overlay && layout.open && layout.peek
  const shown = dockedOpen || peeking

  const tabsSurfaceRef = React.useRef<HTMLDivElement>(null)
  const enteringOverlay = useJustTurnedOn(overlay)
  const dismissPeek = React.useCallback(() => ctx.tabs.setPeek(false), [ctx])
  usePeekDismiss({
    active: peeking,
    surfaceRef: tabsSurfaceRef,
    anchor: "tabs",
    onDismiss: dismissPeek,
  })

  const hostRef = React.useRef<HTMLDivElement>(null)
  const tabsRef = React.useRef<HTMLElement>(null)
  const [dragWidth, setDragWidth] = React.useState<number | null>(null)
  const dragRef = React.useRef<{ latest: number; frame: number } | null>(null)
  const preferred =
    dragWidth ?? Math.max(MIN_TABS, Math.round(layout.ratio * baseWidth))
  const dragging = dragWidth !== null
  const overlayWidth = Math.max(
    Math.min(preferred, stageWidth - 40),
    Math.min(MIN_TABS, stageWidth)
  )

  const animate = useAnimateOnChange(
    `${dockedOpen}|${layout.maximized}|${innerSidebarDocked}|${layout.ratio}`,
    OPEN_MS + 60
  )
  const sizeTiming = dockedOpen
    ? autoChange
      ? `${CLOSE_MS}ms ${EASE_STANDARD}`
      : `${OPEN_MS}ms ${EASE_OUT}`
    : autoChange
      ? `${OPEN_MS}ms ${EASE_OUT}`
      : `${CLOSE_MS}ms ease-out`
  const sizeTransition =
    dragging || !animate
      ? "none"
      : `flex-basis ${sizeTiming}, min-width ${sizeTiming}`

  const endDrag = () => {
    const drag = dragRef.current
    if (!drag) return
    dragRef.current = null
    cancelAnimationFrame(drag.frame)
    document.documentElement.style.removeProperty("cursor")
    document.body.style.removeProperty("user-select")
    if (baseWidth > 0) ctx.tabs.setRatio(drag.latest / baseWidth)
    setDragWidth(null)
  }

  return (
    <div ref={hostRef} className="relative flex h-full min-h-0 w-full min-w-0">
      <section
        aria-label={_t("section.conversation")}
        aria-hidden={layout.maximized}
        inert={layout.maximized}
        style={{
          flex: "1 1 0px",
          minWidth: layout.maximized ? 0 : MIN_CONVERSATION,
          transition: sizeTransition,
        }}
        className="relative flex overflow-hidden"
      >
        <ConversationColumn
          key={conversation.id}
          pane={pane}
          body={body}
          hideHeader={hideHeader}
        />
      </section>

      <Hint label={_t("splitter.hint")} side="left">
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={_t("splitter.aria")}
          onPointerDown={(event) => {
            if (event.button !== 0 || !split) return
            event.preventDefault()
            event.currentTarget.setPointerCapture(event.pointerId)
            const current = Math.round(
              tabsRef.current?.getBoundingClientRect().width ?? preferred
            )
            dragRef.current = { latest: current, frame: 0 }
            document.documentElement.style.cursor = "col-resize"
            document.body.style.userSelect = "none"
            setDragWidth(current)
          }}
          onPointerMove={(event) => {
            const drag = dragRef.current
            const host = hostRef.current
            if (!drag || !host) return
            const rect = host.getBoundingClientRect()
            const max = Math.max(MIN_TABS, rect.width - MIN_CONVERSATION - 1)
            drag.latest = Math.round(
              Math.min(Math.max(rect.right - event.clientX, MIN_TABS), max)
            )
            if (drag.frame) return
            drag.frame = requestAnimationFrame(() => {
              drag.frame = 0
              if (dragRef.current === drag) setDragWidth(drag.latest)
            })
          }}
          onPointerUp={endDrag}
          onPointerCancel={endDrag}
          onLostPointerCapture={endDrag}
          onDoubleClick={() => ctx.tabs.setRatio(TABS_DEFAULT_RATIO)}
          className={cn(
            "group/split relative z-20 w-px shrink-0 bg-border transition-opacity ease-out",
            split
              ? "cursor-col-resize opacity-100 duration-250"
              : "pointer-events-none opacity-0 duration-150"
          )}
        >
          <span className="absolute inset-y-0 -left-1 w-[9px]" />
          <span
            aria-hidden
            className={cn(
              "absolute inset-y-0 -left-px w-[3px] bg-foreground/15 transition-opacity duration-150",
              dragging
                ? "opacity-100"
                : "opacity-0 group-hover/split:opacity-100"
            )}
          />
        </div>
      </Hint>

      <section
        ref={tabsRef}
        aria-label={_t("section.tabs")}
        aria-hidden={!shown}
        inert={!shown}
        style={{
          flex: `0 1 ${!dockedOpen ? "0px" : layout.maximized ? "100%" : `${preferred}px`}`,
          minWidth: split ? MIN_TABS : 0,
          transition: sizeTransition,
        }}
        className={cn("flex overflow-hidden", !overlay && "relative")}
      >
        <div
          ref={tabsSurfaceRef}
          style={
            overlay
              ? {
                  width: overlayWidth,
                  transform: peeking
                    ? "translate3d(0, 0, 0)"
                    : `translate3d(${HIDDEN_SHIFT_PX}px, 0, 0)`,
                  opacity: peeking ? 1 : 0,
                  visibility: peeking ? "visible" : "hidden",
                  transition: enteringOverlay
                    ? "none"
                    : peeking
                      ? `transform ${OPEN_MS}ms ${EASE_OUT}, opacity 200ms ${EASE_STANDARD}, visibility 0s`
                      : `transform ${CLOSE_MS}ms ${EASE_STANDARD}, opacity ${CLOSE_MS}ms ${EASE_STANDARD}, visibility 0s linear ${CLOSE_MS}ms`,
                }
              : undefined
          }
          className={
            overlay
              ? "absolute inset-y-0 right-0 z-20 flex flex-col border-l border-border bg-background shadow-float"
              : "flex min-w-[320px] flex-1 flex-col"
          }
        >
          {side ?? <TabsColumn key={groupId} groupId={groupId} />}
        </div>
      </section>

      {!shown && !side && dragSnap.active && dragSnap.item?.canDropOnTabs ? (
        <CollapsedTabsDropDock
          groupId={groupId}
          active={isTabsDropHit(dragSnap.hit, groupId)}
          title={dragSnap.item.title}
        />
      ) : null}
    </div>
  )
}

function CollapsedTabsDropDock({
  groupId,
  active,
  title,
}: {
  groupId: string
  active: boolean
  title: string
}) {
  const _t = useT(NS)
  const { ref, radius } = useStageMatchedRadius<HTMLDivElement>(true)
  return (
    <div
      ref={ref}
      {...{ [TABS_DROP_ATTR]: groupId }}
      aria-hidden
      style={{ borderRadius: radius }}
      className={cn(
        "pointer-events-none absolute inset-y-0 right-0 z-30 flex w-52 flex-col items-center justify-center gap-2 border-2 px-4 text-center backdrop-blur-sm transition-[border-color,background-color] duration-150",
        active
          ? "border-info bg-info/12 shadow-float"
          : "border-dashed border-info/40 bg-background/80"
      )}
    >
      <span className="grid size-8 place-items-center rounded-xl bg-info/15 text-info-ink">
        <PanelRightOpenIcon className="size-4" />
      </span>
      <span className="text-label font-medium text-foreground">
        {active
          ? _t("drop.releaseOpenTab", { title })
          : _t("drop.openTabsDock")}
      </span>
    </div>
  )
}
