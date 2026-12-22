// 计划的显示层派生：
//
// 一次 update_plan 调用在流里有两条事件——调用本身（kind:"plan"，参数里可能只有「追加的几步 / 改了哪几步」）
// 和智能体紧接着发布的整份计划（会话计划事件，kind:"plan"、没有 toolMeta；每次发布单独一条）。流里只留调用
// 那一行，它的步骤换成紧随其后那份完整计划——每个调用行显示的是「这次调用之后」的计划。同一个调用之后又发布
// 的（只改状态、没有新调用）更新最近那一行；整轮没有调用的发布（别的智能体直接发布计划）每轮只占一行，
// 显示最新的一份。这样一轮里最后一个计划行永远是当前的整份计划（组头「步骤 x/y」和任务卡取它）。
//
// 不变量同 lead-folding.ts：没有可并的就原样返回；改动过的事件按原对象缓存，内容没变复用上一次的对象。

import type { AgentConversationFlowEvent } from "../types"

type PlanStep = NonNullable<AgentConversationFlowEvent["planSteps"]>[number]

// 目标行（kind 为 plan、带 goal）不是计划：计划发布不并进它，它自己也不吸走计划（L81）。
function isPlanToolCall(event: AgentConversationFlowEvent): boolean {
  return event.kind === "plan" && !event.goal && Boolean((event as { toolMeta?: unknown }).toolMeta)
}

function isPublishedPlan(event: AgentConversationFlowEvent): boolean {
  return event.kind === "plan" && !event.goal && !(event as { toolMeta?: unknown }).toolMeta
}

const cache = new WeakMap<AgentConversationFlowEvent, { key: string; value: AgentConversationFlowEvent }>()

function stepsKey(steps: readonly PlanStep[]): string {
  return steps.map((s) => `${s.status}:${s.text}`).join("\u0001")
}

function withSteps(event: AgentConversationFlowEvent, steps: PlanStep[]): AgentConversationFlowEvent {
  const key = stepsKey(steps)
  const hit = cache.get(event)
  if (hit && hit.key === key) return hit.value
  const value = { ...event, planSteps: steps }
  cache.set(event, { key, value })
  return value
}

export function foldPlans(events: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent[] {
  if (!events.some(isPublishedPlan)) return events as AgentConversationFlowEvent[]
  const out: AgentConversationFlowEvent[] = []
  // 还没收到快照的最近一次调用；这一轮最近的计划行（调用或独立发布的那一行）。
  let pendingCall = -1
  let lastPlanRow = -1
  for (const event of events) {
    if (event.kind === "user") {
      pendingCall = -1
      lastPlanRow = -1
    }
    if (isPlanToolCall(event)) {
      pendingCall = lastPlanRow = out.length
      out.push(event)
      continue
    }
    if (isPublishedPlan(event)) {
      const target = pendingCall >= 0 ? pendingCall : lastPlanRow
      pendingCall = -1
      if (target >= 0) {
        out[target] = withSteps(out[target]!, [...(event.planSteps ?? [])])
        continue
      }
      lastPlanRow = out.length
    }
    out.push(event)
  }
  return out
}

/** 一组事件里最后一份计划的步骤（组头的「步骤 x/y」用）。 */
export function latestPlanSteps(events: readonly AgentConversationFlowEvent[] | undefined): readonly PlanStep[] {
  if (!events) return []
  for (let i = events.length - 1; i >= 0; i -= 1) {
    const steps = events[i]!.planSteps
    if (events[i]!.kind === "plan" && steps) return steps
  }
  return []
}
