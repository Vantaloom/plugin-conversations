// 会话文件夹服务（前端）：输入框草稿的读写与防抖落盘、附件上传管理、预览读取、用量。

import { toast } from "@vantaloom/ui/components/sonner"
import { type Context, Service } from "@vantaloom/workbench-kernel"

import type { AgentInputAttachment } from "../../../builtin.conversations/ui/modules/composer/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type ComposerDraft,
  type ComposerOptions,
  SESSION_FILES_SERVICE,
  type SessionFilesService,
} from "../modules/session-files/api"
import { NS } from "../i18n"
import { SessionFilesClient } from "./session-files-client"

const SAVE_DELAY_MS = 400
const PROGRESS_INTERVAL_MS = 120

/** 落盘的附件字段（上传中的、File 对象、data URL 都不存）。 */
type PersistedAttachment = Pick<
  AgentInputAttachment,
  "id" | "kind" | "name" | "mimeType" | "label" | "size" | "ext" | "downloadName" | "path" | "width" | "height"
>

function persistable(att: AgentInputAttachment): PersistedAttachment | null {
  if (!att.downloadName) return null
  const { id, kind, name, mimeType, label, size, ext, downloadName, path, width, height } = att
  return { id, kind, name, mimeType, label, size, ext, downloadName, path, width, height }
}

const EMPTY_DRAFT: ComposerDraft = { text: "", attachments: [], options: {} }

export class SessionFilesServiceImpl extends Service implements SessionFilesService {
  private readonly client: SessionFilesClient
  private readonly drafts = new Map<string, ComposerDraft>()
  private readonly loading = new Map<string, Promise<ComposerDraft>>()
  /** 读草稿失败的会话：不往回写（免得用空草稿盖掉服务端那份）。 */
  private readonly unreadable = new Set<string>()
  private readonly saveTimers = new Map<string, ReturnType<typeof setTimeout>>()
  private readonly saving = new Map<string, Promise<void>>()
  private accountEpoch = 0
  private readonly uploads = new Map<string, { conversationId: string; controller: AbortController; uploadId?: string }>()
  private readonly listeners = new Set<() => void>()

  constructor(ctx: Context) {
    super(ctx, SESSION_FILES_SERVICE)
    this.client = new SessionFilesClient(ctx)
    if (typeof document !== "undefined") {
      const flushAll = () => {
        if (document.visibilityState === "hidden") this.flushAll()
      }
      document.addEventListener("visibilitychange", flushAll)
      ctx.effect(() => () => document.removeEventListener("visibilitychange", flushAll))
    }
    ctx.effect(() => () => {
      this.flushAll()
      for (const up of this.uploads.values()) up.controller.abort()
    })
    ctx.on("backend/account-switched", () => {
      this.accountEpoch++
      this.saving.clear()
      for (const timer of this.saveTimers.values()) clearTimeout(timer)
      this.saveTimers.clear()
      for (const up of this.uploads.values()) up.controller.abort()
      this.uploads.clear()
      this.drafts.clear()
      this.loading.clear()
      this.unreadable.clear()
      this.emit()
    })
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private emit() {
    for (const listener of [...this.listeners]) listener()
  }

  draft(conversationId: string): ComposerDraft | undefined {
    return this.drafts.get(conversationId)
  }

  loadDraft(conversationId: string): Promise<ComposerDraft> {
    const have = this.drafts.get(conversationId)
    if (have) return Promise.resolve(have)
    const pending = this.loading.get(conversationId)
    if (pending) return pending
    const promise = (async () => {
      let draft: ComposerDraft = EMPTY_DRAFT
      try {
        const raw = await this.client.getDraft(conversationId)
        if (raw) {
          draft = {
            text: raw.text,
            attachments: raw.attachmentsJson ? (JSON.parse(raw.attachmentsJson) as AgentInputAttachment[]) : [],
            options: raw.optionsJson ? (JSON.parse(raw.optionsJson) as ComposerOptions) : {},
          }
        }
      } catch (err) {
        this.unreadable.add(conversationId)
        toast.error(t(NS, "draft.loadFailed", { error: err instanceof Error ? err.message : String(err) }))
      }
      this.drafts.set(conversationId, draft)
      this.loading.delete(conversationId)
      this.emit()
      void this.hydratePreviews(conversationId)
      return draft
    })()
    this.loading.set(conversationId, promise)
    return promise
  }

  /** 恢复出来的图片附件没有 data URL：从 downloads 读回来做预览。 */
  private async hydratePreviews(conversationId: string) {
    const draft = this.drafts.get(conversationId)
    if (!draft) return
    for (const att of draft.attachments) {
      if (att.kind !== "image" || att.dataUrl || !att.downloadName) continue
      try {
        const url = await this.readDownloadUrl(conversationId, att.downloadName)
        this.patchAttachment(conversationId, att.id, { dataUrl: url }, false)
      } catch (err) {
        toast.error(t(NS, "preview.failed", { name: att.name, error: err instanceof Error ? err.message : String(err) }))
      }
    }
  }

  private update(conversationId: string, next: ComposerDraft, save = true) {
    this.drafts.set(conversationId, next)
    this.emit()
    if (save) this.scheduleSave(conversationId)
  }

  /**
   * 草稿还没从后端读回来时不收写入（只触发读取）：否则这里先建出一份空草稿，读取会以为已经读过而跳过，随后这份空的
   * 还会被写回去，把服务端的草稿盖掉。读回来之前输入框是 loading 态，不会有真正的输入。
   */
  private loaded(conversationId: string): ComposerDraft | undefined {
    const cur = this.drafts.get(conversationId)
    if (!cur) void this.loadDraft(conversationId)
    return cur
  }

  setDraftText(conversationId: string, text: string): void {
    const cur = this.loaded(conversationId)
    if (!cur || cur.text === text) return
    this.update(conversationId, { ...cur, text })
  }

  setDraftOptions(conversationId: string, patch: ComposerOptions): void {
    const cur = this.loaded(conversationId)
    if (!cur) return
    this.update(conversationId, { ...cur, options: { ...cur.options, ...patch } })
    if (patch.permissionModePicked) this.flush(conversationId)
  }

  setDraftAttachments(conversationId: string, attachments: AgentInputAttachment[]): void {
    const cur = this.loaded(conversationId)
    if (!cur) return
    const known = new Map(cur.attachments.map((a) => [a.id, a]))
    // 上传状态以这里为准（输入框交上来的可能是渲染时的旧对象）；撤销删除时交回来的「重新排队」照收。
    const merged = attachments.map((a) => {
      const mine = known.get(a.id)
      return mine && !(a.upload?.state === "queued" && !this.uploads.has(a.id)) ? mine : a
    })
    this.update(conversationId, { ...cur, attachments: merged })
    for (const att of merged) {
      if (att.upload?.state === "queued" && att.file && !this.uploads.has(att.id)) this.startUpload(conversationId, att)
    }
  }

  discardAttachment(conversationId: string, attachment: AgentInputAttachment): void {
    const up = this.uploads.get(attachment.id)
    if (up) {
      up.controller.abort()
      this.uploads.delete(attachment.id)
      if (up.uploadId) void this.deleteRemote(conversationId, { uploadId: up.uploadId })
      return
    }
    if (attachment.downloadName) void this.deleteRemote(conversationId, { fileName: attachment.downloadName })
  }

  deleteDownload(conversationId: string, fileName: string): void {
    void this.deleteRemote(conversationId, { fileName })
  }

  private async deleteRemote(conversationId: string, target: { uploadId?: string; fileName?: string }) {
    try {
      await this.client.deleteUpload(conversationId, target)
    } catch (err) {
      toast.error(t(NS, "upload.deleteFailed", { error: err instanceof Error ? err.message : String(err) }))
    }
  }

  retryAttachment(conversationId: string, attachment: AgentInputAttachment): void {
    if (!attachment.file) {
      toast.error(t(NS, "upload.cannotRetry", { name: attachment.name }))
      return
    }
    const queued = { ...attachment, upload: { state: "queued" as const, loaded: 0, total: attachment.file.size } }
    this.patchAttachment(conversationId, attachment.id, queued, false)
    this.startUpload(conversationId, queued)
  }

  private patchAttachment(conversationId: string, id: string, patch: Partial<AgentInputAttachment>, save: boolean) {
    const cur = this.drafts.get(conversationId)
    if (!cur || !cur.attachments.some((a) => a.id === id)) return
    this.update(
      conversationId,
      { ...cur, attachments: cur.attachments.map((a) => (a.id === id ? { ...a, ...patch } : a)) },
      save
    )
  }

  private startUpload(conversationId: string, att: AgentInputAttachment) {
    const file = att.file
    if (!file) return
    const controller = new AbortController()
    const entry: { conversationId: string; controller: AbortController; uploadId?: string } = { conversationId, controller }
    this.uploads.set(att.id, entry)
    let lastProgress = 0
    this.patchAttachment(conversationId, att.id, { upload: { state: "uploading", loaded: 0, total: file.size } }, false)
    void this.client
      .upload(conversationId, file, {
        signal: controller.signal,
        onBegin: (uploadId) => {
          entry.uploadId = uploadId
        },
        onProgress: (loaded) => {
          const now = Date.now()
          if (now - lastProgress < PROGRESS_INTERVAL_MS && loaded < file.size) return
          lastProgress = now
          this.patchAttachment(conversationId, att.id, { upload: { state: "uploading", loaded, total: file.size } }, false)
        },
      })
      .then((done) => {
        this.uploads.delete(att.id)
        this.patchAttachment(
          conversationId,
          att.id,
          {
            upload: undefined,
            file: undefined,
            downloadName: done.fileName,
            path: done.path,
            size: Number(done.size),
            ...(done.width ? { width: done.width, height: done.height } : {}),
          },
          true
        )
      })
      .catch((err: unknown) => {
        this.uploads.delete(att.id)
        if (controller.signal.aborted) return
        const error = err instanceof Error ? err.message : String(err)
        this.patchAttachment(conversationId, att.id, { upload: { state: "failed", loaded: 0, total: file.size, error } }, false)
        if (entry.uploadId) void this.deleteRemote(conversationId, { uploadId: entry.uploadId })
      })
  }

  async restoreDraft(conversationId: string, draft: { text: string; attachments: AgentInputAttachment[] }): Promise<void> {
    if (this.unreadable.has(conversationId)) return // never overwrite a draft we could not read
    const cur = await this.loadDraft(conversationId)
    const kept = new Set(draft.attachments.map((a) => a.downloadName).filter(Boolean))
    for (const old of cur.attachments) {
      if (!old.downloadName || !kept.has(old.downloadName)) this.discardAttachment(conversationId, old)
    }
    this.update(conversationId, { ...cur, text: draft.text, attachments: draft.attachments })
    void this.hydratePreviews(conversationId)
  }

  clearDraft(conversationId: string): void {
    this.update(conversationId, { ...EMPTY_DRAFT, options: this.drafts.get(conversationId)?.options ?? {} }, false)
    this.flush(conversationId)
  }

  private scheduleSave(conversationId: string) {
    const prev = this.saveTimers.get(conversationId)
    if (prev) clearTimeout(prev)
    this.saveTimers.set(
      conversationId,
      setTimeout(() => this.flush(conversationId), SAVE_DELAY_MS)
    )
  }

  private flush(conversationId: string) {
    const timer = this.saveTimers.get(conversationId)
    if (timer) clearTimeout(timer)
    this.saveTimers.delete(conversationId)
    if (this.unreadable.has(conversationId)) return
    const draft = this.drafts.get(conversationId)
    if (!draft) return
    const attachments = draft.attachments.map(persistable).filter((a): a is PersistedAttachment => a !== null)
    const epoch = this.accountEpoch
    const previous = this.saving.get(conversationId) ?? Promise.resolve()
    const next = previous.then(() => {
      if (epoch !== this.accountEpoch) return
      return this.client.putDraft(conversationId, {
        text: draft.text,
        attachmentsJson: attachments.length > 0 ? JSON.stringify(attachments) : "",
        optionsJson: Object.keys(draft.options).length > 0 ? JSON.stringify(draft.options) : "",
      })
    })
      .catch((err: unknown) => {
        toast.error(t(NS, "draft.saveFailed", { error: err instanceof Error ? err.message : String(err) }))
      })
    this.saving.set(conversationId, next)
    void next.finally(() => {
      if (this.saving.get(conversationId) === next) this.saving.delete(conversationId)
    })
  }

  private flushAll() {
    for (const id of [...this.saveTimers.keys()]) this.flush(id)
  }

  async readDownloadUrl(conversationId: string, fileName: string): Promise<string> {
    const { data, mimeType } = await this.client.readDownload(conversationId, fileName)
    return URL.createObjectURL(new Blob([data as BlobPart], { type: mimeType || "application/octet-stream" }))
  }
}
