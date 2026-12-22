// 来信气泡、带收件条目的系统消息卡片、同伴编排调用（从旧版 misc-lines 原样搬来）。

import { InboxIcon, MailIcon } from "lucide-react"
import { activatableProps } from "@vantaloom/ui/lib/activatable"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import {
  type AgentConversationFlowEvent,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  isRunningToolEvent,
  NotePeekRow,
  orchestrationHint,
  stripPlanGlyph,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS, MESSAGES } from "./i18n"
import { unwrapMailEnvelope } from "./mail-envelope"

// 收件条目的发件人标签：kind → 「同伴/同伴回报/聊天室/用户插话」+ 展示名。
function noteEntrySenderLabel(entry: {
  kind?: string
  from?: string
  fromTitle?: string
}): string {
  const name =
    entry.fromTitle?.trim() || (entry.from ? entry.from.slice(0, 8) : "")
  switch (entry.kind) {
    case "peer":
      return name ? t(NS, "sender.peerNamed", { name }) : t(NS, "sender.peer")
    case "peer-report":
      return name ? t(NS, "sender.peerReportNamed", { name }) : t(NS, "sender.peerReport")
    case "chat-user":
      return t(NS, "sender.chatUser")
    case "parent":
      return name ? t(NS, "sender.parentNamed", { name }) : t(NS, "sender.parent")
    case "childmsg":
      // 子代理运行途中主动发来的消息。名字就是那个子代理的显示名。
      return name ? t(NS, "sender.subagentNamed", { name }) : t(NS, "sender.subagent")
    case "mail":
      // 信箱送达的信（vantaloom_mail 第 2 期起）：后端把标题拼好了——各生产者的
      // 标题本来就点了发件人（「子代理「探索 A」已完成」「同伴「X」发来消息」），
      // 这里不再叠前缀。
      return entry.fromTitle?.trim() || t(NS, "sender.mail")
    case "subagent-done":
      // 后台子代理的完成/失败/中断通知。后端已把终态拼进 name
      // （「探索 · 已完成」），这里不再叠一层前缀——「子代理 · 探索 · 已完成」
      // 读起来是三段废话。
      return name || t(NS, "sender.subagentDone")
    default:
      return t(NS, "sender.userNudge")
  }
}

// 频道的中文名（信气泡头像的悬停说明）。不认识的频道原样显示。
const MAIL_CHANNEL_LABEL: Record<string, string> = {
  direct: MESSAGES.zh["kind.dm"],
  reports: MESSAGES.zh["kind.report"],
  approval: MESSAGES.zh["kind.approval"],
  system: MESSAGES.zh["kind.system"],
  hooks: "Hook",
  watchdog: MESSAGES.zh["kind.fallbackAlert"],
  reminders: MESSAGES.zh["kind.alert"],
  project: MESSAGES.zh["kind.project"],
  tools: MESSAGES.zh["kind.tool"],
  machines: MESSAGES.zh["kind.machine"],
  files: MESSAGES.zh["kind.file"],
}

// 正文的第一行（一行缩略里没有标题时拿它当摘要）。
function firstLine(text: string): string {
  return text.split("\n").find((line) => line.trim())?.trim() ?? ""
}

// MailBubble：信箱送达的一封信（vantaloom_mail 第 4 期「信都显示成气泡」）。
// #150 起默认**一行**：信箱头像（按频道着色）+ 类别 + 发件人 + 标题，一眼知道「谁发了
// 什么类别的消息」；悬停上下展开看全文（rows/note-peek.tsx）。
function MailBubble({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const channel = event.mailChannel ?? ""
  const channelLabel = MAIL_CHANNEL_LABEL[channel] ?? channel
  const from = event.mailFrom?.trim() ?? ""
  const body = unwrapMailEnvelope(event.detail ?? event.noteEntries?.[0]?.body ?? "").body
  const subject = event.title?.trim() || firstLine(body) || _t("sender.mail")
  const label = [
    channelLabel ? _t("channel.named", { channel: channelLabel }) : _t("kind.inbox"),
    from ? _t("from.named", { from }) : "",
    subject,
  ]
    .filter(Boolean)
    .join(" · ")
  return (
    <NotePeekRow
      rowId={event.id}
      kind="mail"
      label={label}
      line={
        <>
          <span className="vtl-agent-mail-avatar" data-channel={channel || undefined}>
            <MailIcon className="size-3" />
          </span>
          {channelLabel ? <span className="vtl-note-peek-tag">{channelLabel}</span> : null}
          {from ? <span className="vtl-note-peek-from">{from}</span> : null}
          <span className="vtl-note-peek-sum">{subject}</span>
        </>
      }
    >
      <div className="vtl-note-peek-body">
        <div className="vtl-note-peek-meta">
          <MailIcon className="size-3" />
          <span>{[channelLabel ? _t("channel.named", { channel: channelLabel }) : _t("kind.inbox"), from].filter(Boolean).join(" · ")}</span>
        </div>
        <div className="vtl-note-peek-subject">{event.title?.trim() || _t("sender.mail")}</div>
        {body ? <p className="vtl-note-peek-text">{body}</p> : null}
      </div>
    </NotePeekRow>
  )
}

// SystemInboxCard renders an inbox-carrying system note（同伴消息/同伴回报/
// 聊天室发言送达）as a reader-friendly tinted card：每个条目 = 发件人 chip +
// 干净正文（长正文折叠，点击展开）。发给 agent 的原文（含 [] 框架与回复指引）
// 收在「原文」开关后面——那是给模型读的，不占用户视野。
// #150 起默认也是一行（类别 + 第一位发件人 + 标题 + 条数），展开后才是下面这张卡。
function SystemInboxCard({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  // 一行里有两类互不相干的开关（原文 / 每条收件的正文折叠），所以 rowId 要
  // 带显式后缀，见 row-open-state.tsx 对 rowId 的要求。
  const [rawOpen, setRawOpen] = useRowOpen(`${event.id}:raw`)
  const entries = event.noteEntries ?? []
  const detail = event.detail?.trim() ?? ""
  const first = entries[0]
  const sender = first ? noteEntrySenderLabel(first) : ""
  const subject = event.title?.trim() || firstLine(first?.body ?? "") || _t("kind.received")
  return (
    <NotePeekRow
      rowId={event.id}
      kind="system-note"
      label={[sender, subject].filter(Boolean).join(" · ")}
      line={
        <>
          <span className="vtl-agent-mail-avatar" data-channel={event.noteKind === "childmsg" || event.noteKind === "subagent-done" ? "reports" : undefined}>
            <InboxIcon className="size-3" />
          </span>
          <span className="vtl-note-peek-tag">{_t("kind.received")}</span>
          {sender ? <span className="vtl-note-peek-from">{sender}</span> : null}
          <span className="vtl-note-peek-sum">{subject}</span>
          {entries.length > 1 ? (
            <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{entries.length}  {_t("unit.messages")}</span>
          ) : null}
        </>
      }
    >
      {/*
        data-note-kind 让 CSS 按来源换色：agent↔agent 的消息
        （childmsg = 子代理来信）走 teal 系，与「收件箱」那类系统提醒
        （同伴消息/聊天室送达，indigo 系）一眼分开——它们是两回事：一个是
        指挥链内部的往来，一个是外面送进来的东西。
      */}
      <div className="vtl-agent-system-card" data-note-kind={event.noteKind}>
        <div className="vtl-agent-system-card-head">
          <InboxIcon className="size-3.5" />
          <span className="min-w-0 flex-1 truncate">{event.title}</span>
          {detail ? (
            <Hint label={rawOpen ? _t("action.hideRaw") : _t("action.viewRaw")} side="top">
              <button
                type="button"
                className="vtl-agent-system-raw-toggle"
                onClick={() => setRawOpen(!rawOpen)}
                aria-expanded={rawOpen}
              >
                {_t("label.raw")}</button>
            </Hint>
          ) : null}
        </div>
        {entries.map((entry, index) => (
          <SystemInboxEntry
            key={index}
            rowId={`${event.id}:entry:${index}`}
            entry={entry}
          />
        ))}
        {rawOpen && detail ? (
          <div className="vtl-agent-system-card-raw">{detail}</div>
        ) : null}
      </div>
    </NotePeekRow>
  )
}

// 单个收件条目：发件人 chip + 正文；超过折叠行数时点击整条展开/收起。
function SystemInboxEntry({
  rowId,
  entry,
}: {
  /** 展开态在容器行表里的键（一张卡里有多条收件）。 */
  rowId: string
  entry: NonNullable<AgentConversationFlowEvent["noteEntries"]>[number]
}) {
  const _t = useT(NS)
  const [expanded, setExpanded] = useRowOpen(rowId)
  const body = entry.body?.trim() ?? ""
  // 只有较长的正文才需要折叠交互（阈值按行数近似：字符数粗估）。
  const clampable = body.length > 220 || body.split("\n").length > 6
  return (
    <div className="vtl-agent-system-entry">
      <span className="vtl-agent-system-entry-sender">
        {noteEntrySenderLabel(entry)}
      </span>
      <Hint label={clampable ? (expanded ? _t("action.collapse") : _t("action.expand")) : undefined} side="top">
        <p
          {...activatableProps}
          className="vtl-agent-system-entry-body"
          data-clamped={clampable && !expanded ? "true" : undefined}
          onClick={clampable ? () => setExpanded(!expanded) : undefined}
          role={clampable ? "button" : undefined}
        >
          {body}
        </p>
      </Hint>
    </div>
  )
}

// OrchestrationEventLine renders a vantaloom_agent ("同伴") / vantaloom_kanban
// ("看板") tool-call event with the SAME single-line + click-to-expand chrome as
// the skill / memory / browser tool lines: a bold category followed by the
// concise emoji-free action (the backend title), plus a small inline hint —
// 已送达/已唤醒/已排队 for a peer message, #issue + status for a kanban action —
// and the event detail in the expanded area. Folds into tool groups like skill/
// memory (added to GROUPABLE_TOOL_KINDS).
function OrchestrationEventLine({
  event,
}: {
  event: AgentConversationFlowEvent
}) {
  const _t = useT(NS)
  // 展开态归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id)
  const category = event.kind === "agent" ? _t("sender.peer") : _t("kind.board")
  const action = stripPlanGlyph(event.title)
  const detail = event.detail?.trim() ?? ""
  // 运行中（0.15.31 内联工具占位行）：类目词发光、不可展开，与其他工具行一致。
  const running = isRunningToolEvent(event)
  const hasExpandable = Boolean(detail) && !running
  const hint = orchestrationHint(event)

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton
        expandable={hasExpandable}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span className={cn(running && "vtl-shiny-text")}>{category}</span>
        {action}
        {hint ? (
          <em className="ml-1.5 text-caption text-muted-foreground/80 not-italic">
            {hint}
          </em>
        ) : null}
      </FlowLineButton>
      {hasExpandable ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open
              ? "translate-y-0 grid-rows-[1fr] opacity-100"
              : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <div className={EXPANDED_TOOL_DETAIL_CLASS}>
              <p className="break-words whitespace-pre-wrap">{detail}</p>
            </div>
          </div>
        </div>
      ) : null}
    </article>
  )
}

export { MailBubble, SystemInboxCard, OrchestrationEventLine }
