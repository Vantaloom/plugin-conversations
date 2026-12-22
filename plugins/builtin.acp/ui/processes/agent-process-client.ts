// 智能体拉起的受监管进程（vantaloom_exec）的读写：列出 / 读输出 / 结束。后端由 builtin.terminal-sessions 实现
// （AgentProcessService，进程监管器在它里面），按会话所在的机器路由。

import { create } from "@bufbuild/protobuf"
import {
  AgentProcessService,
  CommandMetaSchema,
  KillAgentProcessRequestSchema,
  ListAgentProcessesRequestSchema,
  QosTier,
  ReadAgentProcessOutputRequestSchema,
  type AgentProcess,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

export type { AgentProcess }

export interface AgentProcessOutput {
  process?: AgentProcess
  output: string
  truncated: boolean
}

function commandMeta(nodeId: string, qos: QosTier) {
  return create(CommandMetaSchema, {
    commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `ap-${Date.now()}`,
    qos,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

function nodeHeaders(nodeId: string): Record<string, string> | undefined {
  return nodeId && nodeId !== "local" ? { "X-Vantaloom-Node-Id": nodeId } : undefined
}

export class AgentProcessClient {
  constructor(private readonly ctx: Context) {}

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private rpc() {
    return this.ctx.backend.transport.client(AgentProcessService)
  }

  async list(conversationId: string, rawNodeId: string): Promise<AgentProcess[]> {
    const nodeId = this.normalizeNode(rawNodeId)
    const res = await this.rpc().listAgentProcesses(
      create(ListAgentProcessesRequestSchema, { meta: commandMeta(nodeId, QosTier.P1_CONTROL), conversationId }),
      { headers: nodeHeaders(nodeId) }
    )
    return res.processes
  }

  async read(conversationId: string, shellId: string, rawNodeId: string): Promise<AgentProcessOutput> {
    const nodeId = this.normalizeNode(rawNodeId)
    const res = await this.rpc().readAgentProcessOutput(
      create(ReadAgentProcessOutputRequestSchema, {
        meta: commandMeta(nodeId, QosTier.P1_CONTROL),
        conversationId,
        shellId,
      }),
      { headers: nodeHeaders(nodeId) }
    )
    return { process: res.process, output: res.output, truncated: res.truncated }
  }

  async kill(conversationId: string, shellId: string, nodeId: string): Promise<AgentProcess | undefined> {
    const res = await this.rpc().killAgentProcess(
      create(KillAgentProcessRequestSchema, { meta: commandMeta(nodeId, QosTier.P0_INTERACTIVE), conversationId, shellId }),
      { headers: nodeHeaders(nodeId) }
    )
    return res.process
  }
}
