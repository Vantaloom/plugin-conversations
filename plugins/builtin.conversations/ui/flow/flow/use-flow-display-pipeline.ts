import * as React from "react"

import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"
import { annotateErrorEvents } from "../agent-conversation-flow/error-folding"
import { foldLeads } from "../agent-conversation-flow/helpers/lead-folding"
import { foldPlans } from "../agent-conversation-flow/helpers/plan-folding"
import {
  buildDisplayEvents,
  buildRoundGroups,
  deriveStatusTail,
  isEmptyAssistantPlaceholder,
  isRoundCutEvent,
  shouldRenderConversationEvent,
} from "../agent-conversation-flow/helpers"
import { FlowIdentityContext } from "../agent-conversation-flow/identity"
import {
  initialRowEnter,
  nextRowEnter,
} from "../agent-conversation-flow/row-enter"
import type { FlowContextEditActions } from "../agent-conversation-flow/rows/context-edit-segment"
import {
  getEventRowKey,
  type AgentConversationFlowContextEdit,
  type AgentConversationFlowEvent,
  type FlowArtifact,
} from "../agent-conversation-flow/types"
import {
  type ArtifactRowCache,
  withArtifactRows,
} from "../agent-conversation-flow/artifact-rows"
import { layoutRounds, type RoundLayoutCache } from "../agent-conversation-flow/round-layout"
import {
  FLOW_EVENT_FILTERS,
  FLOW_ROUND_LAYOUTS,
  FLOW_ROWS,
  type FlowEventFilterEntry,
  type FlowRoundLayoutEntry,
  type FlowRowEntry,
  pickFlowRow,
} from "../../modules/conversation-flow/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

export function useFlowDisplayPipeline({
  events,
  running,
  modelActivity,
  contextEdit,
  roundTokens,
  artifacts,
}: {
  events: AgentConversationFlowEvent[]
  running: boolean
  modelActivity: string | null
  contextEdit?: AgentConversationFlowContextEdit | null
  roundTokens?: ReadonlyMap<string, number>
  artifacts?: readonly FlowArtifact[]
}) {
  const _t = useT(NS)
  const eventFilters = useContributions<FlowEventFilterEntry>(FLOW_EVENT_FILTERS)
  // 主列表和懒加载进来的历史轮子事件走同一条显示管线。
  const prepareEvents = React.useCallback(
    (list: readonly AgentConversationFlowEvent[]) =>
      annotateErrorEvents(
        foldLeads(
          foldPlans(list.filter((event) => shouldRenderConversationEvent(event) && !eventFilters.some((f) => f.hide(event))))
        )
      ),
    [eventFilters]
  )
  const renderedEvents = React.useMemo(() => prepareEvents(events), [events, prepareEvents])

  const flowIdentity = React.useContext(FlowIdentityContext)
  const tail = React.useMemo(
    () => running ? deriveStatusTail(events, modelActivity) : null,
    [running, events, modelActivity, _t]
  )
  const statusTail = flowIdentity && tail?.mode === "working" ? null : tail
  const liveActivity = tail?.mode === "working" ? tail.label : undefined

  const finalReplyIds = React.useMemo(() => {
    const ids = new Set<string>()
    let lastReplyId: string | undefined
    for (const event of renderedEvents) {
      if (isRoundCutEvent(event)) {
        if (lastReplyId) ids.add(lastReplyId)
        lastReplyId = undefined
      } else if (
        (event.kind === "assistant" || event.kind === "done") &&
        !isEmptyAssistantPlaceholder(event)
      ) {
        lastReplyId = event.id
      }
    }
    if (!running && lastReplyId) ids.add(lastReplyId)
    return ids
  }, [renderedEvents, running])

  const editing = Boolean(contextEdit)
  const rowEntries = useContributions<FlowRowEntry>(FLOW_ROWS)
  const foldOf = React.useCallback(
    (event: AgentConversationFlowEvent) => pickFlowRow(rowEntries, event)?.fold,
    [rowEntries]
  )
  const roundGroupedEvents = React.useMemo(
    () =>
      editing
        ? renderedEvents
        : buildRoundGroups(renderedEvents, finalReplyIds, roundTokens, {
            running,
            liveActivity,
            foldOf,
            prepareLoaded: prepareEvents,
          }),
    [renderedEvents, finalReplyIds, editing, roundTokens, running, foldOf, prepareEvents, liveActivity, _t]
  )
  const foldedEvents = React.useMemo(
    () =>
      editing
        ? roundGroupedEvents
        : buildDisplayEvents(roundGroupedEvents, { groupChanges: true, foldOf }),
    [roundGroupedEvents, editing, foldOf, _t]
  )
  // 每轮交付的产物：一行卡片挂在那一轮最后一行下面（编辑上下文时不插，那时每一行都是能勾选的事件）。
  const artifactRowCache = React.useRef<ArtifactRowCache>(new Map()).current
  const deliveredEvents = React.useMemo(
    () => (editing ? foldedEvents : withArtifactRows(foldedEvents, artifacts, artifactRowCache)),
    [foldedEvents, editing, artifacts, artifactRowCache]
  )
  const ctx = useWorkbench()
  const roundLayouts = useContributions<FlowRoundLayoutEntry>(FLOW_ROUND_LAYOUTS)
  const roundLayoutCache = React.useRef<RoundLayoutCache>(new Map()).current
  const { displayEvents, layoutErrors } = React.useMemo(() => {
    const layoutErrors = new Map<string, string>()
    const displayEvents = editing
      ? deliveredEvents
      : layoutRounds(deliveredEvents, roundLayouts, roundLayoutCache, (id, err) => {
          layoutErrors.set(id, err instanceof Error ? err.message : String(err))
        })
    return { displayEvents, layoutErrors }
  }, [deliveredEvents, editing, roundLayouts, roundLayoutCache])
  // 流式输出时每一帧都会重排，同一条错误只记一次。
  const reportedLayoutErrors = React.useRef(new Set<string>()).current
  React.useEffect(() => {
    for (const [id, message] of layoutErrors) {
      const line = `对话排版 ${id} 出错，没有生效：${message}`
      if (reportedLayoutErrors.has(line)) continue
      reportedLayoutErrors.add(line)
      ctx.shell.record("plugins", line)
    }
  }, [ctx, layoutErrors, reportedLayoutErrors])

  const canSelect = contextEdit?.canSelect
  const orderedSelectableIds = React.useMemo(
    () =>
      canSelect
        ? renderedEvents.filter(canSelect).map((event) => event.id)
        : [],
    [renderedEvents, canSelect]
  )
  const contextEditRef = React.useRef({ contextEdit, orderedSelectableIds })
  React.useLayoutEffect(() => {
    contextEditRef.current = { contextEdit, orderedSelectableIds }
  })
  const contextEditActions = React.useMemo<FlowContextEditActions>(
    () => ({
      select: (eventId, mode) => {
        const { contextEdit: binding, orderedSelectableIds: ordered } =
          contextEditRef.current
        binding?.onSelect(eventId, mode, ordered)
      },
      requestEdit: (event) =>
        contextEditRef.current.contextEdit?.onRequestEdit(event),
    }),
    []
  )

  const rowKeys = React.useMemo(
    () => displayEvents.map((event, index) => getEventRowKey(event, index)),
    [displayEvents]
  )
  const [rowEnter, setRowEnter] = React.useState(() => initialRowEnter(rowKeys))
  const nextRowEnterState = React.useMemo(
    () => nextRowEnter(rowEnter, rowKeys),
    [rowEnter, rowKeys]
  )
  if (nextRowEnterState !== rowEnter) setRowEnter(nextRowEnterState)

  return {
    _t,
    flowIdentity,
    renderedEvents,
    statusTail,
    finalReplyIds,
    editing,
    rowEntries,
    displayEvents,
    contextEditActions,
    freshRowKeys: nextRowEnterState.fresh,
  }
}
