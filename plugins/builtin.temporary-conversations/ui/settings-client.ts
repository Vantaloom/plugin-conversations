// 清理插件（后端 builtin.temporary-conversations 的 TemporaryConversationsService）的阈值读写，以及阈值主题载荷的解码。

import { create, fromJson, type JsonValue } from "@bufbuild/protobuf"
import {
  CommandMetaSchema,
  GetTemporaryConversationSettingsRequestSchema,
  QosTier,
  TemporaryConversationSettingsSchema,
  TemporaryConversationsService,
  UpdateTemporaryConversationSettingsRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

/** 本机阈值的主题（载荷是 TemporaryConversationSettings 的 protojson；插件停了主题被撤）。 */
export const SETTINGS_TOPIC = "temporary-conversations.settings"

/** 主题载荷 → 分钟数；主题被撤（插件停了）为 null。载荷坏了抛错。 */
export function thresholdFromTopic(data: unknown): number | null {
  if (data === null || data === undefined) return null
  return fromJson(TemporaryConversationSettingsSchema, data as JsonValue).thresholdMinutes
}

export class TemporarySettingsClient {
  private readonly ctx: Context

  constructor(ctx: Context) {
    this.ctx = ctx
  }

  private rpc() {
    return this.ctx.backend.transport.client(TemporaryConversationsService)
  }

  private normalizeNode(machine?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(machine)
      : (machine?.trim() || "local")
  }

  /** 那台机器的阈值（分钟）；machine 不给 = 本机。 */
  async thresholdMinutes(machine?: string): Promise<number> {
    const clean = this.normalizeNode(machine)
    const headers = clean !== "local" ? { "X-Vantaloom-Node-Id": clean } : undefined
    const res = await this.rpc().getTemporaryConversationSettings(create(GetTemporaryConversationSettingsRequestSchema, {}), { headers })
    if (!res.settings) throw new Error("no settings")
    return res.settings.thresholdMinutes
  }

  /** 存当前机器作用域（或指定 machine）的阈值（分钟），给回存下的值；后端随即按新阈值清理一遍。 */
  async saveThresholdMinutes(minutes: number): Promise<number> {
    const targetNode = this.normalizeNode(this.ctx.backend?.nodeId)
    const res = await this.rpc().updateTemporaryConversationSettings(
      create(UpdateTemporaryConversationSettingsRequestSchema, {
        meta: create(CommandMetaSchema, {
          commandId: crypto.randomUUID(),
          qos: QosTier.P1_CONTROL,
          targetNodeId: targetNode,
          clientSentAtUnixMs: BigInt(Date.now()),
        }),
        settings: create(TemporaryConversationSettingsSchema, { thresholdMinutes: minutes }),
      })
    )
    if (!res.settings) throw new Error("no settings")
    return res.settings.thresholdMinutes
  }
}
