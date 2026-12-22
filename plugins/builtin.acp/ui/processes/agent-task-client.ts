// 智能体自己起的后台任务（Claude Code 的后台 Bash / Monitor、Codex 的后台终端、Antigravity 转到后台的命令）：不经
// Vantaloom 的进程监管器，由 builtin.acp-host 问会话里正在跑的智能体列出 / 结束（G7）、读输出（H8，任务带 hasOutput 时）。
// 智能体没在跑、或不报后台任务时清单为空。

import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  CommandMetaSchema,
  ListAgentTasksRequestSchema,
  QosTier,
  ReadAgentTaskOutputRequestSchema,
  StopAgentTaskRequestSchema,
  type AgentTask,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

export type { AgentTask }

function commandMeta(nodeId: string, qos: QosTier) {
  return create(CommandMetaSchema, {
    commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `at-${Date.now()}`,
    qos,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

function nodeHeaders(nodeId: string): Record<string, string> | undefined {
  return nodeId && nodeId !== "local" ? { "X-Vantaloom-Node-Id": nodeId } : undefined
}

export class AgentTaskClient {
  constructor(private readonly ctx: Context) {}

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private rpc() {
    return this.ctx.backend.transport.client(AcpHostService)
  }

  async list(conversationId: string, rawNodeId: string): Promise<AgentTask[]> {
    const nodeId = this.normalizeNode(rawNodeId)
    const res = await this.rpc().listAgentTasks(
      create(ListAgentTasksRequestSchema, { meta: commandMeta(nodeId, QosTier.P1_CONTROL), conversationId }),
      { headers: nodeHeaders(nodeId) }
    )
    return res.tasks
  }

  /** 任务输出的末尾；读不到（文件不在、智能体没在跑……）时抛出原因。 */
  async readOutput(conversationId: string, taskId: string, rawNodeId: string): Promise<{ text: string; truncated: boolean }> {
    const nodeId = this.normalizeNode(rawNodeId)
    const res = await this.rpc().readAgentTaskOutput(
      create(ReadAgentTaskOutputRequestSchema, { meta: commandMeta(nodeId, QosTier.P1_CONTROL), conversationId, taskId }),
      { headers: nodeHeaders(nodeId) }
    )
    return { text: res.text, truncated: res.truncated }
  }

  /** 结束一个任务；智能体说没结束成（任务已经不在了）时返回 false。 */
  async stop(conversationId: string, taskId: string, rawNodeId: string): Promise<boolean> {
    const nodeId = this.normalizeNode(rawNodeId)
    const res = await this.rpc().stopAgentTask(
      create(StopAgentTaskRequestSchema, { meta: commandMeta(nodeId, QosTier.P0_INTERACTIVE), conversationId, taskId }),
      { headers: nodeHeaders(nodeId) }
    )
    return res.stopped
  }
}
