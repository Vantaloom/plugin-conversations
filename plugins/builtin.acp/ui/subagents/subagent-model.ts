// 子代理的数据小工具（纯函数，不碰界面）：对话流里一次子代理调用是什么动作、叫什么、正在跑的有哪些、对应哪个子会话。
//
// 子代理调用 = kind 为 subagent 的工具事件（Claude Code 的 Agent / Task、Codex 的 spawnAgent…、Vantaloom 的
// spawn_subagent，同化规则见 sdk/go/harness）。能进入的子代理是一个子会话：parentConversationId 指父会话、
// parentEventId 指派它出来的那一行。Vantaloom 的子代理是普通会话（能发消息）；Claude Code、Codex 和 Antigravity 进程内部的
// 子代理是只读的转写镜像（readOnly）。

import type { ConversationRecord } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../../../builtin.conversations/ui/modules/conversation-flow/api"

/**
 * 一次子代理调用做的事：派出去 / 发消息 / 等它 / 结束它 / 恢复它 / 其他编排；子代理自己这边：给主代理发消息、
 * 完成并汇报（finish_subagent）。
 */
export type SubagentAction =
  | "dispatch"
  | "message"
  | "messageParent"
  | "finish"
  | "wait"
  | "stop"
  | "resume"
  | "list"
  | "orchestrate"
  | "manage"

const ACTION_BY_TOOL: Record<string, SubagentAction> = {
  agent: "dispatch",
  task: "dispatch",
  spawn_subagent: "dispatch",
  invoke_subagent: "dispatch",
  spawn_agent: "dispatch",
  spawnagent: "dispatch",
  // 跑保存的工作流 / 一次编排多个代理（L81：不猜成一次派发）。
  swarm: "orchestrate",
  run_workflow: "orchestrate",
  workflow: "orchestrate",
  send_input: "message",
  sendinput: "message",
  send_message: "message",
  sendmessage: "message",
  followup_task: "message",
  followuptask: "message",
  wait: "wait",
  wait_agent: "wait",
  close_agent: "stop",
  closeagent: "stop",
  interrupt_agent: "stop",
  interruptagent: "stop",
  resume_agent: "resume",
  resumeagent: "resume",
  finish_subagent: "finish",
  stop_subagent: "stop",
  stop_agent: "stop",
  stopagent: "stop",
  list_agents: "list",
  listagents: "list",
  list_agent_models: "list",
  listagentmodels: "list",
}

/** 后端按入参定下的动作（一个工具名多个动作，L81）。 */
const BACKEND_ACTIONS: ReadonlySet<string> = new Set(["stop", "list", "orchestrate", "manage"])

/** 这次调用的原生工具名（小写、去掉 MCP 前缀）。 */
export function subagentToolName(event: AgentConversationFlowEvent): string {
  const meta = (event as { toolMeta?: { originToolName?: string; toolName?: string } }).toolMeta
  const raw = meta?.originToolName || meta?.toolName || event.diagnostics?.toolName || ""
  const lower = raw.trim().toLowerCase()
  const cut = lower.lastIndexOf("__")
  return cut >= 0 ? lower.slice(cut + 2) : lower
}

export function subagentAction(event: AgentConversationFlowEvent): SubagentAction {
  // 一个工具名多个动作（Antigravity manage_subagents）、或编排类调用：后端已经定了动作，先认它。
  const decided = event.subagents?.[0]?.action
  if (decided && BACKEND_ACTIONS.has(decided)) return decided as SubagentAction
  if (event.kind === "subagent" && subagentToolName(event).endsWith("_dispatch")) return "dispatch"
  const action = ACTION_BY_TOOL[subagentToolName(event)] ?? "manage"
  if (action === "message" && subagentToolName(event) === "send_message" && rawInputField(event, "to") === "parent") {
    return "messageParent"
  }
  return action
}

/** 行上写的名字：派发时写的描述（同化成了 title），没有就是事件标题；子代理自己那边的动作不带名字。 */
export function subagentName(event: AgentConversationFlowEvent): string {
  const action = subagentAction(event)
  if (action === "finish" || action === "messageParent") return ""
  return (event.subagents?.[0]?.title || event.title || "").trim()
}

function rawInputField(event: AgentConversationFlowEvent, key: string): string {
  const raw = event.diagnostics?.rawInput
  if (!raw) return ""
  try {
    const value = (JSON.parse(raw) as Record<string, unknown>)[key]
    return typeof value === "string" ? value.trim().toLowerCase() : ""
  } catch {
    return ""
  }
}

/** 派发时的完整输入（工具原始入参里的 description / prompt）。 */
export function subagentDispatchInput(event: AgentConversationFlowEvent): { description?: string; prompt?: string } {
  const raw = event.diagnostics?.rawInput
  if (raw) {
    try {
      const parsed = JSON.parse(raw) as Record<string, unknown>
      const pick = (...keys: string[]) => {
        for (const key of keys) {
          const v = parsed[key]
          if (typeof v === "string" && v.trim()) return v.trim()
        }
        return undefined
      }
      const prompt = pick("prompt", "Prompt", "message", "Message", "task")
      const description = pick("description", "Description", "title", "name")
      if (prompt || description) return { description, prompt }
    } catch {
      // 入参不是 JSON（没记原始入参的旧事件）：用同化时截下的那段。
    }
  }
  const sub = event.subagents?.[0]
  return { description: sub?.title || undefined, prompt: sub?.detail || undefined }
}

/** 子代理的结果（结束后）：同化时记下的结果，没有就是这次调用的输出。 */
export function subagentResult(event: AgentConversationFlowEvent): string {
  return (event.subagents?.[0]?.result || event.detail || "").trim()
}

/** 还活着的子代理（进行中或等待中，见 SubagentStatus）。 */
export function subagentAlive(record: Pick<ConversationRecord, "subagentStatus">): boolean {
  return record.subagentStatus === "running" || record.subagentStatus === "waiting"
}

export function isRunningEvent(event: AgentConversationFlowEvent): boolean {
  return event.status === "running" || event.status === "pending" || event.isStreaming === true
}

/** 这一行派出来的子会话（没有 = 这个智能体的子代理不能进入）。 */
export function subagentConversations(records: readonly ConversationRecord[], parentId: string, eventId: string) {
  return records.filter((record) => record.parentConversationId === parentId && record.parentEventId === eventId)
}

export function subagentConversation(
  records: ReadonlyArray<ConversationRecord>,
  parentId: string,
  eventId: string
): ConversationRecord | undefined {
  const matches = subagentConversations(records, parentId, eventId)
  return matches.length === 1 ? matches[0] : undefined
}

/** 派发返回后，异步子任务仍可能被停止或失败。子会话有自己的终态。 */
export function subagentIssue(event: AgentConversationFlowEvent, child?: Pick<ConversationRecord, "subagentStatus">) {
  const status = child?.subagentStatus ?? event.status
  return status === "failed" || status === "stopped" ? status : undefined
}

/** 子代理上报的上下文用量（用了多少 / 窗口多大）；没报过用量是空的，没报过窗口只写用量。 */
export function subagentContextTokens(
  child: Pick<ConversationRecord, "contextUsedTokens" | "contextWindowTokens"> | undefined
): string {
  if (!child?.contextUsedTokens) return ""
  const used = child.contextUsedTokens.toLocaleString()
  return child.contextWindowTokens ? `${used} / ${child.contextWindowTokens.toLocaleString()}` : used
}

export interface RunningSubagent {
  key: string
  name: string
  /** 进行中 / 等待中（本轮结束了，在等它起的后台命令等叫醒它）。 */
  status: "running" | "waiting"
  startedAt?: number
  /** 派它出来的那一行（后台跑的子会话在派发调用返回后就没有了）。 */
  event?: AgentConversationFlowEvent
  /** 它的子会话（能进入的子代理才有）。 */
  conversation?: ConversationRecord
}

/**
 * 输入框上方「子代理」卡片里的条目：进行中和等待中的。正在跑的派发调用，加上还活着、但派发调用已经返回的子会话
 * （后台子代理）。新派的在前。
 */
export function runningSubagents(
  events: ReadonlyArray<AgentConversationFlowEvent>,
  records: ReadonlyArray<ConversationRecord>,
  parentId: string
): RunningSubagent[] {
  const children = records.filter((r) => r.parentConversationId === parentId)
  const out: RunningSubagent[] = []
  const seen = new Set<string>()
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]!
    if (event.kind !== "subagent" || !isRunningEvent(event) || subagentAction(event) !== "dispatch") continue
    const matches = children.filter((c) => c.parentEventId === event.id)
    // A batch has one tool row but each live child owns a separate card below.
    if (matches.length > 1) continue
    const conversation = matches[0]
    if (conversation) seen.add(conversation.id)
    out.push({
      key: event.id,
      name: subagentName(event) || conversation?.title || "",
      status: conversation?.subagentStatus === "waiting" ? "waiting" : "running",
      startedAt: event.startedAtMs ?? event.createdAt,
      event,
      conversation,
    })
  }
  for (const conversation of children) {
    if (!subagentAlive(conversation) || seen.has(conversation.id)) continue
    out.push({
      key: conversation.id,
      name: conversation.title,
      status: conversation.subagentStatus === "waiting" ? "waiting" : "running",
      startedAt: conversation.createdAt,
      conversation,
    })
  }
  return out.sort((a, b) => (b.startedAt ?? 0) - (a.startedAt ?? 0))
}
