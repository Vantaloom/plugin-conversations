import * as React from "react"
import type { FlowRollbackAction } from "../types"
import { CheckCheckIcon, CheckIcon, ChevronDownIcon, ClockIcon, CopyIcon, Undo2Icon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { HoldConfirmItem } from "@vantaloom/plugin-sdk/shared/hold-confirm-item"
import { resolveInlineRollbackMode } from "../helpers/rollback-button"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { isRoundCutUserEvent } from "../../../modules/conversation-data/round-cut"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  attachmentImageSrc,
  FlowRowActionItems,
  UserAttachmentChip,
} from "./menu"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowLabels,
  AgentDeliverableContext,
} from "../types"
import { userBubblePreview } from "../user-bubble-preview"
import { SelectionContextItems } from "@vantaloom/plugin-sdk/shared/context-menu-host"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { PromptTokenChips } from "../../../modules/composer/prompt-tokens"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"

import { NS } from "../../i18n"
import {
  DesignChangeCard,
  ExternalSenderBadge,
  SenderCard,
} from "./sender-and-design-cards"

const USER_BUBBLE_COLLAPSED_PX = 211
const USER_BUBBLE_COLLAPSE_SLACK_PX = 54

const MEASURED_LONG = new Map<string, boolean>()
const MEASURED_LONG_LIMIT = 2000

function rememberMeasuredLong(rowId: string, long: boolean) {
  MEASURED_LONG.delete(rowId)
  MEASURED_LONG.set(rowId, long)
  if (MEASURED_LONG.size > MEASURED_LONG_LIMIT) {
    const oldest = MEASURED_LONG.keys().next().value
    if (oldest !== undefined) MEASURED_LONG.delete(oldest)
  }
}

function UserMessageBubble({
  rowId,
  className,
  text,
  renderText,
}: {
  rowId: string
  className?: string
  text: string
  renderText: (text: string) => React.ReactNode
}) {
  const _t = useT(NS)
  const [expanded, setExpanded] = useRowOpen(`${rowId}:full`)
  const preview = React.useMemo(() => userBubblePreview(text), [text])
  const [measuredLong, setLong] = React.useState(
    () => MEASURED_LONG.get(rowId) ?? false
  )
  const long = preview.truncated || measuredLong
  const observerRef = React.useRef<ResizeObserver | null>(null)

  const bodyRef = React.useCallback(
    (node: HTMLDivElement | null) => {
      observerRef.current?.disconnect()
      observerRef.current = null
      if (!node) return
      const measure = () => {
        const next =
          node.scrollHeight >
          USER_BUBBLE_COLLAPSED_PX + USER_BUBBLE_COLLAPSE_SLACK_PX
        rememberMeasuredLong(rowId, next)
        setLong(next)
      }
      measure()
      if (typeof ResizeObserver === "undefined") return
      observerRef.current = new ResizeObserver(measure)
      observerRef.current.observe(node)
    },
    [rowId]
  )

  return (
    <div className={cn("vtl-agent-user-message", className)}>
      <div
        ref={bodyRef}
        className="vtl-agent-user-message-body"
        data-clamped={expanded ? undefined : long ? "true" : "fit"}
      >
        {renderText(expanded ? text : preview.text)}
      </div>
      {long ? (
        <button
          type="button"
          className="vtl-agent-user-message-toggle"
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? _t("action.collapse") : _t("action.expandFull")}
          <ChevronDownIcon
            className={cn(
              "size-3 transition-transform duration-150 ease-smooth-out",
              expanded && "rotate-180"
            )}
          />
        </button>
      ) : null}
    </div>
  )
}

export function UserEventRow({
  event,
  labels,
  deliverable,
  rollbackActions,
}: {
  event: AgentConversationFlowEvent
  labels?: AgentConversationFlowLabels
  deliverable?: AgentDeliverableContext
  rollbackActions?: readonly FlowRollbackAction[]
}) {
  const _t = useT(NS)
  const [copied, setCopied] = React.useState(false)

  const canRollback =
    !event.forkInherited && isRoundCutUserEvent(event) && Boolean(rollbackActions?.length)
  const inlineRollbackMode = resolveInlineRollbackMode(canRollback, rollbackActions?.length ?? 0)
  const singleRollbackAction =
    inlineRollbackMode === "direct-hold" ? rollbackActions?.[0] : undefined
  const recallLabel = labels?.recall ?? _t("action.rollbackHere")
  const [rollbackOpen, setRollbackOpen] = React.useState(false)

  const resolveAttachmentToken = React.useCallback(
    (label: string) => {
      const att = event.attachments?.find((item) => item.label === label)
      return att
        ? {
            url: attachmentImageSrc(att, deliverable),
            name: att.name,
            kind: att.kind,
          }
        : undefined
    },
    [event.attachments, deliverable]
  )
  const resolveQuoteToken = React.useCallback(
    (label: string) => {
      const quote = event.quotes?.find((item) => item.label === label)
      return quote ? { text: quote.text, source: quote.source } : undefined
    },
    [event.quotes]
  )

  const renderPrompt = React.useCallback(
    (text: string) => (
      <PromptTokenChips
        text={text}
        resolveAttachmentToken={resolveAttachmentToken}
        resolveQuoteToken={resolveQuoteToken}
      />
    ),
    [resolveAttachmentToken, resolveQuoteToken]
  )

  async function copyPrompt() {
    const ok = await copyTextToClipboard(event.title ?? "")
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
        <article className="vtl-agent-event-row group" data-kind={event.kind}>
          <div className="flex flex-col items-end">
            <ExternalSenderBadge event={event} />
            {event.attachments && event.attachments.length > 0 ? (
              <div className="mb-1.5 flex max-w-[80%] flex-wrap justify-end gap-2">
                {event.attachments.map((attachment, index) => (
                  <UserAttachmentChip
                    key={index}
                    attachment={attachment}
                    deliverable={deliverable}
                  />
                ))}
              </div>
            ) : null}
            <div className="flex w-full items-start justify-end gap-2">
              <div className="vtl-user-actions">
                <SenderCard event={event} />
                {inlineRollbackMode === "direct-hold" && singleRollbackAction ? (
                  <Hint
                    label={recallLabel}
                    shortcut={singleRollbackAction.disabledReason}
                    side="top"
                  >
                    <button type="button"
                      aria-label={recallLabel}
                      disabled={Boolean(singleRollbackAction.disabledReason)}
                      onClick={() => singleRollbackAction.run(event)}
                    >
                      <Undo2Icon />
                    </button>
                  </Hint>
                ) : inlineRollbackMode === "menu-hold" ? (
                  <DropdownMenu open={rollbackOpen} onOpenChange={setRollbackOpen}>
                    <Hint label={recallLabel} side="top" disabled={rollbackOpen}>
                      <DropdownMenuTrigger asChild>
                        <button type="button" aria-label={recallLabel}>
                          <Undo2Icon />
                        </button>
                      </DropdownMenuTrigger>
                    </Hint>
                    <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
                      {rollbackActions?.map((action) => (
                        <HoldConfirmItem
                          key={action.id}
                          item={DropdownMenuItem}
                          icon={action.icon}
                          label={action.label}
                          status={action.disabledReason ?? _t("rollback.hold")}
                          disabled={Boolean(action.disabledReason)}
                          onConfirm={() => {
                            setRollbackOpen(false)
                            action.run(event)
                          }}
                        />
                      ))}
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : null}
                <Hint
                  label={copied ? _t("copy.copied") : (labels?.copy ?? _t("copy.prompt"))}
                  side="top"
                >
                  <button
                    type="button"
                    aria-label={
                      copied ? _t("copy.copied") : (labels?.copy ?? _t("copy.prompt"))
                    }
                    onClick={() => void copyPrompt()}
                  >
                    {copied ? <CheckIcon className="vtl-pop-in" /> : <CopyIcon />}
                  </button>
                </Hint>
              </div>
              {event.designChanges && event.designChanges.length > 0 ? (
                <div className="vtl-agent-user-message-wrap flex flex-col items-end gap-1.5">
                  <DesignChangeCard changes={event.designChanges} />
                  {event.title ? (
                    <UserMessageBubble
                      rowId={event.id ?? ""}
                      text={event.title}
                      renderText={renderPrompt}
                    />
                  ) : null}
                </div>
              ) : event.askAnswers && event.askAnswers.length > 0 ? (
                <div className="vtl-agent-user-message-wrap">
                  <div className="vtl-agent-ask-answer-card">
                    {event.askAnswers.map((pair, index) => (
                      <div key={index} className="vtl-agent-ask-answer-item">
                        {pair.question ? <span>{pair.question}</span> : null}
                        <p>{pair.answer}</p>
                      </div>
                    ))}
                  </div>
                </div>
              ) : event.title ? (
                <div className="vtl-agent-user-message-wrap">
                  {event.origin === "dispatch" ? (
                    <span className="vtl-agent-dispatch-origin-label">
                      {_t("badge.dispatchTask")}
                      {event.originTitle ? _t("origin.from", { title: event.originTitle }) : ""}
                    </span>
                  ) : event.origin === "parent" ? (
                    <span className="vtl-agent-dispatch-origin-label vtl-agent-dispatch-origin-label--parent">
                      {_t("badge.mainSteer")}
                      {event.originTitle ? _t("origin.from", { title: event.originTitle }) : ""}
                    </span>
                  ) : null}
                  <UserMessageBubble
                    rowId={event.id ?? ""}
                    className={cn(
                      event.origin === "dispatch" && "vtl-agent-user-message--dispatch",
                      event.origin === "parent" && "vtl-agent-user-message--parent"
                    )}
                    text={event.title}
                    renderText={renderPrompt}
                  />
                  <DeliveryMark source={event.source} />
                </div>
              ) : null}
            </div>
          </div>
        </article>
      </ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.prompt", id: event.id }} className="min-w-44">
        <SelectionContextItems />
        <ContextMenuItem onSelect={() => void copyPrompt()}>
          <CopyIcon />
          {labels?.copy ?? _t("copy.prompt")}
        </ContextMenuItem>
        {canRollback ? (
          <ContextMenuSub>
            <ContextMenuSubTrigger>
              <Undo2Icon />
              {recallLabel}
            </ContextMenuSubTrigger>
            <ContextMenuSubContent className={MENU_CONTENT_CLASS}>
              {rollbackActions?.map((action) => (
                <HoldConfirmItem
                  key={action.id}
                  item={ContextMenuItem}
                  icon={action.icon}
                  label={action.label}
                  status={action.disabledReason ?? _t("rollback.hold")}
                  disabled={Boolean(action.disabledReason)}
                  onConfirm={() => action.run(event)}
                />
              ))}
            </ContextMenuSubContent>
          </ContextMenuSub>
        ) : null}
        <FlowRowActionItems event={event} />
      </ContextMenuContent>
    </ContextMenu>
  )
}

/**
 * 气泡左下角的小标（绝对定位，不改行高）：插话被智能体读到了打两个勾（像 Telegram 的已读）；条件发送的消息标一个钟。
 * 还没读到的插话、还没发的条件消息不在流里，在对话流最下面的收件箱里。
 */
function DeliveryMark({ source }: { source?: string }) {
  const _t = useT(NS)
  if (source !== "interjection" && source !== "scheduled") return null
  const label = source === "interjection" ? _t("delivery.read") : _t("delivery.scheduled")
  return (
    <Hint label={label} side="left">
      <span className="vtl-user-delivery-mark" aria-label={label}>
        {source === "interjection" ? <CheckCheckIcon /> : <ClockIcon />}
      </span>
    </Hint>
  )
}
