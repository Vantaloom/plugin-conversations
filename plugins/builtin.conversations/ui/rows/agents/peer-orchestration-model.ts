// 跨会话调度工具（core.orchestration：vantaloom_whoami / _session_list / _session_send / _session_events，L55 起还有
// _session_fork / _session_create / _session_rename / _session_archive）在流里的那一行读的数据：后端同化时写进事件 payload 的
// orchestration（sdk/go/harness assimilate_orchestration.go），经数据层原样摊在事件上。

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

export type PeerOrchestrationAction =
  | "whoami"
  | "list"
  | "send"
  | "subscribe"
  | "events"
  | "fork"
  | "create"
  | "rename"
  | "archive"
  | "unarchive"
export type PeerDelivery = "next_step" | "woke" | "held"

export type PeerOrchestration = {
  action: PeerOrchestrationAction
  /**
   * 对方会话的统一 id（发信 / 等回音 / 看记录 / 改名 / 归档；fork 是被 fork 的那个；新建是建出来的那个，调用返回后才有）。
   * fork / 改名没有 = 调用者自己。
   */
  peerConversationId?: string
  /** 发出去的信（Markdown），点开这一行时渲染（新建会话时给它的第一条消息也是）。 */
  message?: string
  /** 要了回音（对方下一次停下时通知一次）。 */
  notify?: boolean
  /** 宿主怎么交付的：对方在干活下一步读到 / 唤醒了它 / 它被用户停了、排队等用户。 */
  delivery?: PeerDelivery
  /** 给的标题（新建 / 改名 / fork）。 */
  title?: string
}

const ACTIONS = new Set<string>(["whoami", "list", "send", "subscribe", "events", "fork", "create", "rename", "archive", "unarchive"])
const DELIVERIES = new Set<string>(["next_step", "woke", "held"])

export function peerOrchestrationOf(event: AgentConversationFlowEvent): PeerOrchestration | null {
  const raw = (event as AgentConversationFlowEvent & { orchestration?: unknown }).orchestration
  if (!raw || typeof raw !== "object") return null
  const o = raw as Record<string, unknown>
  if (typeof o.action !== "string" || !ACTIONS.has(o.action)) return null
  return {
    action: o.action as PeerOrchestrationAction,
    ...(typeof o.peerConversationId === "string" && o.peerConversationId ? { peerConversationId: o.peerConversationId } : {}),
    ...(typeof o.message === "string" && o.message ? { message: o.message } : {}),
    ...(o.notify === true ? { notify: true } : {}),
    ...(typeof o.delivery === "string" && DELIVERIES.has(o.delivery) ? { delivery: o.delivery as PeerDelivery } : {}),
    ...(typeof o.title === "string" && o.title ? { title: o.title } : {}),
  }
}

/**
 * 这一行的说法（词条键）：fork / 改名没给对方 = 对自己做的；新建在调用返回前还不知道建出来的是哪个，就按给的标题说。
 */
export function peerLabelKey(o: PeerOrchestration): string {
  if ((o.action === "fork" || o.action === "rename") && !o.peerConversationId) return `orch.${o.action}Self`
  return `orch.${o.action}`
}

/** 行尾小字的词条：交付结果，要了回音再加一个。 */
export function peerHintKeys(o: PeerOrchestration): string[] {
  const keys: string[] = []
  if (o.delivery === "next_step") keys.push("orch.delivered")
  else if (o.delivery === "woke") keys.push("orch.woke")
  else if (o.delivery === "held") keys.push("orch.held")
  if (o.notify && o.delivery !== "held") keys.push("orch.awaitReply")
  return keys
}
