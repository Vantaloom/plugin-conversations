// SessionFilesService（后端 builtin.session-files）的调用：分块上传、删、读、草稿、用量。按会话所在的机器路由。

import { create } from "@bufbuild/protobuf"
import {
  BeginUploadRequestSchema,
  CommandMetaSchema,
  DeleteUploadRequestSchema,
  FinishUploadRequestSchema,
  GetDraftRequestSchema,
  PutDraftRequestSchema,
  QosTier,
  ReadDownloadRequestSchema,
  SessionFilesService as SessionFilesRpc,
  UploadChunkRequestSchema,
  type ComposerDraft as ProtoDraft,
  type UploadedFile,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

function commandMeta(nodeId: string, qos: QosTier = QosTier.P1_CONTROL) {
  return create(CommandMetaSchema, {
    commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `sf-${Date.now()}`,
    qos,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

function nodeHeaders(nodeId: string): Record<string, string> | undefined {
  return nodeId && nodeId !== "local" ? { "X-Vantaloom-Node-Id": nodeId } : undefined
}

export type { UploadedFile }

export class SessionFilesClient {
  constructor(private readonly ctx: Context) {}

  private rpc() {
    return this.ctx.backend.transport.client(SessionFilesRpc)
  }

  private nodeOf(conversationId: string): string {
    const raw = this.ctx.conversations?.get(conversationId).record.machine
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(raw)
      : (raw?.trim() || "local")
  }

  /**
   * 分块上传到会话的 downloads。onBegin 拿到服务端的上传 id（取消时用）；onProgress 报已传字节；signal 中止时不再发后续块
   * （服务端那份半截的由调用方 deleteUpload 清掉）。
   */
  async upload(
    conversationId: string,
    file: File,
    hooks: { onBegin: (uploadId: string) => void; onProgress: (loaded: number) => void; signal: AbortSignal }
  ): Promise<UploadedFile> {
    const nodeId = this.nodeOf(conversationId)
    const headers = nodeHeaders(nodeId)
    const begin = await this.rpc().beginUpload(
      create(BeginUploadRequestSchema, {
        meta: commandMeta(nodeId, QosTier.P0_INTERACTIVE),
        conversationId,
        name: file.name || "file",
        size: BigInt(file.size),
        mimeType: file.type,
      }),
      { headers, signal: hooks.signal }
    )
    hooks.onBegin(begin.uploadId)
    const chunk = begin.chunkBytes || 4 << 20
    let offset = 0
    while (offset < file.size) {
      hooks.signal.throwIfAborted()
      const end = Math.min(file.size, offset + chunk)
      const data = new Uint8Array(await file.slice(offset, end).arrayBuffer())
      await this.rpc().uploadChunk(
        create(UploadChunkRequestSchema, {
          meta: commandMeta(nodeId),
          conversationId,
          uploadId: begin.uploadId,
          offset: BigInt(offset),
          data,
        }),
        { headers, signal: hooks.signal }
      )
      offset = end
      hooks.onProgress(offset)
    }
    const finish = await this.rpc().finishUpload(
      create(FinishUploadRequestSchema, { meta: commandMeta(nodeId), conversationId, uploadId: begin.uploadId }),
      { headers, signal: hooks.signal }
    )
    if (!finish.file) throw new Error("upload finished without a file")
    return finish.file
  }

  async deleteUpload(conversationId: string, target: { uploadId?: string; fileName?: string }): Promise<void> {
    const nodeId = this.nodeOf(conversationId)
    await this.rpc().deleteUpload(
      create(DeleteUploadRequestSchema, {
        meta: commandMeta(nodeId),
        conversationId,
        uploadId: target.uploadId ?? "",
        fileName: target.fileName ?? "",
      }),
      { headers: nodeHeaders(nodeId) }
    )
  }

  async readDownload(conversationId: string, fileName: string): Promise<{ data: Uint8Array; mimeType: string }> {
    const nodeId = this.nodeOf(conversationId)
    const res = await this.rpc().readDownload(
      create(ReadDownloadRequestSchema, { meta: commandMeta(nodeId), conversationId, fileName, maxBytes: 0 }),
      { headers: nodeHeaders(nodeId) }
    )
    return { data: res.data, mimeType: res.mimeType }
  }

  async getDraft(conversationId: string): Promise<ProtoDraft | undefined> {
    const nodeId = this.nodeOf(conversationId)
    const res = await this.rpc().getDraft(create(GetDraftRequestSchema, { meta: commandMeta(nodeId), conversationId }), {
      headers: nodeHeaders(nodeId),
    })
    return res.draft
  }

  async putDraft(conversationId: string, draft: { text: string; attachmentsJson: string; optionsJson: string }): Promise<void> {
    const nodeId = this.nodeOf(conversationId)
    await this.rpc().putDraft(
      create(PutDraftRequestSchema, { meta: commandMeta(nodeId), conversationId, draft }),
      { headers: nodeHeaders(nodeId) }
    )
  }
}
