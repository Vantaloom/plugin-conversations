import { stripAnsi } from "../ansi"

import { reflectingPhrase } from "./reflection-phase"
import { retryHTTPStatus } from "../status-tail-text"
import { getFileDisplayName, type AgentConversationFlowEvent } from "../types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

export function isReadFileEvent(event: AgentConversationFlowEvent) {
  return event.kind === "read" && event.actionLabel?.trim() !== t(NS, "verb.explore")
}

export function isRunningToolEvent(event: AgentConversationFlowEvent) {
  return event.status === "running" || event.isStreaming === true
}

export function getToolDetailContent(event: AgentConversationFlowEvent) {
  if (!event.detail?.trim() || isReadFileEvent(event)) {
    return ""
  }

  return stripAnsi(event.detail.replace(/\r\n/g, "\n")).trimEnd()
}

export function isEmptyAssistantPlaceholder(event: AgentConversationFlowEvent) {
  return (
    (event.kind === "assistant" || event.kind === "done") &&
    event.title.trim() === t(NS, "error.emptyResponse") &&
    !event.detail?.trim()
  )
}

export function shouldRenderConversationEvent(event: AgentConversationFlowEvent) {
  if (event.kind === "error" && event.status === "retried") {
    return false
  }

  return !isEmptyAssistantPlaceholder(event)
}

export type StatusTailActivity = "thinking" | "working" | "executing"

export type ConversationStatusTailState =
  | {
      mode: "retry"
      retryAttempt: number
      retryMax?: number
      retryAtMs?: number
      errorDetail: string
      httpStatus?: number
    }
  | { mode: "working"; label: string; activity: StatusTailActivity }

export const STATUS_TAIL_RESERVE = 40

function activityPhrase(event: AgentConversationFlowEvent): string {
  if (event.toolPhase === "reflecting") return reflectingPhrase(event)
  const label = event.actionLabel?.trim()
  const names = (event.files ?? [])
    .map((file) => getFileDisplayName((file.name || file.path || "").replace(/[\\/]+$/, "")))
    .filter(Boolean)
  switch (event.kind) {
    case "assistant":
    case "done":
      return t(NS, "kind.reply")
    case "thought":
      return t(NS, "kind.thinking")
    case "compression":
      return event.status === "running" || event.isStreaming === true
        ? t(NS, "plan.compact")
        : t(NS, "kind.thinking")
    case "search":
      return t(NS, "activity.search", { query: event.title })
    case "read":
      if (label === t(NS, "verb.explore")) {
        const folder = event.files?.[0]
        return t(NS, "activity.explore", {
          target: (folder?.name || folder?.path || event.title).replace(/[\\/]+$/, ""),
        })
      }
      return t(NS, "activity.read", { target: names.join(", ") || event.title })
    case "change":
      return `${label || t(NS, "activity.editDefault")} ${names.join(", ") || event.title}`
    case "tool":
      return event.shellMeta
        ? t(NS, "activity.run", { cmd: (event.shellMeta.command ?? event.title).trim() })
        : `${label || t(NS, "activity.callDefault")} ${event.title}`.trim()
    case "subagent":
      return t(NS, "activity.subagent", { title: event.title })
    case "system-note":
      if (event.noteKind === "mail") {
        return t(NS, "activity.readMail", {
          from: event.mailFrom?.trim() || t(NS, "activity.otherSession"),
        })
      }
      return `${label || t(NS, "activity.handleDefault")} ${event.title ?? ""}`.trim()
    default:
      return `${label || t(NS, "activity.handleDefault")} ${event.title ?? ""}`.trim()
  }
}

function working(label: string, activity: StatusTailActivity = "working"): ConversationStatusTailState {
  return { mode: "working", label, activity }
}

export function deriveStatusTail(
  events: AgentConversationFlowEvent[],
  modelActivity?: string | null
): ConversationStatusTailState {
  let active: AgentConversationFlowEvent | undefined
  let latest: AgentConversationFlowEvent | undefined
  // Look across parallel calls in this turn. A newer completed sibling does
  // not settle a pending approval or an earlier call still in progress.
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]!
    if (event.kind === "user") break
    if (event.kind === "approval" && event.status === "pending") {
      return working(t(NS, "phase.awaitingApproval"))
    }
    if (event.kind === "approval" || event.kind === "system-note") continue
    latest ??= event
    if (event.status === "done" || event.status === "failed") continue
    if (event.toolPhase === "approving") {
      return working(t(NS, "activity.awaitApproval", { target: event.shellMeta?.command ?? event.title }))
    }
    if (event.toolPhase === "reflecting") {
      return working(t(NS, "activity.inProgress", { phrase: reflectingPhrase(event) }))
    }
    if (event.status === "running" || event.status === "queued" || event.isStreaming) active ??= event
  }
  if (latest?.kind === "error" && latest.status === "retried") {
    const errorDetail = (latest.detail ?? latest.title ?? "").trim()
    return {
      mode: "retry",
      retryAttempt: latest.retryAttempt ?? 1,
      retryMax: latest.retryMax,
      retryAtMs: latest.retryAtMs,
      errorDetail,
      httpStatus: retryHTTPStatus(latest.httpStatus, errorDetail),
    }
  }
  if (active?.toolPhase === "executing") {
    return working(t(NS, "activity.inProgress", { phrase: activityPhrase(active) }), "executing")
  }
  if (active?.toolPhase === "queued" || active?.status === "queued") return working(t(NS, "phase.queued"))
  if (active?.toolPhase === "preparing" || modelActivity === "tool-arguments" ||
      (active?.kind === "tool" && active.isStreaming && !active.toolPhase)) {
    return working(t(NS, "phase.preparingArgs"))
  }
  if (modelActivity === "thinking" || active?.kind === "thought") return working(t(NS, "phase.thinking"), "thinking")
  if (modelActivity === "responding" || active?.kind === "assistant" || active?.kind === "done") {
    return working(t(NS, "phase.streaming"))
  }
  if (active?.kind === "compression") return working(t(NS, "plan.compact"))
  if (active) return working(t(NS, "phase.waitingTool"))
  if (!modelActivity && (latest?.kind === "assistant" || latest?.kind === "done")) {
    return working(t(NS, "phase.finishing"))
  }
  return working(t(NS, "phase.waitingModel"))
}

export function shouldAutoOpenEvent(
  event: AgentConversationFlowEvent,
  index: number,
  lastNonReadIdx: number
) {
  if ((event.kind === "read" || event.kind === "tool") && event.isStreaming) {
    return true
  }
  return event.kind === "read" && index > lastNonReadIdx
}

export function lastNonReadIndex(events: readonly AgentConversationFlowEvent[]): number {
  for (let i = events.length - 1; i >= 0; i--) {
    if (events[i]!.kind !== "read") return i
  }
  return -1
}
