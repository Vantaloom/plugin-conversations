// 对话流里的一行：按登记表（FLOW_ROWS）挑一条来画。
//
// 从前这里是旧版的一长串 `if (event.kind === …)`，每加一种行都得改这个文件；现在每种行都是插件登记的
// 一条 FlowRowEntry（规则见 conversation-flow/extension-points.ts），这里只剩挑行与兜底。
// 对外的 ConversationEvent 经缝 conversation.row 画（缝的默认实现就是 FlowRowDispatcher）：插件能 wrap
// 所有行、或 override 整个分派；组里的子行也走这个入口。

import * as React from "react"
import type { FlowRollbackAction } from "../types"

import { Seam, useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { CONVERSATION_SEAMS } from "../../../modules/conversation/extension-points"
import { FLOW_ROWS, type FlowRowEntry, pickFlowRow } from "../../../modules/conversation-flow/extension-points"

import { ActionEventLine } from "./misc-lines"
import { NoRowLead, RowLeadHost, hasRowLead } from "./row-lead"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  AgentConversationFlowLabels,
  AgentDeliverableContext,
} from "../types"

/** 画一行拿到的东西（每条 FlowRowEntry 的 render 收到的就是它）。 */
export interface ConversationEventProps {
  event: AgentConversationFlowEvent
  autoOpen: boolean
  showActions?: boolean
  labels?: AgentConversationFlowLabels
  deliverable?: AgentDeliverableContext
  onOpenFile?: (file: AgentConversationFlowFile) => void
  rollbackActions?: readonly FlowRollbackAction[]
  onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
  onRetry?: (event: AgentConversationFlowEvent) => void
  onContinue?: () => void
}

/**
 * 缝 conversation.row 的默认实现：按登记表挑行；一条都没挑中就画通用的一行。
 * 带前缀的行（并进来的思考、审批结果，见 rows/row-lead.tsx）外面套一层供前缀数据；不带的套一层空的，
 * 免得组里的子行拿到外层行的前缀。
 */
const FlowRowDispatcher = React.memo(function FlowRowDispatcher(props: ConversationEventProps) {
  const entries = useContributions<FlowRowEntry>(FLOW_ROWS)
  const entry = pickFlowRow(entries, props.event)
  const row = entry ? entry.render(props) : <ActionEventLine event={props.event} />
  if (hasRowLead(props.event)) return <RowLeadHost event={props.event}>{row}</RowLeadHost>
  return <NoRowLead>{row}</NoRowLead>
})

const ConversationEvent = React.memo(function ConversationEvent(props: ConversationEventProps) {
  const ctx = useWorkbench()
  // 缝还没定义（对话流插件还没装上）时直接挑行，不让整条对话流变空。
  if (!ctx.ui.resolveSeam(CONVERSATION_SEAMS.row).Component) {
    return <FlowRowDispatcher {...props} />
  }
  return <Seam<ConversationEventProps> id={CONVERSATION_SEAMS.row} props={props} />
})

export { ConversationEvent, FlowRowDispatcher }
