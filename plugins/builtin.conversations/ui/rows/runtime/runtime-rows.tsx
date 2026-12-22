import * as React from "react"
import { PlayIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  FlowLineButton,
  FlowSideActionsContext,
  ToolRunElapsed,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"


/**
 * 压缩上下文：和工具调用一样的一行——压缩中是发光的「正在压缩上下文」带已用时长，压完是「压缩了上下文 12s」，失败是
 * 「压缩上下文失败」，被停止按钮停下是「停止了压缩」（没压缩、没失败，不标红）。没有下拉：点了打开右侧「轨迹」选中这一次，
 * 摘要与前后 token 在那里看。
 */
export function CompressionRow({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const { openTrace } = React.useContext(FlowSideActionsContext)
  const stopped = event.toolPhase === "stopped"
  const running = !stopped && (event.status === "running" || event.isStreaming === true)
  const failed = !running && !stopped && event.status === "failed"
  const seconds = event.durationMs ? Math.max(1, Math.round(event.durationMs / 1000)) : undefined
  return (
    <article className="vtl-agent-event-row" data-kind="compression">
      <FlowLineButton
        expandable={false}
        data-line-state={running ? "running" : failed ? "error" : undefined}
        onActivate={openTrace ? () => openTrace(event) : undefined}
      >
        <span className={cn(running && "vtl-shiny-text")}>
          {running
            ? _t("compact.running")
            : stopped
              ? _t("compact.stopped")
              : failed
                ? _t("compact.failed")
                : _t("compact.done")}
        </span>
        {running ? (
          <ToolRunElapsed running startedAtMs={event.createdAt} />
        ) : seconds !== undefined && !failed && !stopped ? (
          <em>{_t("compact.seconds", { seconds })}</em>
        ) : null}
      </FlowLineButton>
    </article>
  )
}

/** 额度等待（#214）：与压缩分隔同一套样式——等待中是转圈的那一档，说明行写着还要等多久。 */
export function QuotaWaitRow({ event }: { event: AgentConversationFlowEvent }) {
  const waiting = event.status === "running" || event.isStreaming
  return (
    <article className="vtl-agent-event-row" data-kind="quota-wait">
      <div className="vtl-agent-compression-divider" data-status={waiting ? "running" : "done"}>
        <div className="vtl-agent-compression-line" />
        <span className="vtl-agent-compression-label">
          {waiting && <span className="vtl-agent-compression-spinner" aria-hidden />}
          {event.title}
        </span>
        <div className="vtl-agent-compression-line" />
      </div>
      {waiting && event.detail && <div className="vtl-agent-compression-detail">{event.detail}</div>}
    </article>
  )
}

/** 跑到上限停下：一张卡片，宿主给了「继续」就带一个继续按钮。 */
export function LimitRow({ event, onContinue }: { event: AgentConversationFlowEvent; onContinue?: () => void }) {
  const _t = useT(NS)
  return (
    <article className="vtl-agent-event-row" data-kind="limit">
      <div className="vtl-agent-limit-card">
        <span className="vtl-agent-limit-title">{event.title}</span>
        {event.detail && <span className="vtl-agent-limit-detail">{event.detail}</span>}
        {onContinue && (
          <Button type="button" size="sm" variant="outline" className="vtl-agent-limit-continue" onClick={onContinue}>
            <PlayIcon className="mr-1.5 size-3" />
            {event.actionLabel ?? _t("action.continue")}
          </Button>
        )}
      </div>
    </article>
  )
}
