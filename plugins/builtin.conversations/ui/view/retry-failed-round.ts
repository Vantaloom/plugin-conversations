import type { AgentInputAttachment } from "../modules/composer/api"
import type { ConversationSendOptions, SendAttachment } from "../modules/conversation-data/api"
import { isRoundCutUserEvent } from "../modules/conversation-data/round-cut"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"

import { composerAttachmentsOf } from "./restored-attachments"

/** 输入框的附件 → 随消息发的附件（只有传完的；上传中的会挡住发送键，到不了这里）。 */
export function sendAttachments(list: readonly AgentInputAttachment[] | undefined): SendAttachment[] {
  const out: SendAttachment[] = []
  for (const a of list ?? []) {
    if (!a.downloadName || !a.path) continue
    out.push({
      id: a.id,
      name: a.name,
      mimeType: a.mimeType && a.mimeType !== "workspace/file" ? a.mimeType : "application/octet-stream",
      size: a.size ?? 0,
      label: a.label,
      path: a.path,
      width: a.width,
      height: a.height,
      previewUrl: a.kind === "image" ? a.dataUrl : undefined,
    })
  }
  return out
}

export interface RetryFailedRoundInput {
  conversationId: string
  events: readonly AgentConversationFlowEvent[]
  modelId: string
  modeId: string
  effort?: string
  retryRound: (conversationId: string, roundId: string, text: string, options: ConversationSendOptions) => void
  onSelectModelRequired: () => void
  onRetried?: () => void
}

/** 开出一轮的那条：用户的消息，或把智能体叫起来的提醒。轮内插话、问答的回答和 Fork 带来的只读历史都不算。 */
function leadsRound(event: AgentConversationFlowEvent): boolean {
  if (event.forkInherited) return false
  if (event.kind === "system-note") return event.wakeAnchor === true
  return isRoundCutUserEvent(event) && Boolean(event.title?.trim() || event.attachments?.length)
}

/**
 * 失败轮重试：最后一轮原地再来一次。已经做完的部分留着，智能体从断开的地方接着做，不回退、不重开、不重放历史。
 */
export function retryFailedRound(input: RetryFailedRoundInput): boolean {
  const lead = input.events.findLast(leadsRound)
  if (!lead) return false
  const modelId = input.modelId.trim()
  if (!modelId) {
    input.onSelectModelRequired()
    return false
  }
  const attachments = sendAttachments(composerAttachmentsOf(lead.attachments))
  input.retryRound(input.conversationId, lead.roundId || lead.id, lead.title?.trim() || lead.detail?.trim() || "", {
    modelId,
    modeId: input.modeId,
    ...(input.effort ? { effort: input.effort } : {}),
    ...(attachments.length > 0 ? { attachments } : {}),
  })
  input.onRetried?.()
  return true
}
