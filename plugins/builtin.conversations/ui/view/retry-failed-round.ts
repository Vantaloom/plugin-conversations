import type { AgentInputAttachment } from "../modules/composer/api"
import type { SendAttachment } from "../modules/conversation-data/api"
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
  rollbackContext: (conversationId: string, roundId: string) => Promise<void>
  send: (
    conversationId: string,
    text: string,
    options: {
      modelId: string
      modeId: string
      effort?: string
      attachments?: SendAttachment[]
    }
  ) => void
  onSelectModelRequired: () => void
  onRollbackFailed: (err: unknown) => void
  onRetried?: () => void
}

/**
 * L94 失败轮重试：定位最后一轮主用户消息（排除轮内插话与 Fork 继承的只读历史轮），若该轮以错误收尾或尚未产出完成回复，
 * 先调用 `rollbackContext(id, roundId)` 原子截断失败死轮并清理五家 ACP 热会话残留，成功后再携带原正文与原附件重发。
 */
export async function retryFailedRound(input: RetryFailedRoundInput): Promise<boolean> {
  let targetIdx = -1
  for (let i = input.events.length - 1; i >= 0; i--) {
    const ev = input.events[i]
    if (!ev || ev.kind !== "user" || ev.inRound || ev.forkInherited) continue
    if (ev.title?.trim() || (ev.attachments && ev.attachments.length > 0)) {
      targetIdx = i
      break
    }
  }
  if (targetIdx < 0) return false
  const targetUser = input.events[targetIdx]!
  const text = (targetUser.title ?? "").trim()
  const attachments = sendAttachments(composerAttachmentsOf(targetUser.attachments))
  if (!text && attachments.length === 0) return false

  const retryModelId = input.modelId.trim()
  if (!retryModelId) {
    input.onSelectModelRequired()
    return false
  }

  let hasCompletedReply = false
  let hasErrorAfter = false
  for (let i = targetIdx + 1; i < input.events.length; i++) {
    const ev = input.events[i]
    if (!ev) continue
    if (ev.kind === "error") hasErrorAfter = true
    if ((ev.kind === "assistant" || ev.kind === "done") && ev.title?.trim() && !ev.isStreaming) {
      hasCompletedReply = true
    }
  }

  if (hasErrorAfter || !hasCompletedReply) {
    const roundId = (targetUser.roundId || targetUser.id).trim()
    if (roundId) {
      try {
        await input.rollbackContext(input.conversationId, roundId)
      } catch (err: unknown) {
        input.onRollbackFailed(err)
        return false
      }
    }
  }

  input.send(input.conversationId, text, {
    modelId: retryModelId,
    modeId: input.modeId,
    ...(input.effort ? { effort: input.effort } : {}),
    ...(attachments.length > 0 ? { attachments } : {}),
  })
  input.onRetried?.()
  return true
}
