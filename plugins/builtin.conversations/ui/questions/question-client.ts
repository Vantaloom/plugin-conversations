// 回答智能体的提问（acp-host AnswerElicitation）、告诉宿主用户开始作答了（TouchElicitation，时限作废）。
// 按会话所在的机器路由。

import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  AnswerElicitationRequestSchema,
  CommandMetaSchema,
  QosTier,
  TouchElicitationRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import type { QuestionAnswer } from "./question-model"

function commandMeta(nodeId: string) {
  return create(CommandMetaSchema, {
    commandId: typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `aq-${Date.now()}`,
    qos: QosTier.P0_INTERACTIVE,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

function nodeHeaders(nodeId: string): Record<string, string> | undefined {
  return nodeId && nodeId !== "local" ? { "X-Vantaloom-Node-Id": nodeId } : undefined
}

export class QuestionClient {
  constructor(private readonly ctx: Context) {}

  private rpc() {
    return this.ctx.backend.transport.client(AcpHostService)
  }

  private nodeOf(conversationId: string): string {
    const raw = this.ctx.conversations.get(conversationId).record.machine
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(raw)
      : (raw?.trim() || "local")
  }

  async answer(conversationId: string, elicitationId: string, answers: QuestionAnswer[]): Promise<void> {
    const nodeId = this.nodeOf(conversationId)
    await this.rpc().answerElicitation(
      create(AnswerElicitationRequestSchema, {
        meta: commandMeta(nodeId),
        conversationId,
        elicitationId,
        action: "accept",
        contentJson: JSON.stringify({ answers }),
      }),
      { headers: nodeHeaders(nodeId) }
    )
  }

  async skip(conversationId: string, elicitationId: string): Promise<void> {
    const nodeId = this.nodeOf(conversationId)
    await this.rpc().answerElicitation(
      create(AnswerElicitationRequestSchema, { meta: commandMeta(nodeId), conversationId, elicitationId, action: "decline" }),
      { headers: nodeHeaders(nodeId) }
    )
  }

  async touch(conversationId: string, elicitationId: string): Promise<void> {
    const nodeId = this.nodeOf(conversationId)
    await this.rpc().touchElicitation(
      create(TouchElicitationRequestSchema, { meta: commandMeta(nodeId), conversationId, elicitationId }),
      { headers: nodeHeaders(nodeId) }
    )
  }
}
