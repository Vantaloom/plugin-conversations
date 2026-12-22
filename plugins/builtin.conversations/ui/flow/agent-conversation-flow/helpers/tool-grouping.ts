import {
  getFileDisplayName,
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
} from "../types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

function isExploreActionLabel(label?: string): boolean {
  const trimmed = label?.trim()
  if (!trimmed) return false
  return (
    trimmed === "探索" ||
    trimmed === "Explore" ||
    trimmed === t(NS, "verb.explore")
  )
}

function extractMergeableReadFiles(
  event: AgentConversationFlowEvent
): AgentConversationFlowFile[] | null {
  if (event.kind !== "read" || event.status === "failed") return null
  if (isExploreActionLabel(event.actionLabel)) return null
  if (event.shellMeta?.command?.trim()) return null

  if (event.files && event.files.length > 0) {
    for (const f of event.files) {
      const raw = f.path || f.name || ""
      if (/[\\/]$/.test(raw) || f.meta?.toLowerCase().startsWith("depth")) {
        return null
      }
    }
    return event.files
  }

  const rawTitle = (event.title ?? "")
    .trim()
    .replace(/^(?:read|reading|view|读取)\s+/i, "")
    .trim()
  if (!rawTitle || /[\\/]$/.test(rawTitle)) return null
  return [
    {
      id: `${event.id}-f0`,
      name: getFileDisplayName(rawTitle),
      path: rawTitle,
    },
  ]
}

/**
 * Coalesces consecutive file-read (`kind === "read"`, non-explore) events into a single
 * `read` entry by appending subsequent read files onto the leading `read` entry.
 */
export function mergeConsecutiveReadEvents(
  events: readonly AgentConversationFlowEvent[]
): AgentConversationFlowEvent[] {
  if (events.length <= 1) {
    if (events.length === 1) {
      const only = events[0]!
      const files = extractMergeableReadFiles(only)
      if (files && (!only.files || only.files.length === 0)) {
        return [{ ...only, files }]
      }
    }
    return [...events]
  }

  const out: AgentConversationFlowEvent[] = []
  let i = 0
  while (i < events.length) {
    const first = events[i]!
    const firstFiles = extractMergeableReadFiles(first)
    if (!firstFiles) {
      out.push(first)
      i++
      continue
    }

    let j = i + 1
    while (j < events.length && extractMergeableReadFiles(events[j]!) !== null) {
      j++
    }

    if (j === i + 1) {
      if (!first.files || first.files.length === 0) {
        out.push({ ...first, files: firstFiles })
      } else {
        out.push(first)
      }
      i = j
      continue
    }

    const mergedFiles: AgentConversationFlowFile[] = []
    const seenPaths = new Set<string>()
    let anyRunning = false
    let totalDurationMs = 0
    let earliestStartedAtMs: number | undefined

    for (let k = i; k < j; k++) {
      const ev = events[k]!
      const evFiles = extractMergeableReadFiles(ev) ?? []
      if (ev.status === "running" || ev.status === "pending" || ev.isStreaming) {
        anyRunning = true
      }
      if (typeof ev.durationMs === "number" && ev.durationMs > 0) {
        totalDurationMs += ev.durationMs
      }
      if (typeof ev.startedAtMs === "number" && ev.startedAtMs > 0) {
        earliestStartedAtMs =
          earliestStartedAtMs === undefined
            ? ev.startedAtMs
            : Math.min(earliestStartedAtMs, ev.startedAtMs)
      }
      evFiles.forEach((f, idx) => {
        const dedupeKey = (f.path || f.name || "").trim().toLowerCase()
        if (dedupeKey && seenPaths.has(dedupeKey)) {
          return
        }
        if (dedupeKey) seenPaths.add(dedupeKey)
        mergedFiles.push({
          ...f,
          id: `${ev.id}-${f.id ?? idx}`,
        })
      })
    }

    const mergedTitle = mergedFiles
      .map((f) => getFileDisplayName(f.name || f.path || ""))
      .filter(Boolean)
      .join(", ")

    out.push({
      ...first,
      title: mergedTitle || first.title,
      files: mergedFiles,
      status: anyRunning ? "running" : first.status === "pending" ? "done" : (first.status ?? "done"),
      isStreaming: anyRunning ? first.isStreaming : false,
      durationMs: totalDurationMs > 0 ? totalDurationMs : first.durationMs,
      startedAtMs: earliestStartedAtMs ?? first.startedAtMs,
    })
    i = j
  }
  return out
}

export function isFlowAnchorEvent(event: AgentConversationFlowEvent): boolean {
  return event.kind === "view" || event.kind === "error"
}

export type FlowFoldOf = (event: AgentConversationFlowEvent) => "tool" | "anchor" | undefined

export function buildDisplayEvents(
  rawEvents: AgentConversationFlowEvent[],
  _options?: {
    groupChanges?: boolean
    foldOf?: FlowFoldOf
  }
): AgentConversationFlowEvent[] {
  return mergeConsecutiveReadEvents(rawEvents)
}
