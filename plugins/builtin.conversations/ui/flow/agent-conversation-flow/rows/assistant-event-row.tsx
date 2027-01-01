import * as React from "react"
import { ArrowUpIcon, CheckIcon, CopyIcon, GitBranchIcon } from "lucide-react"

import {
  AgentMessageAction,
  AgentMessageActions,
} from "./message-actions"
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  FlowIdentityContext,
  FlowNestedContext,
} from "../identity"
import { AgentMarkdown } from "../markdown"
import { FlowRowActionItems } from "./menu"
import {
  displayText,
  hasTranslation,
  type AgentConversationFlowEvent,
  type AgentConversationFlowLabels,
  type AgentDeliverableContext,
} from "../types"
import { SelectionContextItems } from "@vantaloom/plugin-sdk/shared/context-menu-host"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"

import { NS } from "../../i18n"
import { fmtSenderTime } from "./sender-and-design-cards"
import { prefersReducedMotion, useSmoothReveal } from "./use-smooth-reveal"
import { useReplyTiming } from "./use-reply-timing"

export const ReplyScrollTopContext = React.createContext(false)

export function AssistantEventRow({
  event,
  labels,
  showActions,
  deliverable,
  onBranchAssistantMessage,
}: {
  event: AgentConversationFlowEvent
  labels?: AgentConversationFlowLabels
  showActions?: boolean
  deliverable?: AgentDeliverableContext
  onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
}) {
  const _t = useT(NS)
  const [copied, setCopied] = React.useState(false)
  const effectiveDetail =
    event.detail && event.detail !== event.title ? event.detail : undefined
  const replyText = effectiveDetail
    ? `${event.title}\n\n${effectiveDetail}`
    : event.title
  const rawShownDetail = displayText(event, "detail")
  const shownTitle = displayText(event, "title") ?? ""
  const shownDetail =
    rawShownDetail && rawShownDetail !== shownTitle ? rawShownDetail : undefined
  const shownText = shownDetail
    ? `${shownTitle}${shownTitle ? "\n\n" : ""}${shownDetail}`
    : shownTitle
  const revealedText = useSmoothReveal(shownText, Boolean(event.isStreaming))
  const revealing = revealedText.length < shownText.length
  useReplyTiming(event.id, shownText, Boolean(event.isStreaming), revealing)
  const canBranch = Boolean(onBranchAssistantMessage)
  const canScrollTop = React.useContext(ReplyScrollTopContext)
  const articleRef = React.useRef<HTMLElement | null>(null)
  const identity = React.useContext(FlowIdentityContext)
  const nested = React.useContext(FlowNestedContext)
  const withHeader = Boolean(identity) && !nested
  const busy = Boolean(event.isStreaming) || revealing
  const hasTime = typeof event.createdAt === "number" && event.createdAt > 0

  const live = withHeader && Boolean(event.liveRound)
  const spokeRef = React.useRef(false)
  if (shownText.trim()) spokeRef.current = true
  const waiting = live && !shownText.trim() && !spokeRef.current
  const [leaving, setLeaving] = React.useState<{ id: string; text: string } | null>(
    null
  )
  const lastShownRef = React.useRef({ id: event.id, text: revealedText })
  const leaveTimerRef = React.useRef<number | null>(null)
  React.useLayoutEffect(() => {
    const last = lastShownRef.current
    if (live && last.id !== event.id && last.text.trim()) {
      setLeaving(last)
      if (leaveTimerRef.current) window.clearTimeout(leaveTimerRef.current)
      leaveTimerRef.current = window.setTimeout(() => {
        leaveTimerRef.current = null
        setLeaving(null)
      }, 180)
    }
    lastShownRef.current = { id: event.id, text: revealedText }
  })
  React.useEffect(
    () => () => {
      if (leaveTimerRef.current) window.clearTimeout(leaveTimerRef.current)
    },
    []
  )

  async function copyReply() {
    const ok = await copyTextToClipboard(replyText ?? "")
    if (!ok) {
      toast.error(_t("copy.failed"))
      return
    }
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1500)
  }

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <article
          ref={articleRef}
          className={cn(
            "vtl-agent-event-row group",
            withHeader && "vtl-msg",
            nested === "round" && identity && "vtl-msg-in-round"
          )}
          data-kind={event.kind}
          data-live-wait={waiting ? "" : undefined}
          style={
            identity
              ? ({ "--h": identity.hue } as React.CSSProperties)
              : undefined
          }
        >
          {withHeader ? (
            <>
              <div className="vtl-msg-avatar" aria-hidden>
                {identity!.renderAvatar({ size: 28, animate: waiting })}
                {live && (event.roundMailCount ?? 0) > 0 ? (
                  <Hint
                    label={_t("mail.roundCount", {
                      count: event.roundMailCount ?? 0,
                    })}
                    side="top"
                  >
                    <span className="vtl-msg-badge">
                      {(event.roundMailCount ?? 0) > 9
                        ? "+"
                        : event.roundMailCount}
                    </span>
                  </Hint>
                ) : null}
              </div>
              <div className="vtl-msg-head">
                <Hint
                  label={(() => {
                    const raw =
                      event.modelRef?.trim() || identity?.defaultModelLabel?.trim() || ""
                    if (!raw) return undefined
                    const sep = raw.indexOf("::")
                    return (sep >= 0 ? raw.slice(sep + 2) : raw).trim() || undefined
                  })()}
                  side="top"
                >
                  <span className="vtl-msg-name">{identity!.name}</span>
                </Hint>
                {live && event.liveActivity ? <span className="vtl-msg-time">{event.liveActivity}</span> : null}
                {hasTime ? (
                  <Hint label={event.modelLabel?.trim() || undefined} side="top">
                    <span className="vtl-msg-time">
                      {fmtSenderTime(event.createdAt!)}
                    </span>
                  </Hint>
                ) : null}
              </div>
              {busy || live ? null : (
                <div className="vtl-msg-actions">
                  <Hint
                    label={
                      copied
                        ? _t("copy.copied")
                        : (labels?.copyReply ?? _t("copy.copy"))
                    }
                    side="top"
                  >
                    <button
                      type="button"
                      aria-label={labels?.copyReply ?? _t("copy.copy")}
                      onClick={() => void copyReply()}
                    >
                      {copied ? (
                        <CheckIcon className="vtl-pop-in" />
                      ) : (
                        <CopyIcon />
                      )}
                    </button>
                  </Hint>
                  {canBranch ? (
                    <Hint
                      label={labels?.branch ?? _t("action.forkHere")}
                      side="top"
                    >
                      <button
                        type="button"
                        aria-label={labels?.branch ?? _t("action.forkHere")}
                        onClick={() => onBranchAssistantMessage?.(event)}
                      >
                        <GitBranchIcon />
                      </button>
                    </Hint>
                  ) : null}
                  {canScrollTop ? (
                    <Hint
                      label={
                        labels?.scrollReplyToTop ??
                        _t("action.scrollToReplyTop")
                      }
                      side="top"
                    >
                      <button
                        type="button"
                        aria-label={
                          labels?.scrollReplyToTop ??
                          _t("action.scrollToReplyTop")
                        }
                        onClick={() =>
                          articleRef.current?.scrollIntoView({
                            block: "start",
                            behavior: prefersReducedMotion()
                              ? "auto"
                              : "smooth",
                          })
                        }
                      >
                        <ArrowUpIcon />
                      </button>
                    </Hint>
                  ) : null}
                </div>
              )}
            </>
          ) : null}
          <div
            data-streaming={event.isStreaming || revealing ? "true" : "false"}
            className={cn(
              withHeader && "vtl-msg-body",
              hasTranslation(event) && "rounded-md bg-muted p-2"
            )}
          >
            {leaving ? (
              <div
                key={`leave-${leaving.id}`}
                className="vtl-msg-text vtl-msg-leaving"
                aria-hidden
              >
                <AgentMarkdown content={leaving.text} deliverable={deliverable} />
              </div>
            ) : null}
            <div
              key={event.id}
              className={cn(
                withHeader && "vtl-msg-text",
                live && "vtl-msg-enter"
              )}
            >
              <AgentMarkdown
                content={revealedText}
                isStreaming={Boolean(event.isStreaming) || revealing}
                deliverable={deliverable}
              />
            </div>
          </div>
          {withHeader || event.isStreaming || revealing || !showActions ? null : (
            <div className="mt-0.5 flex items-center gap-1.5">
              {typeof event.createdAt === "number" && event.createdAt > 0 ? (
                <span className="text-caption leading-none text-muted-foreground/60 tabular-nums">
                  {fmtSenderTime(event.createdAt)}
                </span>
              ) : null}
              {event.modelLabel?.trim() ? (
                <span className="min-w-0 truncate text-caption leading-none text-muted-foreground/60">
                  {event.modelLabel.trim()}
                </span>
              ) : null}
              <AgentMessageActions
                className={cn(
                  "gap-0.5 transition-opacity",
                  "opacity-0 group-hover:opacity-100 focus-within:opacity-100"
                )}
              >
                <Hint
                  label={
                    copied
                      ? _t("copy.copied")
                      : (labels?.copyReply ?? _t("copy.copy"))
                  }
                  side="top"
                >
                  <AgentMessageAction
                    type="button"
                    aria-label={labels?.copyReply ?? _t("copy.copy")}
                    onClick={() => void copyReply()}
                  >
                    {copied ? (
                      <CheckIcon className="vtl-pop-in" />
                    ) : (
                      <CopyIcon />
                    )}
                  </AgentMessageAction>
                </Hint>
                {canBranch ? (
                  <Hint
                    label={labels?.branch ?? _t("action.forkHere")}
                    side="top"
                  >
                    <AgentMessageAction
                      type="button"
                      aria-label={labels?.branch ?? _t("action.forkHere")}
                      onClick={() => onBranchAssistantMessage?.(event)}
                    >
                      <GitBranchIcon />
                    </AgentMessageAction>
                  </Hint>
                ) : null}
                {canScrollTop ? (
                  <Hint
                    label={
                      labels?.scrollReplyToTop ?? _t("action.scrollToReplyTop")
                    }
                    side="top"
                  >
                    <AgentMessageAction
                      type="button"
                      aria-label={
                        labels?.scrollReplyToTop ??
                        _t("action.scrollToReplyTop")
                      }
                      onClick={() =>
                        articleRef.current?.scrollIntoView({
                          block: "start",
                          behavior: prefersReducedMotion() ? "auto" : "smooth",
                        })
                      }
                    >
                      <ArrowUpIcon />
                    </AgentMessageAction>
                  </Hint>
                ) : null}
              </AgentMessageActions>
            </div>
          )}
        </article>
      </ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.reply", id: event.id }} className="min-w-44">
        <SelectionContextItems />
        <ContextMenuItem
          disabled={!replyText?.trim()}
          onSelect={() => void copyReply()}
        >
          <CopyIcon />
          {_t("copy.reply")}
        </ContextMenuItem>
        {canBranch && !busy && !live ? (
          <ContextMenuItem onSelect={() => onBranchAssistantMessage?.(event)}>
            <GitBranchIcon />
            {labels?.branch ?? _t("action.forkHere")}
          </ContextMenuItem>
        ) : null}
        {canScrollTop ? (
          <ContextMenuItem
            onSelect={() =>
              articleRef.current?.scrollIntoView({
                block: "start",
                behavior: prefersReducedMotion() ? "auto" : "smooth",
              })
            }
          >
            <ArrowUpIcon />
            {labels?.scrollReplyToTop ?? _t("action.scrollToReplyTop")}
          </ContextMenuItem>
        ) : null}
        <FlowRowActionItems event={event} />
      </ContextMenuContent>
    </ContextMenu>
  )
}

export function CompactionHandoffLine({
  event,
}: {
  event: AgentConversationFlowEvent
}) {
  const _t = useT(NS)
  const [open, setOpen] = useRowOpen(event.id)
  const body = displayText(event, "title") ?? event.title ?? ""
  const hasBody = Boolean(body.trim())

  return (
    <article className="vtl-agent-event-row" data-kind="compaction-handoff">
      <button
        type="button"
        className="vtl-agent-thought-line"
        data-streaming="false"
        aria-expanded={open}
        onClick={() => hasBody && setOpen(!open)}
      >
        <span>
          {_t("handoff.title")}
          {open ? "" : _t("handoff.clickExpand")}
        </span>
      </button>
      {hasBody ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open
              ? "translate-y-0 grid-rows-[1fr] opacity-100"
              : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <div className="vtl-agent-thought-detail">
              <AgentMarkdown content={body} isStreaming={event.isStreaming} />
            </div>
          </div>
        </div>
      ) : null}
    </article>
  )
}
