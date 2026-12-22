// 对话流里一次子代理调用：和后台命令、压缩一样只占一行——「分发子代理 <名称>」（给子代理发消息、等待、结束……各写各的动作），
// 没有下拉，点了打开右侧「轨迹」选中这一次：提示词、结果、子会话都在那里看。跑着的时候动词发光、后面走已用时长。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  FlowLineButton,
  FlowSideActionsContext,
  ToolRunElapsed,
} from "../../../builtin.conversations/ui/modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { isRunningEvent, subagentAction, subagentName } from "./subagent-model"

export function SubagentLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const { openTrace } = React.useContext(FlowSideActionsContext)
  const running = isRunningEvent(event)
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton expandable={false} onActivate={openTrace ? () => openTrace(event) : undefined}>
        <span className={cn(running && "vtl-shiny-text")}>{_t(`verb.${subagentAction(event)}`)}</span>
        {subagentName(event)}
        <ToolRunElapsed running={running} startedAtMs={event.startedAtMs ?? event.createdAt} />
      </FlowLineButton>
    </article>
  )
}
