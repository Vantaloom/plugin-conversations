import * as React from "react"
import { cn } from "@vantaloom/ui/lib/utils"
import { AgentMarkdown } from "../markdown"
import { isRunningToolEvent } from "../helpers"
import { PathAwareTitle } from "../path-title-view"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"
import {
  failedLineLabel,
  metaStatusCode,
  retryHTTPStatus,
} from "../status-tail-text"
import { ConversationStatusTail } from "../conversation-status-tail"
import {
  ToolInterruptionBadge,
} from "./tool-interruption"
import {
  ToolRunElapsed,
} from "./tool-run-elapsed"
import { FlowLineButton } from "./flow-line"
import { ThoughtScrollBox } from "./thought-scroll-box"
import { useThoughtLabel } from "./row-lead"
import {
  displayText,
  hasTranslation,
  type AgentConversationFlowEvent,
  type AgentConversationFlowLabels,
} from "../types"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"

// --------------- 历史插件卡片行（只读） ---------------

// ActionEventLine 是无专属组件 kind 的兜底行（插件调用、plugin:* 纯文本事件、
// 未知工具等）。带 detail 时升级为思考行同款的点击展开（0.14.34 配齐工具展开
// 详情）；无 detail 保持纯文本一行。
function ActionEventLine({ event }: { event: AgentConversationFlowEvent }) {
  const tl = useTranslateLabel()
  const translated = hasTranslation(event)
  const detail = event.detail?.trim() ?? ""
  // 工具刚发起时后端就落一条只有动词+标题的占位行（还没有 detail/files），它正是
  // 走到这里。此时动词发光表示「在跑」，且不给展开——等结果到了，同一条行会带上
  // 内容改由可展开的工具行渲染，衔接是无缝的。
  const running = isRunningToolEvent(event)
  const hasDetail = detail.length > 0 && !running
  // 展开态归容器保管（见 row-open-state.tsx）：虚拟列表把行滚出去/宿主换布局
  // 都会卸掉这个组件，本地 useState 会连同用户展开的内容一起丢。
  const [open, setOpen] = useRowOpen(event.id)
  const lineClass = cn(
    "vtl-agent-action-line",
    translated && "rounded-md bg-muted p-2"
  )
  const body = (
    <>
      {event.actionLabel ? (
        <strong className={cn(running && event.toolPhase !== "approving" && "vtl-shiny-text")}>
          {tl(event.actionLabel)}
        </strong>
      ) : null}
      <PathAwareTitle title={displayText(event, "title")} />
      {event.meta ? <em>{event.meta}</em> : null}
      <ToolInterruptionBadge event={event} />
      <ToolRunElapsed running={running} phase={event.toolPhase} startedAtMs={event.shellMeta?.startedAtMs || event.startedAtMs} />
    </>
  )
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      {hasDetail ? (
        <FlowLineButton
          className={lineClass}
          expandable
          open={open}
          onToggle={() => setOpen(!open)}
        >
          {body}
        </FlowLineButton>
      ) : (
        <p className={lineClass}>{body}</p>
      )}
      {hasDetail ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity] duration-250 ease-smooth-out",
            open ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <div className="vtl-agent-thought-detail">
              <AgentMarkdown content={detail} />
            </div>
          </div>
        </div>
      ) : null}
    </article>
  )
}

// PlanEventLine renders a plan tool-call event with the SAME single-line +
// click-to-expand chrome as read/search/command tool lines: a bold category
// word (计划 / 任务) followed by a concise action, with a chevron-style toggle
// that reveals the detail (plan markdown / task ops / questions / approval
// summary / compaction summary) inside the collapsible area. The plan/spec
// viewer panes stay reachable via a "查看…" affordance inside the expanded
// content, so the open-pane click-through is preserved.
// 展开的工具调用正文（计划/浏览器/技能/记忆/同伴/看板）统一样式：与「阅读」
// 工具结果和「思考」正文一致——不带左竖线、14px 字号（text-sm）、继承字体、
// 淡灰色。此前这些行各自内联了 `border-l … text-xs`（竖线 + 12px），与阅读/
// 思考不一致，现收敛到一处。
const EXPANDED_TOOL_DETAIL_CLASS =
  "mt-1 space-y-1.5 text-sm text-muted-foreground"

// SystemNoteLine renders a system-injected user-role prompt (compaction
// continuation, hook wake-up, loop-mode auto-continue, plan-approval resume …)
// as a quiet tool-style line —「系统提醒 <title>」with the full injected text
// behind a click — instead of a user bubble, since the user didn't type it.
function SystemNoteLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  // 展开态归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id)
  const detail = event.detail?.trim() ?? ""
  return (
    <article className="vtl-agent-event-row" data-kind="system-note">
      <FlowLineButton
        expandable={Boolean(detail)}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span>{event.actionLabel ? tl(event.actionLabel) : _t("system.notice")}</span>
        {event.title}
      </FlowLineButton>
      {detail ? (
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

// 错误行（#121）：与运行中的红色重试尾巴同一种长相的**一行**——静止的红色 ×
// 点阵 + 标签 + 「× N」+「HTTP 403」+「（点击复制报错信息）」（悬停 = 完整报错）
// + 重试图标。
//
// 以前分两种形态（A7）：结束最近一次运行的那条是带「重试」的大卡片，更早的是可
// 展开的紧凑行——同一种 403 在同一个对话里长两个样子，用户看不出它们是一回事。
// 现在长相统一，区别只剩一个：**重试图标只给尾错误**（数据层派生的 isTailError）。
// 几小时前的旧错误上挂「重试」（= 从现在起重跑会话）语义是错的，这一条 A7 的
// 判断仍然成立。
// 标签只有这一轮真的重试过并用完才说「重试次数耗尽（N/N）」（failedLineLabel）。
// 相邻同类错误已在数据层折叠成一张，`repeatCount ≥ 2` 时显示「× N」。
function ErrorEventLine({
  event,
  onRetry,
}: {
  event: AgentConversationFlowEvent
  onRetry?: (event: AgentConversationFlowEvent) => void
}) {
  const detail = (event.detail ?? event.title ?? "").trim()
  const canRetry = Boolean(event.isTailError && event.retryable && onRetry)
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <ConversationStatusTail
        mode="failed"
        label={failedLineLabel(event)}
        errorDetail={detail}
        httpStatus={retryHTTPStatus(
          event.httpStatus ?? metaStatusCode(event.meta),
          detail
        )}
        repeatCount={event.repeatCount}
        onRetry={canRetry ? () => onRetry?.(event) : undefined}
      />
    </article>
  )
}

function ThoughtEventLine({
  event,
  labels,
}: {
  event: AgentConversationFlowEvent
  labels?: AgentConversationFlowLabels
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  // 「流式中默认展开、结束后默认收起」现在由**默认值**表达（用户没碰过的行
  // 跟着 isStreaming 走），不再靠 effect 把它同步进本地 state：那个 effect 每
  // 次挂载都会跑一遍，而虚拟列表滚回来 = 重新挂载——用户亲手展开的思考块因此
  // 一滚就没。展开态本身归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id, Boolean(event.isStreaming))
  const hasDetail = Boolean(event.detail?.trim())
  // 想完了就写成「思考 3s」「思考 3 次 · 12s」（几段连着的思考并成一行时，见 helpers/lead-folding.ts）；还在想时照旧。
  const settledLabel = useThoughtLabel(event.thoughtCount ?? 1, event.durationMs ?? 0)
  const title = event.isStreaming
    ? event.title ? tl(event.title, NS) : (labels?.thinking || _t("phase.thinking"))
    : settledLabel

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton
        className="vtl-agent-thought-line"
        data-streaming={event.isStreaming ? "true" : "false"}
        expandable={hasDetail}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span className={cn(event.isStreaming && "vtl-shiny-text")}>
          {title}
        </span>
        {event.meta ? <em>{event.meta}</em> : null}
        <ToolRunElapsed running={Boolean(event.isStreaming)} startedAtMs={event.startedAtMs} />
      </FlowLineButton>
      {hasDetail ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open
              ? "translate-y-0 grid-rows-[1fr] opacity-100"
              : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <ThoughtScrollBox
              isStreaming={Boolean(event.isStreaming)}
              contentKey={event.detail ?? ""}
            >
              {event.isStreaming && (event.streamOmittedChars ?? 0) > 0 ? (
                <p className="mb-1 text-caption text-muted-foreground/70">
                  {_t("thinking.collapsedPrefix")} {event.streamOmittedChars!.toLocaleString("zh-CN")}{" "}
                  {_t("thinking.collapsedSuffix")}</p>
              ) : null}
              <AgentMarkdown
                content={event.detail ?? ""}
                isStreaming={event.isStreaming}
              />
            </ThoughtScrollBox>
          </div>
        </div>
      ) : null}
    </article>
  )
}

export {
  ActionEventLine,
  SystemNoteLine,
  ErrorEventLine,
  ThoughtEventLine,
  ThoughtScrollBox,
  EXPANDED_TOOL_DETAIL_CLASS,
}
