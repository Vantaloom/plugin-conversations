// 回退时把那条消息放回输入框：消息里的附件（会话 downloads 里的文件）还原成输入框附件，正文里的 `[pic_1]` /
// `[file_1]` 记号就有对应的附件。只还原 downloads 里的文件（有路径的）；还原的附件不用重传（带着服务端文件名）。

import type { AgentInputAttachment } from "../modules/composer/api"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"

type FlowAttachment = NonNullable<AgentConversationFlowEvent["attachments"]>[number]

/** 一条消息的附件 → 输入框附件（和粘贴进来、传完的附件同一个样子：图片 image，其余 workspace）。 */
export function composerAttachmentsOf(attachments: readonly FlowAttachment[] | undefined, now = Date.now()): AgentInputAttachment[] {
  const out: AgentInputAttachment[] = []
  for (const [index, a] of (attachments ?? []).entries()) {
    const path = a.path?.trim()
    if (!path) continue
    const downloadName = path.split(/[\\/]/).pop() ?? ""
    if (!downloadName) continue
    const id = `restored-${now.toString(36)}-${index}`
    const mimeType = a.mimeType || "application/octet-stream"
    if (a.kind === "image") {
      out.push({
        id,
        kind: "image",
        name: a.name,
        mimeType,
        size: a.totalBytes,
        label: a.label,
        downloadName,
        path,
        width: a.width,
        height: a.height,
      })
      continue
    }
    const ext = a.name.includes(".") ? (a.name.split(".").pop() ?? "").toLowerCase() : undefined
    out.push({
      id,
      kind: "workspace",
      name: a.name,
      mimeType,
      ext,
      size: a.totalBytes,
      fileCount: 1,
      totalBytes: a.totalBytes,
      label: a.label,
      downloadName,
      path,
    })
  }
  return out
}
