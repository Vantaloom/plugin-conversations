import * as React from "react"
import type { FlowRollbackAction } from "../agent-conversation-flow/types"

import { ConversationStatusTail } from "../agent-conversation-flow/conversation-status-tail"
import type { ConversationStatusTailState } from "../agent-conversation-flow/helpers"
import { MeasuredConversationEvent } from "../agent-conversation-flow/rows"
import { FlowRowPlaceholder } from "../agent-conversation-flow/rows/placeholder"
import { ToolRunElapsed } from "../agent-conversation-flow/rows/tool-run-elapsed"
import type {
  AgentConversationFlowContextEdit,
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  AgentConversationFlowLabels,
  AgentDeliverableContext,
} from "../agent-conversation-flow/types"

import type { FlowVirtualRow } from "./scroll-memory"

export function FlowRowDispatcher({
  visibleRows,
  realRowKeys,
  freshRowKeys,
  flashRowKey,
  labels,
  editing,
  contextEdit,
  deliverable,
  totalHeight,
  statusTail,
  statusTailReserve,
  modelOutputAt,
  runStartedAt,
  hasFooter,
  footer,
  footerWrapRef,
  onMeasure,
  onOpenFile,
  rollbackActions,
  onBranchAssistantMessage,
  onRetry,
  onContinue,
}: {
  visibleRows: readonly FlowVirtualRow[]
  realRowKeys: ReadonlySet<string>
  freshRowKeys: ReadonlySet<string>
  flashRowKey: string | null
  labels?: AgentConversationFlowLabels
  editing: boolean
  contextEdit?: AgentConversationFlowContextEdit | null
  deliverable?: AgentDeliverableContext
  totalHeight: number
  statusTail: ConversationStatusTailState | null
  statusTailReserve: number
  modelOutputAt?: number | null
  runStartedAt?: number
  hasFooter: boolean
  footer?: React.ReactNode
  footerWrapRef: React.RefObject<HTMLDivElement | null>
  onMeasure: (rowKey: string, height: number) => void
  onOpenFile?: (file: AgentConversationFlowFile) => void
  rollbackActions?: readonly FlowRollbackAction[]
  onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
  onRetry?: (event: AgentConversationFlowEvent) => void
  onContinue?: () => void
}) {
  return (
    <>
      {visibleRows.map((row) =>
        !realRowKeys.has(row.rowKey) ? (
          <FlowRowPlaceholder
            key={row.rowKey}
            event={row.event}
            offset={row.offset}
            height={row.height}
          />
        ) : (
          <MeasuredConversationEvent
            key={row.rowKey}
            event={row.event}
            rowKey={row.rowKey}
            offset={row.offset}
            autoOpen={row.autoOpen}
            showActions={row.showActions}
            enter={freshRowKeys.has(row.rowKey)}
            flash={row.rowKey === flashRowKey}
            labels={labels}
            editActive={editing}
            editSelected={
              contextEdit ? contextEdit.selected.has(row.event.id) : false
            }
            editEdited={contextEdit ? row.event.id in contextEdit.edits : false}
            editSelectable={contextEdit ? contextEdit.canSelect(row.event) : false}
            editEditable={contextEdit ? contextEdit.canEdit(row.event) : false}
            editExiting={Boolean(contextEdit?.exiting)}
            deliverable={deliverable}
            onMeasure={onMeasure}
            onOpenFile={onOpenFile}
            rollbackActions={rollbackActions}
            onBranchAssistantMessage={onBranchAssistantMessage}
            onRetry={onRetry}
            onContinue={onContinue}
          />
        )
      )}

      {statusTail ? (
        <div
          className="absolute inset-x-0 flex min-w-0 items-center gap-1.5 px-1 pt-1 text-sm leading-6"
          style={{ top: totalHeight }}
        >
          <ConversationStatusTail
            mode={statusTail.mode}
            label={statusTail.mode === "working" ? statusTail.label : undefined}
            activity={
              statusTail.mode === "working" ? statusTail.activity : undefined
            }
            retryAttempt={
              statusTail.mode === "retry" ? statusTail.retryAttempt : undefined
            }
            retryMax={
              statusTail.mode === "retry" ? statusTail.retryMax : undefined
            }
            retryAtMs={statusTail.mode === "retry" ? statusTail.retryAtMs : undefined}
            errorDetail={
              statusTail.mode === "retry" ? statusTail.errorDetail : undefined
            }
            httpStatus={
              statusTail.mode === "retry" ? statusTail.httpStatus : undefined
            }
            outputSince={
              statusTail.mode === "working" ? modelOutputAt : undefined
            }
          />
          {statusTail.mode === "working" && runStartedAt !== undefined ? (
            <ToolRunElapsed running startedAtMs={runStartedAt} />
          ) : null}
        </div>
      ) : null}

      {hasFooter ? (
        <div
          ref={footerWrapRef}
          className="absolute inset-x-0 px-1 pt-2"
          style={{ top: totalHeight + statusTailReserve }}
        >
          {footer}
        </div>
      ) : null}
    </>
  )
}
