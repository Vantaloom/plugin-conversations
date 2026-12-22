import * as React from "react"
import type { FlowRollbackAction } from "../types"

import { cn } from "@vantaloom/ui/lib/utils"

import { ContextEditSegment } from "./context-edit-segment"
import { ConversationEvent } from "./dispatcher"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  AgentConversationFlowLabels,
  AgentDeliverableContext,
} from "../types"

// Memoized per-row wrapper: with stable callback props (recordHeight is a
// useCallback; the on* handlers are the list's own props, unchanged during
// scroll/measure re-renders) a row only re-renders when its OWN props change —
// i.e. when its event object identity changes. Upsert-merge by id keeps the
// identity of unchanged events stable, so during streaming only the rows whose
// event actually changed re-render instead of every visible row each tick.
const MeasuredConversationEvent = React.memo(
  function MeasuredConversationEvent({
    event,
    rowKey,
    offset,
    autoOpen,
    showActions,
    labels,
    deliverable,
    onMeasure,
    onOpenFile,
    rollbackActions,
    onBranchAssistantMessage,
    onRetry,
    onContinue,
    flash,
    enter,
    editActive = false,
    editSelected = false,
    editEdited = false,
    editSelectable = false,
    editEditable = false,
    editExiting = false,
  }: {
    event: AgentConversationFlowEvent
    rowKey: string
    offset: number
    autoOpen: boolean
    showActions?: boolean
    /** Brief highlight pulse after a keyboard jump landed on this row. */
    flash?: boolean
    /**
     * 这一行是不是真的新来的（#99，row-enter.ts）：是才放进场动画。挂载时定下
     * 就不再变——之后再来新行它变成「不新」，但已经挂着的它不该被打断或重放。
     */
    enter?: boolean
    /**
     * 上下文编辑模式（#155）。拆成几个布尔量而不是一个对象：行是 memo 的，勾一段
     * 只该重渲染那一段；动作经 FlowContextEditContext 下发，引用恒定。
     */
    editActive?: boolean
    editSelected?: boolean
    editEdited?: boolean
    editSelectable?: boolean
    editEditable?: boolean
    editExiting?: boolean
    labels?: AgentConversationFlowLabels
    deliverable?: AgentDeliverableContext
    onMeasure: (eventId: string, height: number) => void
    onOpenFile?: (file: AgentConversationFlowFile) => void
    rollbackActions?: readonly FlowRollbackAction[]
    onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
    onRetry?: (event: AgentConversationFlowEvent) => void
    onContinue?: () => void
  }) {
    const rowRef = React.useRef<HTMLDivElement>(null)
    const [entering] = React.useState(Boolean(enter))

    React.useLayoutEffect(() => {
      const row = rowRef.current

      if (!row) {
        return undefined
      }

      function measure() {
        onMeasure(rowKey, Math.ceil(row!.getBoundingClientRect().height))
      }

      measure()
      const observer = new ResizeObserver(measure)
      observer.observe(row)

      return () => observer.disconnect()
    }, [event.id, onMeasure, rowKey])

    // 行的内容单独记住：上面哪一行一变高，下面所有行的 offset 都变，这里重渲染——只该改外层的 transform，
    // 不该把整行内容（右键菜单、提示气泡、正文）再渲染一遍（压测：甩动 / 量高时 React 的一大块开销）。
    const inner = React.useMemo(
      () => (
        <ConversationEvent
          event={event}
          autoOpen={autoOpen}
          showActions={showActions && !editActive}
          labels={labels}
          deliverable={deliverable}
          onOpenFile={onOpenFile}
          rollbackActions={rollbackActions}
          onBranchAssistantMessage={onBranchAssistantMessage}
          onRetry={onRetry}
          onContinue={onContinue}
        />
      ),
      [
        event,
        autoOpen,
        showActions,
        editActive,
        labels,
        deliverable,
        onOpenFile,
        rollbackActions,
        onBranchAssistantMessage,
        onRetry,
        onContinue,
      ]
    )
    const body = React.useMemo(
      () =>
        editActive ? (
          <ContextEditSegment
            event={event}
            selected={editSelected}
            edited={editEdited}
            selectable={editSelectable}
            editable={editEditable}
            exiting={editExiting}
          >
            {inner}
          </ContextEditSegment>
        ) : (
          inner
        ),
      [inner, editActive, event, editSelected, editEdited, editSelectable, editEditable, editExiting]
    )

    return (
      <div
        ref={rowRef}
        data-index={event.id}
        data-row-static={entering ? undefined : ""}
        className={cn("absolute inset-x-0 top-0", flash && "vtl-jump-flash")}
        style={{ transform: `translateY(${offset}px)` }}
      >
        {body}
      </div>
    )
  }
)

export { MeasuredConversationEvent }
