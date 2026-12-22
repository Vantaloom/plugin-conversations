// 快照规则数据文件的读写（后端 builtin.session-files 的 FileHistoryService）。规则文件是本机的。

import { create } from "@bufbuild/protobuf"
import {
  CommandMetaSchema,
  FileHistoryService as FileHistoryRpc,
  GetSnapshotRulesRequestSchema,
  QosTier,
  SaveSnapshotRulesRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

function commandMeta(nodeId: string) {
  return create(CommandMetaSchema, {
    commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `fh-${Date.now()}`,
    qos: QosTier.P1_CONTROL,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

export interface SnapshotRules {
  rulesJson: string
  defaultRulesJson: string
  path: string
}

export class SnapshotRulesClient {
  private readonly ctx: Context

  constructor(ctx: Context) {
    this.ctx = ctx
  }

  private rpc() {
    return this.ctx.backend.transport.client(FileHistoryRpc)
  }

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private activeScopeNode(): string {
    return this.normalizeNode(this.ctx.backend?.nodeId)
  }

  async getRules(): Promise<SnapshotRules> {
    const res = await this.rpc().getSnapshotRules(
      create(GetSnapshotRulesRequestSchema, { meta: commandMeta(this.activeScopeNode()) })
    )
    return { rulesJson: res.rulesJson, defaultRulesJson: res.defaultRulesJson, path: res.path }
  }

  /** 校验并保存；返回规整后的内容。校验不过时抛错（错误里点名那条坏规则）。 */
  async saveRules(rulesJson: string): Promise<string> {
    const res = await this.rpc().saveSnapshotRules(
      create(SaveSnapshotRulesRequestSchema, {
        meta: commandMeta(this.activeScopeNode()),
        rulesJson,
      })
    )
    return res.rulesJson
  }
}
