import * as React from "react"


import { MailBubble } from "./inbox-rows"
import { unwrapMailEnvelope } from "./mail-envelope"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  AgentMarkdown,
  FlowIdentityContext,
  FlowLineButton,
  FlowNestedContext,
  ThoughtScrollBox,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { t, useLocale, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

// 别的会话（另一个 agent）在这一轮里发来的信（2026-12-01 用户定的样子）。和它自己说的话一样，在「工作了 / 工作中」
// 组的竖线上挂一个定位点——但用的是**对方**的头像；那一行不直接摆信的内容，而是「来自 某某 的消息」（名字带对方
// 头像的色相），点开才看正文：和思考一样限高、在框里滚，里面完整渲染 Markdown。这一轮收到几封，组下面那块消息
// 的头像右上角就挂几的红点（helpers 的 buildLiveRound 数，user-assistant.tsx 画）。
// 宿主没给身份（没有头像体系）时照旧版画成信气泡。

// 发信会话：信封给出它的统一 id 与标题（跨会话来信）；子代理来信与旧数据用事件上的 mailFrom。
function mailSender(event: AgentConversationFlowEvent, envelope: { from?: string; title?: string }): { id: string; name: string } {
  const entry = event.noteEntries?.[0]
  const name = event.mailFrom?.trim() || envelope.title?.trim() || entry?.fromTitle?.trim() || t(NS, "sender.otherSession")
  const envelopeId = envelope.from?.startsWith("conv-") ? envelope.from : undefined
  return { id: event.mailFromId?.trim() || envelopeId || entry?.from?.trim() || name, name }
}

function PeerMailLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const locale = useLocale()
  const identity = React.useContext(FlowIdentityContext)!
  const nested = React.useContext(FlowNestedContext)
  const [open, setOpen] = useRowOpen(event.id)
  // 信封标签与给智能体的回信提示不给人看，只显示信的正文。
  const envelope = unwrapMailEnvelope(event.detail ?? event.noteEntries?.[0]?.body ?? "")
  const sender = mailSender(event, envelope)
  const body = envelope.body

  return (
    <article
      className={cn("vtl-agent-event-row", nested === "round" && "vtl-msg-in-round")}
      data-kind={event.kind}
      data-marker-from={sender.id}
    >
      <FlowLineButton
        className="vtl-agent-thought-line vtl-mail-line"
        expandable={Boolean(body)}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        {locale === "en" ? (
          <>
            <span>{_t("from.messageSuffix")} {_t("from.prefix")}</span>
            <em className="vtl-mail-from" style={{ "--h": identity.peerHue(sender.id) } as React.CSSProperties}>
              {sender.name}
            </em>
          </>
        ) : (
          <>
            <span>{_t("from.prefix")}</span>
            <em className="vtl-mail-from" style={{ "--h": identity.peerHue(sender.id) } as React.CSSProperties}>
              {sender.name}
            </em>
            <span>{_t("from.messageSuffix")}</span>
          </>
        )}
      </FlowLineButton>
      {body ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open ? "translate-y-0 grid-rows-[1fr] opacity-100" : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <ThoughtScrollBox isStreaming={false} contentKey={body} className="vtl-mail-body vtl-agent-thought-scroll">
              <AgentMarkdown content={body} />
            </ThoughtScrollBox>
          </div>
        </div>
      ) : null}
    </article>
  )
}

/** 信箱送达的信：有身份（工作台）就画成「来自 某某 的消息」，没有就是旧版的信气泡。 */
export function MailRow({ event }: { event: AgentConversationFlowEvent }) {
  const identity = React.useContext(FlowIdentityContext)
  return identity ? <PeerMailLine event={event} /> : <MailBubble event={event} />
}
