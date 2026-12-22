// 跨会话「现在在等用户的事件」（INPUT_REQUEST_LISTS.feeds 的内置一条）。
//
// 真源在后端内存：acp-host 手里每个会话的权限请求与提问、harness 手里的工具审批。两边各在本机内核主题上发一份完整清单
// （acp-host.pending-inputs / harness.pending-approvals，载荷是 PendingUserInputs 的 JSON），这里订阅就行——不去翻会话事件，
// 也不为了「看看有没有」调 RPC（会把按需拉起的插件凭空拉起来）。主题随插件退出被内核撤下 = 清单清空。
// 多机互联的远端机器不在本机主题上：那台机器上有会话亮起「在等你」旗标时按需调两边的 List RPC。

import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  HarnessService,
  ListPendingApprovalsRequestSchema,
  ListPendingInputsRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"
import { toast } from "@vantaloom/ui/components/sonner"

import type { ConversationRecord } from "../modules/conversation-data/api"

import type { PendingEvent, PendingEventFeed } from "../modules/input-requests/extension-points"
import { decodePendingTopic, PENDING_TOPICS, pendingInputToEvent, remoteWaitingKey } from "./pending-wire"

type TopicKey = keyof typeof PENDING_TOPICS

function nodeHeaders(nodeId: string): Record<string, string> {
  return { "X-Vantaloom-Node-Id": nodeId }
}

export class AgentHostPendingFeed implements PendingEventFeed {
  readonly id = "agent-hosts"
  private readonly local: Record<TopicKey, PendingEvent[]> = { acpHost: [], harness: [] }
  private readonly seen: Record<TopicKey, boolean> = { acpHost: false, harness: false }
  private readonly remote = new Map<string, PendingEvent[]>()
  private remoteKeys = new Map<string, string>()
  private cached: readonly PendingEvent[] | null = null
  private readonly listeners = new Set<() => void>()

  constructor(private readonly ctx: Context) {
    const backend = ctx.backend
    const conversations = ctx.conversations
    ctx.effect(() => {
      const unsubs: Array<() => void> = []
      for (const key of Object.keys(PENDING_TOPICS) as TopicKey[]) {
        const topic = PENDING_TOPICS[key]
        const initial = backend.getTopic<unknown>(topic, undefined)
        if (initial !== undefined) this.applyTopic(key, initial)
        unsubs.push(
          backend.subscribeTopic<unknown>(topic, (ev) => {
            if (ev.kind === "delta") return
            this.applyTopic(key, ev.data)
          })
        )
      }
      unsubs.push(conversations.subscribe(() => this.syncRemote(conversations.list())))
      this.syncRemote(conversations.list())
      return () => {
        for (const unsub of unsubs) unsub()
      }
    }, "input-requests.pending-feed")
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  snapshot = (): readonly PendingEvent[] => {
    if (!this.cached) {
      this.cached = [...this.local.acpHost, ...this.local.harness, ...[...this.remote.values()].flat()]
    }
    return this.cached
  }

  ready = (): boolean => this.seen.acpHost && this.seen.harness

  private emit(): void {
    this.cached = null
    for (const fn of [...this.listeners]) fn()
  }

  private applyTopic(key: TopicKey, data: unknown): void {
    try {
      this.local[key] = decodePendingTopic(data)
    } catch (err) {
      toast.error(String(err instanceof Error ? err.message : err))
      return
    }
    this.seen[key] = true
    this.emit()
  }

  private syncRemote(records: ReadonlyArray<ConversationRecord>): void {
    const next = remoteWaitingKey(records)
    let changed = false
    for (const node of [...this.remote.keys()]) {
      if (!next.has(node)) {
        this.remote.delete(node)
        changed = true
      }
    }
    const prev = this.remoteKeys
    this.remoteKeys = next
    for (const [node, key] of next) {
      if (prev.get(node) !== key) void this.pullRemote(node)
    }
    if (changed) this.emit()
  }

  private async pullRemote(nodeId: string): Promise<void> {
    const transport = this.ctx.backend.transport
    try {
      const [acp, harness] = await Promise.all([
        transport.client(AcpHostService).listPendingInputs(create(ListPendingInputsRequestSchema, {}), { headers: nodeHeaders(nodeId) }),
        transport.client(HarnessService).listPendingApprovals(create(ListPendingApprovalsRequestSchema, {}), { headers: nodeHeaders(nodeId) }),
      ])
      if (!this.remoteKeys.has(nodeId)) return
      this.remote.set(
        nodeId,
        [...acp.inputs, ...harness.inputs].map((input) => ({ conversationId: input.conversationId, event: pendingInputToEvent(input) }))
      )
      this.emit()
    } catch (err) {
      toast.error(String(err instanceof Error ? err.message : err))
    }
  }
}
