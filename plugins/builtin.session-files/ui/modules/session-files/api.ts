// 会话文件夹（builtin.session-files）对外的服务：每个会话一个文件夹（后端同名插件）——
//   · 附件：输入框里一粘贴 / 拖进来就分块传到会话的 downloads（带进度，可取消；删掉就删对面的文件）；
//   · 输入框草稿：文字、附件、选项随打随存到会话文件夹，切会话、关浏览器、重启后端都还在；
//   · 存储用量与清理（设置页）。

import * as React from "react"

import { useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

import type { AgentInputAttachment } from "../../../../builtin.conversations/ui/modules/composer/api"

export const SESSION_FILES_SERVICE = "sessionFiles"
export { restoredPermissionMode } from "./permission"

/** 输入框选项（模式、模型、推理强度），随草稿落盘。 */
export interface ComposerOptions {
  modelId?: string
  permissionModeId?: string
  /** True only after the user picked a mode from the menu. Older drafts may contain an automatic default. */
  permissionModePicked?: boolean
  effort?: string
}

/** 一个会话的输入框草稿。附件里上传中的只在内存（刷新后丢弃）；传完的带着服务端文件名落盘。 */
export interface ComposerDraft {
  text: string
  attachments: AgentInputAttachment[]
  options: ComposerOptions
}

export interface SessionFilesService {
  /** 草稿（还没从后端读回来时是 undefined；读回来之前不要写）。 */
  draft(conversationId: string): ComposerDraft | undefined
  /** 从后端读草稿（读过就直接给缓存的）。 */
  loadDraft(conversationId: string): Promise<ComposerDraft>
  setDraftText(conversationId: string, text: string): void
  setDraftOptions(conversationId: string, patch: ComposerOptions): void
  /** 输入框的附件变了：新加的（upload.state = queued、带 file）立刻开始上传。 */
  setDraftAttachments(conversationId: string, attachments: AgentInputAttachment[]): void
  /** 附件被删（点 × 或删掉 token）：上传中的取消，传完的把会话 downloads 里的文件删掉。 */
  discardAttachment(conversationId: string, attachment: AgentInputAttachment): void
  /** 失败的重传。 */
  retryAttachment(conversationId: string, attachment: AgentInputAttachment): void
  /** 发出去了：清空草稿（附件文件留在 downloads，消息里引用它们）。 */
  clearDraft(conversationId: string): void
  /**
   * 把一条消息放回输入框（回退时）：文字和它的附件（downloads 里已有的文件）一起换掉草稿；原草稿里不在其中的附件和
   * 删掉 token 一样连文件删掉；图片读回预览。
   */
  restoreDraft(conversationId: string, draft: { text: string; attachments: AgentInputAttachment[] }): Promise<void>
  /** 读 downloads 里的一个文件（图片预览）；返回 blob URL，用完 URL.revokeObjectURL。 */
  readDownloadUrl(conversationId: string, fileName: string): Promise<string>
  /** 删掉会话 downloads 里的一个文件（撤回一条带附件的待发消息时用）；失败弹提示。 */
  deleteDownload(conversationId: string, fileName: string): void
  subscribe(listener: () => void): () => void
}

declare module "cordis" {
  interface Context {
    sessionFiles: SessionFilesService
  }
}

/** 按 ctx 记住一份服务（Cordis 每次取服务都是新代理）。 */
export function useSessionFiles(): SessionFilesService {
  const ctx = useWorkbench()
  const plugins = useManagedPlugins()
  return React.useMemo(() => ctx.sessionFiles, [ctx, plugins])
}

/** 订阅一个会话的草稿（读回来之前是 undefined，并触发读取）。 */
export function useComposerDraft(conversationId: string): ComposerDraft | undefined {
  const service = useSessionFiles()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.draft(conversationId), [service, conversationId])
  const draft = React.useSyncExternalStore(subscribe, get, get)
  React.useEffect(() => {
    if (!draft) void service.loadDraft(conversationId)
  }, [draft, service, conversationId])
  return draft
}
