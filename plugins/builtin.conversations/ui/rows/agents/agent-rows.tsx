import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

/** 继承上下文的子代理（#184）：顶上一条静态分隔，与压缩完成态同一套样式。 */
export function ContextInheritedRow({ event }: { event: AgentConversationFlowEvent }) {
  return (
    <article className="vtl-agent-event-row" data-kind="context-inherited">
      <div className="vtl-agent-compression-divider" data-status="done">
        <div className="vtl-agent-compression-line" />
        <span className="vtl-agent-compression-label">{event.title}</span>
        <div className="vtl-agent-compression-line" />
      </div>
      {event.detail && <div className="vtl-agent-compression-detail">{event.detail}</div>}
    </article>
  )
}
