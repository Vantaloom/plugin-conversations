// 存储页和后端的接口：设置插件的 GetStorageUsage（汇总全部 storage.usage.* 提供方）与 CleanStorage（清孤儿）。

import { create } from "@bufbuild/protobuf"
import {
  CleanStorageRequestSchema,
  CommandMetaSchema,
  GetStorageUsageRequestSchema,
  type GetStorageUsageResponse,
  QosTier,
  SettingsService,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import type { ProviderStatus, StorageSnapshot } from "./storage-model"

export interface CleanResult {
  removed: number
  freedBytes: number
  failures: ProviderStatus[]
}

export class StorageClient {
  private readonly ctx: Context

  constructor(ctx: Context) {
    this.ctx = ctx
  }

  private rpc() {
    return this.ctx.backend.transport.client(SettingsService)
  }

  /** rescan = 后台重扫（扫的时候再取能看到进度）；不扫给上次的结果。 */
  async usage(rescan: boolean): Promise<StorageSnapshot> {
    return toSnapshot(await this.rpc().getStorageUsage(create(GetStorageUsageRequestSchema, { rescan })))
  }

  async cleanOrphans(): Promise<CleanResult> {
    const targetNode = this.ctx.backend?.nodeId || "local"
    const res = await this.rpc().cleanStorage(
      create(CleanStorageRequestSchema, {
        meta: create(CommandMetaSchema, {
          commandId: crypto.randomUUID(),
          qos: QosTier.P1_CONTROL,
          targetNodeId: targetNode,
          clientSentAtUnixMs: BigInt(Date.now()),
        }),
      })
    )
    return {
      removed: res.removed,
      freedBytes: Number(res.freedBytes),
      failures: res.failures.map((f) => ({ capability: f.capability, pluginId: f.pluginId, done: f.done, error: f.error })),
    }
  }
}

function toSnapshot(res: GetStorageUsageResponse): StorageSnapshot {
  return {
    root: res.dataRootPath,
    total: Number(res.totalBytes),
    totalAllocated: Number(res.totalAllocatedBytes),
    items: res.items.map((i) => ({
      conversationId: i.conversationId,
      category: i.category,
      logical: Number(i.logicalBytes),
      allocated: Number(i.allocatedBytes),
      files: Number(i.files),
      orphan: i.orphan,
      path: i.path,
    })),
    unclaimed: res.unclaimed.map((u) => ({
      name: u.name,
      logical: Number(u.logicalBytes),
      allocated: Number(u.allocatedBytes),
      files: Number(u.files),
    })),
    providers: res.providers.map((p) => ({ capability: p.capability, pluginId: p.pluginId, done: p.done, error: p.error })),
    scanning: res.scanning,
    scannedAt: res.scannedAtUnixMs ? Number(res.scannedAtUnixMs) : undefined,
    conversationCount: res.conversationCount,
  }
}
