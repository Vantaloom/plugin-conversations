// acp-host / harness 的「在等用户」清单（PendingUserInput）→ 会话事件的样子；纯函数，单测在 pending-wire.test.ts。

import { fromJson, type JsonValue } from "@bufbuild/protobuf"
import { type PendingUserInput, PendingUserInputsSchema } from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import type { ConversationRecord } from "../modules/conversation-data/api"

import type { PendingEvent } from "../modules/input-requests/extension-points"

export const PENDING_TOPICS = {
  acpHost: "acp-host.pending-inputs",
  harness: "harness.pending-approvals",
} as const

/** 后端的一条「在等用户」→ 会话里那条事件的样子（payload 摊开，和会话事件的映射一致）。 */
export function pendingInputToEvent(input: PendingUserInput): AgentConversationFlowEvent {
  let extra: Record<string, unknown> = {}
  if (input.payloadJson) {
    const parsed: unknown = JSON.parse(input.payloadJson)
    if (parsed && typeof parsed === "object") extra = parsed as Record<string, unknown>
  }
  const createdAt = Number(input.createdAtUnixMs)
  return {
    ...(extra as Partial<AgentConversationFlowEvent>),
    id: input.eventId,
    kind: input.kind as AgentConversationFlowEvent["kind"],
    title: input.title,
    detail: input.detail || undefined,
    status: (input.status || undefined) as AgentConversationFlowEvent["status"],
    createdAt: createdAt > 0 ? createdAt : undefined,
  }
}

/** 主题快照（JSON）→ 事件清单。主题被撤下（插件退出）时载荷为空 = 没有在等的。 */
export function decodePendingTopic(data: unknown): PendingEvent[] {
  if (!data || typeof data !== "object") return []
  const snapshot = fromJson(PendingUserInputsSchema, data as JsonValue, { ignoreUnknownFields: true })
  return snapshot.inputs.map((input) => ({ conversationId: input.conversationId, event: pendingInputToEvent(input) }))
}

/** 远端机器上哪些会话亮着「在等你」：变了才去拉。 */
export function remoteWaitingKey(records: ReadonlyArray<ConversationRecord>): Map<string, string> {
  const byNode = new Map<string, string[]>()
  for (const r of records) {
    if (!r.machine || r.machine === "local" || !(r.running && r.pendingApproval)) continue
    const list = byNode.get(r.machine) ?? []
    // 同一会话可能连续提问，或同时有审批，期间 pendingApproval 一直为真。
    list.push(r.updatedAt ? `${r.id}:${r.updatedAt}` : r.id)
    byNode.set(r.machine, list)
  }
  const out = new Map<string, string>()
  for (const [node, ids] of byNode) out.set(node, ids.sort().join(","))
  return out
}
