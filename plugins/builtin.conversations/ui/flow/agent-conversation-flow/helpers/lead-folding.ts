// 显示层的两条「前缀」派生（判据放在数据层，行组件只读属性）：
//
//   · 审批不单独占行：用户在输入框上方的停靠卡上作出的决定，标在那次调用这一行的前面（「已批准 运行 …」）。
//     审批事件本身从流里拿掉。还没决定的，那次调用标成「等待审批」（toolPhase approving）：它其实还没开始跑。
//   · 思考不单独占行：紧挨在一次调用前面的思考并进那一行（「思考 3s 并 运行 …」，点「思考」看内容）；
//     后面不是调用（回复、用户消息、结尾还在想）的连续几段思考并成一行（「思考了 3 次」）。
//
// 不变量（同 error-folding.ts）：没有可并的东西时原样返回输入数组；没改动的事件按引用透传；改动过的事件按
// 「原事件 + 前缀内容」缓存，前缀没变就复用上一次的对象（行高缓存、行 memo 都按对象身份记）。

import type { AgentConversationFlowEvent } from "../types"

/** 能把思考并进来的调用：它们的行都画在 FlowLineButton / LinkLine 上，前缀有地方放。 */
const THOUGHT_TARGET_KINDS: ReadonlySet<string> = new Set([
  "tool",
  "read",
  "search",
  "change",
  "browser",
  "skill",
  "memory",
  "plan",
])

const leadCache = new WeakMap<AgentConversationFlowEvent, { key: string; value: AgentConversationFlowEvent }>()

function withLead(
  event: AgentConversationFlowEvent,
  patch: Partial<AgentConversationFlowEvent>,
  key: string
): AgentConversationFlowEvent {
  const hit = leadCache.get(event)
  if (hit && hit.key === key) return hit.value
  const value = { ...event, ...patch }
  leadCache.set(event, { key, value })
  return value
}

function thoughtsKey(thoughts: readonly AgentConversationFlowEvent[]): string {
  return thoughts
    .map((t) => `${t.id}:${t.detail?.length ?? 0}:${t.durationMs ?? 0}:${t.isStreaming ? 1 : 0}`)
    .join("|")
}

/** 审批对应的那次调用：同一轮里、审批之前最近的一条命令相同的调用；没有命令时取之前最近的一次调用。 */
function findApprovedCall(events: readonly AgentConversationFlowEvent[], approvalIndex: number): number {
  const approval = events[approvalIndex]!
  const command = approval.approval?.command?.trim()
  let fallback = -1
  for (let i = approvalIndex - 1; i >= 0; i -= 1) {
    const candidate = events[i]!
    if (candidate.kind === "user") break
    if (candidate.roundId && approval.roundId && candidate.roundId !== approval.roundId) break
    if (!THOUGHT_TARGET_KINDS.has(candidate.kind) && candidate.kind !== "subagent") continue
    if (command && candidate.shellMeta?.command?.trim() === command) return i
    if (fallback < 0) fallback = i
  }
  return command ? -1 : fallback
}

/** 还在等用户批准的调用（事件 id）。已经跑完的不算：审批没人答就停了的，那一行自己写着结果。 */
export function callsAwaitingApproval(events: readonly AgentConversationFlowEvent[]): ReadonlySet<string> {
  const ids = new Set<string>()
  events.forEach((event, index) => {
    if (event.kind !== "approval" || event.status !== "pending") return
    const call = events[findApprovedCall(events, index)]
    if (call && call.status !== "done" && call.status !== "failed") ids.add(call.id)
  })
  return ids
}

function outcomeOf(approval: AgentConversationFlowEvent): AgentConversationFlowEvent["approvalOutcome"] | undefined {
  if (approval.status === "done") return { decision: "approved", note: approval.approval?.decisionNote }
  if (approval.status === "failed") return { decision: "rejected", note: approval.approval?.decisionNote }
  return undefined
}

/** 审批 → 调用行前缀；审批事件拿掉。 */
function foldApprovals(events: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent[] {
  const outcomes = new Map<number, NonNullable<AgentConversationFlowEvent["approvalOutcome"]>>()
  const dropped = new Set<number>()
  events.forEach((event, index) => {
    if (event.kind !== "approval") return
    dropped.add(index)
    const outcome = outcomeOf(event)
    if (!outcome) return
    const target = findApprovedCall(events, index)
    if (target >= 0) outcomes.set(target, outcome)
  })
  const awaiting = callsAwaitingApproval(events)
  const out: AgentConversationFlowEvent[] = []
  events.forEach((event, index) => {
    if (dropped.has(index)) return
    if (awaiting.has(event.id)) {
      out.push(withLead(event, { toolPhase: "approving" }, "approval:pending"))
      return
    }
    const outcome = outcomes.get(index)
    out.push(
      outcome
        ? withLead(event, { approvalOutcome: outcome }, `approval:${outcome.decision}:${outcome.note ?? ""}`)
        : event
    )
  })
  return out
}

/** 思考 → 下一次调用的前缀；后面不是调用的连续几段思考并成一行。 */
function foldThoughts(events: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent[] {
  const out: AgentConversationFlowEvent[] = []
  let pending: AgentConversationFlowEvent[] = []

  const flushStandalone = () => {
    if (pending.length === 1) out.push(pending[0]!)
    else if (pending.length > 1) out.push(mergeThoughts(pending))
    pending = []
  }

  for (const event of events) {
    if (event.kind === "thought") {
      pending.push(event)
      continue
    }
    if (pending.length > 0 && THOUGHT_TARGET_KINDS.has(event.kind)) {
      const thoughts = pending
      pending = []
      const prevKey = event.approvalOutcome ? `approval:${event.approvalOutcome.decision}:${event.approvalOutcome.note ?? ""}` : ""
      out.push(withLead(event, { leadThoughts: thoughts }, `${prevKey}#thoughts:${thoughtsKey(thoughts)}`))
      continue
    }
    flushStandalone()
    out.push(event)
  }
  flushStandalone()
  return out
}

/** 连着的几段思考并成一行：内容按段落接起来，时长相加，正在流式的那段决定整行是否在流式。 */
function mergeThoughts(thoughts: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent {
  const first = thoughts[0]!
  const detail = thoughts
    .map((t) => t.detail?.trim() ?? "")
    .filter(Boolean)
    .join("\n\n---\n\n")
  const durationMs = thoughts.reduce((sum, t) => sum + (t.durationMs ?? 0), 0)
  const isStreaming = thoughts.some((t) => t.isStreaming)
  return withLead(
    first,
    {
      id: first.id,
      detail,
      durationMs: durationMs || undefined,
      isStreaming,
      thoughtCount: thoughts.length,
    },
    `merged:${thoughtsKey(thoughts)}`
  )
}

/** 入口：先把审批并到调用上，再把思考并到调用上。 */
export function foldLeads(events: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent[] {
  let hasLead = false
  for (const event of events) {
    if (event.kind === "approval" || event.kind === "thought") {
      hasLead = true
      break
    }
  }
  if (!hasLead) return events as AgentConversationFlowEvent[]
  return foldThoughts(foldApprovals(events))
}

/** 前缀里「思考」那段的总时长（毫秒，0 = 不知道）。 */
export function leadThoughtDuration(thoughts: readonly AgentConversationFlowEvent[]): number {
  return thoughts.reduce((sum, t) => sum + (t.durationMs ?? 0), 0)
}
