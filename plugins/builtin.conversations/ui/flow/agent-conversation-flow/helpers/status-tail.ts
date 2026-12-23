import { stripAnsi } from "../ansi"

import { reflectingPhrase } from "./reflection-phase"
import { retryHTTPStatus } from "../status-tail-text"
import type { AgentConversationFlowEvent } from "../types"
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

export function isPluginEventKind(kind: string): boolean {
  return kind.startsWith("plugin:")
}

export function deriveStatusTail(
  events: AgentConversationFlowEvent[],
  modelActivity?: string | null
): ConversationStatusTailState | null {
  if (modelActivity) {
    const labels: Record<string, string> = {
      waiting: t(NS, "phase.waitingModel"),
      thinking: t(NS, "phase.thinking"),
      "tool-arguments": t(NS, "phase.preparingArgs"),
      responding: t(NS, "phase.streaming"),
    }
    const label = labels[modelActivity]
    if (label) {
      return {
        mode: "working",
        label,
        activity: modelActivity === "thinking" ? "thinking" : "working",
      }
    }
  }
  let active: AgentConversationFlowEvent | undefined
  let currentRun: string | undefined
  const phaseRank: Record<string, number> = {
    queued: 1,
    preparing: 2,
    approving: 3,
    executing: 3,
    reflecting: 4,
  }
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (!event || event.kind === "user") break
    if (!currentRun && event.runId) currentRun = event.runId
    if (currentRun && event.runId && event.runId !== currentRun) continue
    if (event.kind === "approval" && event.status === "pending") {
      return { mode: "working", label: t(NS, "phase.awaitingApproval"), activity: "working" }
    }
    const rank = event.toolPhase ? (phaseRank[event.toolPhase] ?? 0) : 0
    if (rank > (active?.toolPhase ? (phaseRank[active.toolPhase] ?? 0) : 0)) active = event
  }
  if (active?.toolPhase === "reflecting") {
    return {
      mode: "working",
      label: t(NS, "activity.inProgress", { phrase: reflectingPhrase(active) }),
      activity: "working",
    }
  }
  if (active?.toolPhase) {
    const labels: Record<string, string> = {
      preparing: t(NS, "phase.preparingArgs"),
      queued: t(NS, "phase.queued"),
      approving: t(NS, "phase.awaitingApproval"),
      executing: t(NS, "phase.running"),
    }
    return {
      mode: "working",
      label: labels[active.toolPhase] ?? t(NS, "phase.working"),
      activity: active.toolPhase === "executing" ? "executing" : "working",
    }
  }
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]
    if (!event || isEmptyAssistantPlaceholder(event)) {
      continue
    }
    if (event.kind === "error" && event.status === "retried") {
      const errorDetail = (event.detail ?? event.title ?? "").trim()
      return {
        mode: "retry",
        retryAttempt: event.retryAttempt ?? 1,
        retryMax: event.retryMax,
        retryAtMs: event.retryAtMs,
        errorDetail,
        httpStatus: retryHTTPStatus(event.httpStatus, errorDetail),
      }
    }
    if (event.kind === "user") {
      return { mode: "working", label: t(NS, "phase.working"), activity: "working" }
    }
    const activity = statusTailActivity(event)
    return { mode: "working", label: workingTailLabel(event, activity), activity }
  }

  return { mode: "working", label: t(NS, "phase.working"), activity: "working" }
}

export function statusTailActivity(event: AgentConversationFlowEvent): StatusTailActivity {
  if (event.status === "done" || event.status === "failed") return "working"
  if (isPluginEventKind(event.kind)) {
    return "executing"
  }
  switch (event.kind) {
    case "thought":
      return "thinking"
    case "tool":
    case "read":
    case "search":
    case "verify":
    case "change":
    case "browser":
    case "subagent":
    case "plan":
    case "plan-task":
    case "skill":
    case "memory":
    case "agent":
    case "plugin-call":
      return "executing"
    case "assistant":
    case "done":
    default:
      return "working"
  }
}

export function workingTailLabel(
  event: AgentConversationFlowEvent | undefined,
  activity: StatusTailActivity
): string {
  if (event?.status === "done" || event?.status === "failed") return t(NS, "phase.working")
  switch (event?.kind) {
    case "change":
      return t(NS, "phase.editing")
    case "subagent":
      return t(NS, "phase.spawningSubagent")
    case "browser":
      return t(NS, "phase.browsing")
  }
  switch (activity) {
    case "thinking":
      return t(NS, "phase.thinking")
    case "executing":
      return t(NS, "phase.running")
    default:
      return t(NS, "phase.working")
  }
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
