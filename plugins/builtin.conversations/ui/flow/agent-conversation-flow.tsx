import * as React from "react"

import { Spinner } from "@vantaloom/ui/components/spinner"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  formatSubagentRuntime,
  formatSubagentTokens,
} from "./agent-conversation-flow/helpers"
import { AgentMarkdown } from "./agent-conversation-flow/markdown"
import { FlowContextEditContext } from "./agent-conversation-flow/rows/context-edit-segment"
import { ReplyScrollTopContext } from "./agent-conversation-flow/rows/user-assistant"
import { ShellOutputContext } from "./agent-conversation-flow/shell-output"
import { FlowRunningContext } from "./agent-conversation-flow/identity"
import type {
  AgentConversationFlowContextEdit,
  AgentConversationFlowEvent,
  AgentConversationFlowEventKind,
  AgentConversationFlowFile,
  AgentConversationFlowHandle,
  AgentConversationFlowItemMenuEntry,
  AgentConversationFlowLabels,
  AgentConversationFlowRowActions,
  AgentConversationFlowShellMeta,
  AgentConversationFlowSubagent,
  AgentDeliverableContext,
  AgentDeliverableKind,
  AgentDeliverableOpenRequest,
} from "./agent-conversation-flow/types"
import { FlowRowOpenContext } from "../modules/conversation-flow/row-open-state"

import { FlowRowDispatcher } from "./flow/flow-row-dispatcher"
import { useFlowScrollMemory } from "./flow/scroll-memory"
import { useFlowDisplayPipeline } from "./flow/use-flow-display-pipeline"
import { useFlowExpansion } from "./flow/use-flow-expansion"
import { useFlowNavigation } from "./flow/use-flow-navigation"
import { useFlowScrollSync } from "./flow/use-flow-scroll-sync"
import {
  type AgentConversationFlowProps,
  useFlowViewport,
} from "./flow/use-flow-viewport"
import { useRowHeightPredictor } from "./flow/use-row-height-predictor"
import { useVirtualFlowWindow } from "./flow/use-virtual-flow-window"

const AgentConversationFlow = React.forwardRef<
  AgentConversationFlowHandle,
  AgentConversationFlowProps
>(function AgentConversationFlow(props, ref) {
  const {
    events,
    labels,
    contextEdit,
    running = false,
    modelOutputAt = null,
    modelActivity = null,
    readShellOutput,
    runStartedAt,
    bottomInset = 16,
    className,
    contentClassName,
    hasEarlier,
    loadingEarlier,
    onLoadEarlier,
    hasMore,
    loadingLater,
    onLoadLater,
    onOpenFile,
    replyScrollTop = false,
    deliverable,
    rollbackActions,
    onBranchAssistantMessage,
    onRetry,
    onContinue,
    onActiveEventChange,
    anchorEventIds,
    onAtBottomChange,
    footer,
    arrowKeyNav,
    scrollRestoreKey,
    shellOutputKey = scrollRestoreKey,
    tailOverscroll,
    roundTokens,
    artifacts,
  } = props

  const shellOutputContext = React.useMemo(
    () => ({ reader: readShellOutput, memoryKey: shellOutputKey }),
    [readShellOutput, shellOutputKey]
  )

  const vp = useFlowViewport({ tailOverscroll, hasMore, onAtBottomChange })

  const expansion = useFlowExpansion({
    scrollRestoreKey,
    ...vp,
  })

  const pipeline = useFlowDisplayPipeline({
    events,
    running,
    modelActivity,
    contextEdit,
    roundTokens,
    artifacts,
  })

  const predictor = useRowHeightPredictor({
    scrollRestoreKey,
    displayEvents: pipeline.displayEvents,
    rowEntries: pipeline.rowEntries,
    flowIdentity: pipeline.flowIdentity,
    deliverable,
    readOpen: expansion.readOpen,
    expandAnchorRef: expansion.expandAnchorRef,
    ...vp,
  })

  const memory = useFlowScrollMemory({
    scrollRestoreKey,
    measuredHeightsRef: predictor.measuredHeightsRef,
    bumpHeights: predictor.bumpHeights,
    ...vp,
  })

  const win = useVirtualFlowWindow({
    displayEvents: pipeline.displayEvents,
    finalReplyIds: pipeline.finalReplyIds,
    anchorEventIds,
    measuredHeights: predictor.measuredHeights,
    parkedHeightsRef: predictor.parkedHeightsRef,
    predictionsRef: predictor.predictionsRef,
    validPrediction: predictor.validPrediction,
    heightsVersion: predictor.heightsVersion,
    rowWidth: predictor.rowWidth,
    measureEpoch: predictor.measureEpoch,
    predictVersion: predictor.predictVersion,
    scrollRestoreKey,
    scrollWindowKey: memory.scrollWindowKey,
    bottomInset,
    statusTail: pipeline.statusTail,
    footer,
    ...vp,
  })

  const laterRef = React.useRef({ hasMore, loadingLater, onLoadLater })
  laterRef.current = { hasMore, loadingLater, onLoadLater }

  const { flashRowKey, reportActiveEvent } = useFlowNavigation({
    ref,
    arrowKeyNav,
    pendingJumpRef: expansion.pendingJumpRef,
    laterRef,
    anchorRounds: win.anchorRounds,
    landOnEvent: expansion.landOnEvent,
    onActiveEventChange,
    ...vp,
  })

  const { updateScrollState, handleWheelForEarlier } = useFlowScrollSync({
    virtualModel: win.virtualModel,
    displayEvents: pipeline.displayEvents,
    renderedEventCount: pipeline.renderedEvents.length,
    bottomInset,
    statusTail: pipeline.statusTail,
    scrollHeight: win.scrollHeight,
    hasEarlier,
    loadingEarlier,
    onLoadEarlier,
    hasMore,
    loadingLater,
    laterRef,
    pendingRestoreRef: memory.pendingRestoreRef,
    pendingAnchorRestoreRef: memory.pendingAnchorRestoreRef,
    reportActiveEvent,
    rememberScroll: memory.rememberScroll,
    ...expansion,
    ...vp,
  })

  return (
    <FlowRunningContext.Provider value={running}>
      <ShellOutputContext.Provider value={shellOutputContext}>
        <ReplyScrollTopContext.Provider value={replyScrollTop}>
          <FlowRowOpenContext.Provider value={expansion.rowOpenStore}>
            <FlowContextEditContext.Provider value={pipeline.contextEditActions}>
              <div
                ref={vp.viewportRef}
                data-slot="agent-conversation-flow"
                data-context-edit={
                  contextEdit
                    ? contextEdit.exiting
                      ? "exiting"
                      : "active"
                    : undefined
                }
                data-tail-overscroll={
                  vp.shownOverscroll > 0 ? vp.shownOverscroll : undefined
                }
                className={cn(
                  "min-h-0 flex-1 overflow-auto px-4 pt-4 opacity-100 transition-opacity duration-150 [overflow-anchor:none] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden select-text [-webkit-touch-callout:default] [-webkit-user-select:text]",
                  className
                )}
                onScroll={updateScrollState}
                onWheel={handleWheelForEarlier}
                onPointerDownCapture={expansion.noteUserIntent}
                onKeyDownCapture={expansion.noteUserIntent}
              >
                {hasEarlier ? (
                  <div
                    aria-hidden={!loadingEarlier}
                    className="mx-auto mb-2 flex h-7 w-full max-w-[48rem] items-center justify-center gap-1.5 text-caption text-muted-foreground/70"
                  >
                    {loadingEarlier ? (
                      <>
                        <Spinner className="size-3" />
                        {pipeline._t("history.loadingEarlier")}
                      </>
                    ) : null}
                  </div>
                ) : null}
                <div
                  ref={vp.contentRef}
                  data-flow-content=""
                  data-flow-gutter={pipeline.flowIdentity ? "" : undefined}
                  className={cn(
                    "relative mx-auto min-h-full w-full max-w-[48rem]",
                    contentClassName
                  )}
                  style={{ height: win.scrollHeight }}
                >
                  <FlowRowDispatcher
                    visibleRows={win.visibleRows}
                    realRowKeys={win.realRowKeys}
                    freshRowKeys={pipeline.freshRowKeys}
                    flashRowKey={flashRowKey}
                    labels={labels}
                    editing={pipeline.editing}
                    contextEdit={contextEdit}
                    deliverable={deliverable}
                    totalHeight={win.virtualModel.totalHeight}
                    statusTail={pipeline.statusTail}
                    statusTailReserve={win.statusTailReserve}
                    modelOutputAt={modelOutputAt}
                    runStartedAt={runStartedAt}
                    hasFooter={win.hasFooter}
                    footer={footer}
                    footerWrapRef={win.footerWrapRef}
                    onMeasure={predictor.recordHeight}
                    onOpenFile={onOpenFile}
                    rollbackActions={rollbackActions}
                    onBranchAssistantMessage={onBranchAssistantMessage}
                    onRetry={onRetry}
                    onContinue={onContinue}
                  />
                </div>
                {vp.shownOverscroll > 0 ? (
                  <div
                    aria-hidden
                    className="pointer-events-none"
                    style={{ height: vp.shownOverscroll }}
                  />
                ) : null}
              </div>
            </FlowContextEditContext.Provider>
          </FlowRowOpenContext.Provider>
        </ReplyScrollTopContext.Provider>
      </ShellOutputContext.Provider>
    </FlowRunningContext.Provider>
  )
})

export {
  AgentConversationFlow,
  AgentMarkdown,
  formatSubagentRuntime,
  formatSubagentTokens,
  type AgentConversationFlowContextEdit,
  type AgentConversationFlowEvent,
  type AgentConversationFlowEventKind,
  type AgentConversationFlowFile,
  type AgentConversationFlowHandle,
  type AgentConversationFlowItemMenuEntry,
  type AgentConversationFlowLabels,
  type AgentConversationFlowRowActions,
  type AgentConversationFlowShellMeta,
  type AgentConversationFlowSubagent,
}

export type {
  AgentDeliverableContext,
  AgentDeliverableKind,
  AgentDeliverableOpenRequest,
}
