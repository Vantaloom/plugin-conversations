// 对话流最下面：会话收件箱里还没交给智能体的东西（都已落盘在会话里，刷新、重启都还在）。
//   · 插话（智能体干活时按 Enter 发的）：像一条用户消息，下面写「未读」，在智能体读到之前可以撤回；读到后它变成
//     流里正常的一条消息（带「已读」）。
//   · 条件发送（Tab）：虚线框的用户消息，下面一行是条件，点开选条件；没选之前一直待着不发。
//   · 通知（后台命令结束等）：一行小字，等智能体读取。

import "./inbox.css"

import * as React from "react"
import { BellIcon, Clock3Icon, ClockIcon, Undo2Icon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import {
  type QueuedMessage,
  type SendTrigger,
  useConversation,
  useConversations,
} from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { type AgentDeliverableContext, UserAttachmentChip } from "../../../builtin.conversations/ui/modules/conversation-flow/api"
import { useSessionFiles } from "../../../builtin.session-files/ui/modules/session-files/api"
import { PromptTokenChips } from "../../../builtin.conversations/ui/modules/composer/prompt-tokens"
import { isRoundCutUserEvent } from "../../../builtin.conversations/ui/modules/conversation-data/round-cut"
import type { FlowFooterContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { formatRemaining, triggerFiresAt, triggerLabel } from "./trigger-label"
import { TriggerMenu } from "./trigger-menu"

export function InboxFooter({ conversationId, deliverable }: FlowFooterContext) {
  const snapshot = useConversation(conversationId)
  const conversations = useConversations()
  const items = snapshot.queued
  const lastSentAt = React.useMemo(() => {
    for (let i = snapshot.events.length - 1; i >= 0; i -= 1) {
      const ev = snapshot.events[i]!
      if (isRoundCutUserEvent(ev)) return ev.createdAt
    }
    return undefined
  }, [snapshot.events])
  const now = useTickWhile(items.some((q) => triggerFiresAt(q.trigger) !== undefined))
  const sessionFiles = useSessionFiles()
  // 撤回 = 这条消息不要了：它带的附件也从会话 downloads 里删掉（和输入框里删掉 token 一样）。没撤成（智能体
  // 已经读到了）就一个都不删——它可能正在读这些附件。
  const retract = (item: QueuedMessage) => {
    void conversations.retractQueued(conversationId, item.id).then((removed) => {
      if (!removed) return
      for (const att of item.attachments ?? []) {
        const name = (att.path ?? "").split(/[\\/]/).pop()
        if (name) sessionFiles.deleteDownload(conversationId, name)
      }
    })
  }

  if (items.length === 0) return null
  return (
    <FooterDeliverableContext.Provider value={deliverable}>
    <div data-slot="conversation-inbox" className="flex flex-col gap-3 pb-3 pt-1">
      {items.map((item) =>
        item.kind === "notice" ? (
          <NoticeLine key={item.id} item={item} />
        ) : item.kind === "interjection" ? (
          <InterjectionItem key={item.id} item={item} onRetract={() => retract(item)} />
        ) : (
          <ScheduledItem
            key={item.id}
            item={item}
            now={now}
            lastSentAt={lastSentAt}
            onPick={(trigger) => conversations.setSendTrigger(conversationId, item.id, trigger)}
            onSendNow={() => conversations.nudge(conversationId, item.id)}
            onRetract={() => retract(item)}
          />
        )
      )}
    </div>
    </FooterDeliverableContext.Provider>
  )
}

function PendingBubble({ item, scheduled }: { item: QueuedMessage; scheduled?: boolean }) {
  const deliverable = React.useContext(FooterDeliverableContext)
  return (
    <div className={cn("vtl-agent-user-message-wrap", scheduled && "vtl-inbox-scheduled")}>
      {item.attachments && item.attachments.length > 0 ? (
        <div className="vtl-inbox-pending-chips mb-1.5 flex flex-wrap justify-end gap-2">
          {item.attachments.map((attachment, index) => (
            <UserAttachmentChip key={index} attachment={attachment} deliverable={deliverable} />
          ))}
        </div>
      ) : null}
      {item.content ? (
        <div className="vtl-agent-user-message vtl-inbox-pending">
          <div className="vtl-agent-user-message-body">
            <PromptTokenChips
              text={item.content}
              resolveAttachmentToken={(label) => {
                const att = item.attachments?.find((a) => a.label === label)
                return att ? { name: att.name, kind: att.kind } : undefined
              }}
            />
          </div>
        </div>
      ) : null}
    </div>
  )
}

const FooterDeliverableContext = React.createContext<AgentDeliverableContext | undefined>(undefined)

function InterjectionItem({ item, onRetract }: { item: QueuedMessage; onRetract: () => void }) {
  const _t = useT(NS)
  const pending = item.id.startsWith("pending-")
  return (
    <div className="flex flex-col items-end gap-1">
      <PendingBubble item={item} />
      <div className="flex items-center gap-1.5 pr-1 text-caption text-muted-foreground">
        <Clock3Icon className="size-3" aria-hidden />
        <span>{_t("interjection.unread")}</span>
        <button
          type="button"
          disabled={pending}
          onClick={onRetract}
          className="vtl-press flex items-center gap-0.5 rounded-sm px-1 hover:text-foreground disabled:opacity-50"
        >
          <Undo2Icon className="size-3" aria-hidden />
          {_t("interjection.retract")}
        </button>
      </div>
    </div>
  )
}

function ScheduledItem({
  item,
  now,
  lastSentAt,
  onPick,
  onSendNow,
  onRetract,
}: {
  item: QueuedMessage
  now: number
  lastSentAt: number | undefined
  onPick: (trigger: SendTrigger | undefined) => void
  onSendNow: () => void
  onRetract: () => void
}) {
  const _t = useT(NS)
  const [askingPattern, setAskingPattern] = React.useState(false)
  const [pattern, setPattern] = React.useState(item.trigger?.pattern ?? "")
  const firesAt = triggerFiresAt(item.trigger)
  const pending = item.id.startsWith("pending-")
  return (
    <div className="flex flex-col items-end gap-1">
      <PendingBubble item={item} scheduled />
      {askingPattern ? (
        <input
          autoFocus
          value={pattern}
          onChange={(event) => setPattern(event.target.value)}
          onBlur={() => setAskingPattern(false)}
          onKeyDown={(event) => {
            if (event.key === "Escape") setAskingPattern(false)
            if (event.key === "Enter" && !event.nativeEvent.isComposing && pattern.trim()) {
              event.preventDefault()
              onPick({ kind: "output_match", pattern: pattern.trim() })
              setAskingPattern(false)
            }
          }}
          placeholder={_t("pattern.placeholder")}
          className="h-7 w-80 max-w-full rounded-lg border border-border bg-background px-2.5 text-label outline-none focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
        />
      ) : (
        <TriggerMenu
          trigger={item.trigger}
          lastSentAt={lastSentAt}
          onPick={onPick}
          onAskPattern={() => setAskingPattern(true)}
          onSendNow={onSendNow}
          onRetract={onRetract}
        >
          <button
            type="button"
            disabled={pending}
            className={cn(
              "vtl-press flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-caption outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring/40 aria-expanded:bg-muted disabled:opacity-50",
              item.trigger ? "text-info-ink" : "text-muted-foreground"
            )}
          >
            <ClockIcon className="size-3" aria-hidden />
            <span>{triggerLabel(item.trigger)}</span>
            {firesAt !== undefined ? (
              <span className="tabular-nums text-muted-foreground">
                {_t("trigger.remaining", { time: formatRemaining(firesAt - now) })}
              </span>
            ) : null}
          </button>
        </TriggerMenu>
      )}
    </div>
  )
}

function NoticeLine({ item }: { item: QueuedMessage }) {
  const _t = useT(NS)
  return (
    <Hint label={item.content} side="top">
      <div className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
        <BellIcon className="size-3 shrink-0" aria-hidden />
        <span className="truncate">{item.sourceLabel || item.source}</span>
        <span className="shrink-0">· {_t("notice.waiting")}</span>
      </div>
    </Hint>
  )
}

/** 有倒计时要走时每秒刷新一次，没有就不起定时器。 */
function useTickWhile(active: boolean): number {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    if (!active) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [active])
  return now
}
