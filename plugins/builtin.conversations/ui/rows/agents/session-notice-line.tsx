import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  AgentMarkdown,
  FlowLineButton,
  ThoughtScrollBox,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { sessionNoticeOf } from "./mail-envelope"

// 回音通知（L18 notify_on_response：被订阅的会话停下 / 在等它的用户 / 被删 / 订阅过期 / 重启）。行就是
// 「唤醒 · 会话「…」停下了」；点开只看对方最后那条回复的开头（Markdown），通知里给智能体的信封和英文不给人看。
// 没带回复的通知（删除、过期）不能展开：行标题已经说完了。
export function SessionNoticeLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const [open, setOpen] = useRowOpen(event.id)
  const reply = sessionNoticeOf(event.detail ?? "")?.reply

  return (
    <article className="vtl-agent-event-row" data-kind="system-note">
      <FlowLineButton expandable={Boolean(reply)} open={open} onToggle={() => setOpen(!open)}>
        <span>{event.actionLabel ?? _t("notice.label")}</span>
        {event.title}
      </FlowLineButton>
      {reply ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open ? "translate-y-0 grid-rows-[1fr] opacity-100" : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <ThoughtScrollBox isStreaming={false} contentKey={reply} className="vtl-agent-thought-scroll">
              <AgentMarkdown content={reply} />
            </ThoughtScrollBox>
          </div>
        </div>
      ) : null}
    </article>
  )
}
