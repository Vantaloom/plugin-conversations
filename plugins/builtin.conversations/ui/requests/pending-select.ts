// 所有会话里「现在在等用户」的请求怎么挑（纯函数，单测在 pending-wire.test.ts）：各路 feed 给出的事件按会话分好，交给每个
// 来源的 select 挑（和停靠卡挑本会话的事件是同一个 select）；子代理会话的上下级关系。钩子在 pending-requests.ts。

import { MessageSquareWarningIcon } from "lucide-react"

import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import type { ConversationRecord } from "../modules/conversation-data/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type { InputRequest, InputRequestDescription, InputRequestSource, PendingEvent } from "../modules/input-requests/extension-points"
import { NS } from "./i18n"

export interface PendingRequest {
  /** 「来源 id:请求 id」——停靠卡、已读记录、聚焦都按它认。 */
  key: string
  conversationId: string
  source: InputRequestSource
  request: InputRequest
  createdAt?: number
}

/** 按来源的顺序，把每个会话在等的事件交给每个来源挑。 */
export function selectPendingRequests(
  events: readonly PendingEvent[],
  sources: readonly InputRequestSource[]
): PendingRequest[] {
  const byConversation = new Map<string, AgentConversationFlowEvent[]>()
  const createdAtById = new Map<string, number | undefined>()
  for (const { conversationId, event } of events) {
    const list = byConversation.get(conversationId) ?? []
    list.push(event)
    byConversation.set(conversationId, list)
    createdAtById.set(`${conversationId}\u0000${event.id}`, event.createdAt)
  }
  const ordered = [...sources].sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
  const out: PendingRequest[] = []
  const seen = new Set<string>()
  for (const [conversationId, list] of byConversation) {
    for (const source of ordered) {
      for (const request of source.select(list, { running: true, live: true })) {
        const key = `${source.id}:${request.id}`
        if (seen.has(`${conversationId}\u0000${key}`)) continue
        seen.add(`${conversationId}\u0000${key}`)
        out.push({ key, conversationId, source, request, createdAt: createdAtById.get(`${conversationId}\u0000${request.id}`) })
      }
    }
  }
  return out
}

/** 来源没给 describe 时：「需要你的输入」+ 原文第一行。 */
export function describeRequest(source: InputRequestSource, request: InputRequest): InputRequestDescription {
  if (source.describe) return source.describe(request)
  return {
    icon: MessageSquareWarningIcon,
    status: t(NS, "card.title"),
    summary: firstLine(request.caption || request.body),
  }
}

export function firstLine(text: string | undefined): string {
  const clean = (text ?? "").trim()
  const nl = clean.indexOf("\n")
  return nl >= 0 ? clean.slice(0, nl).trim() : clean
}

/** conversationId 在不在 ancestorId 下面（任意深度，不含它自己）；环不会卡死。 */
export function isDescendantOf(
  conversationId: string,
  ancestorId: string,
  parentOf: ReadonlyMap<string, string | undefined>
): boolean {
  const visited = new Set<string>([conversationId])
  let cur = parentOf.get(conversationId)
  while (cur) {
    if (cur === ancestorId) return true
    if (visited.has(cur)) return false
    visited.add(cur)
    cur = parentOf.get(cur)
  }
  return false
}

/** 一路往上的每一层父会话（近的在前）；环不会卡死。 */
export function ancestorsOf(conversationId: string, parentOf: ReadonlyMap<string, string | undefined>): string[] {
  const out: string[] = []
  const visited = new Set<string>([conversationId])
  let cur = parentOf.get(conversationId)
  while (cur && !visited.has(cur)) {
    out.push(cur)
    visited.add(cur)
    cur = parentOf.get(cur)
  }
  return out
}

/** 一路往上找到最上层的主会话（没有父会话的那个）。父会话不在列表里时停在能找到的最上一层。 */
export function rootConversationOf(conversationId: string, parentOf: ReadonlyMap<string, string | undefined>): string {
  const visited = new Set<string>([conversationId])
  let cur = conversationId
  for (;;) {
    const parent = parentOf.get(cur)
    if (!parent || visited.has(parent) || !parentOf.has(parent)) return cur
    visited.add(parent)
    cur = parent
  }
}

export function parentMapOf(records: ReadonlyArray<ConversationRecord>): Map<string, string | undefined> {
  const map = new Map<string, string | undefined>()
  for (const r of records) map.set(r.id, r.parentConversationId || undefined)
  return map
}
