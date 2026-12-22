// 跨会话调度工具的一行（任何智能体调都一样）：「同伴 发消息给 <对方标题>」+ 行尾「已送达 / 已唤醒 / 已排队 · 等回音」。
// 发信那一行点开是这封信的 Markdown 渲染（和来信行的正文一样限高可滚，只是没有对方头像）；别的动作点开是工具结果原文。
// 对方标题按 id 从会话列表里取（随对方改名更新；被删了就显示 id）。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { useConversationList } from "../../modules/conversation-data/api"
import {
  type AgentConversationFlowEvent,
  AgentMarkdown,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  ThoughtScrollBox,
  isRunningToolEvent,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { peerHintKeys, peerLabelKey, peerOrchestrationOf } from "./peer-orchestration-model"

export function PeerOrchestrationLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const [open, setOpen] = useRowOpen(event.id)
  const records = useConversationList()
  const o = peerOrchestrationOf(event)
  if (!o) return null
  const peerId = o.peerConversationId ?? ""
  // 新建会话：调用返回前还不知道建出来的是哪个，先按给的标题说。
  const peerName = (peerId && records.find((r) => r.id === peerId)?.title?.trim()) || (o.action === "create" ? (o.title ?? "") : peerId)
  const running = isRunningToolEvent(event)
  const isMessage = o.action === "send"
  const body = isMessage ? (o.message ?? "").trim() : (event.detail ?? "").trim()
  const expandable = Boolean(body) && (isMessage || !running)
  const hint = peerHintKeys(o).map((k) => _t(k)).join(" · ")

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      {/* 状态（已唤醒 · 等回音）放在按钮外的行尾：对方标题再长也是标题先渐隐，状态一直看得见。 */}
      <FlowLineButton
        expandable={expandable}
        open={open}
        onToggle={() => setOpen(!open)}
        trailing={
          hint ? (
            <em className="flex-none whitespace-nowrap text-caption text-muted-foreground/80 not-italic">{hint}</em>
          ) : undefined
        }
      >
        <span className={cn(running && "vtl-shiny-text")}>{_t("sender.peer")}</span>
        {_t(peerLabelKey(o), { name: peerName, title: o.title ?? "" })}
      </FlowLineButton>
      {expandable ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open ? "translate-y-0 grid-rows-[1fr] opacity-100" : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            {isMessage ? (
              <ThoughtScrollBox isStreaming={false} contentKey={body} className="vtl-mail-body vtl-agent-thought-scroll">
                <AgentMarkdown content={body} />
              </ThoughtScrollBox>
            ) : (
              <div className={EXPANDED_TOOL_DETAIL_CLASS}>
                <p className="break-words whitespace-pre-wrap">{body}</p>
              </div>
            )}
          </div>
        </div>
      ) : null}
    </article>
  )
}
