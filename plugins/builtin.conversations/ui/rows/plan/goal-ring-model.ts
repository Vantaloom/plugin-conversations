// 目标那一行的圆环（L81）：和「任务」的进度圆环是同一个 ProgressRing，只换颜色、微动效与后面的字。纯函数，单测在旁边。
//
// 状态 → 圆环：
//   进行中   信息色、呼吸；有预算按已用 / 预算（封顶 1），没有预算画固定 1/4 弧
//   暂停     灰、不动，停在当前比例
//   受阻     警告色，停在当前比例
//   预算 / 额度用尽  警告色满环
//   完成     成功色满环，进入时一次 pop
//   待确认   虚线底圈、无弧
//   已清除   灰底圈
// 每种状态都有字（规范 §5：状态不能只靠颜色）。

import type { AgentConversationFlowGoal } from "../../modules/conversation-flow/api"

export type GoalRingTone = "info" | "warning" | "success" | "muted"
export type GoalRingMotion = "none" | "breathe" | "pop"

export interface GoalRingModel {
  /** 实线弧占整圈的比例（0–1）。 */
  ratio: number
  tone: GoalRingTone
  motion: GoalRingMotion
  dashed: boolean
  /** 状态词的键（flow-rows-plan 词典 goal.status.*）；不认识的状态原样显示，见 rawStatus。 */
  statusKey: string
  rawStatus?: string
}

const NO_BUDGET_ACTIVE_RATIO = 0.25

function budgetRatio(goal: AgentConversationFlowGoal): number | undefined {
  const budget = goal.tokenBudget ?? 0
  if (budget <= 0) return undefined
  return Math.max(0, Math.min(1, (goal.tokensUsed ?? 0) / budget))
}

export function goalRingModel(goal: AgentConversationFlowGoal): GoalRingModel {
  const ratio = budgetRatio(goal)
  switch (goal.status) {
    case "active":
      return { ratio: ratio ?? NO_BUDGET_ACTIVE_RATIO, tone: "info", motion: "breathe", dashed: false, statusKey: "active" }
    case "paused":
      return { ratio: ratio ?? 0, tone: "muted", motion: "none", dashed: false, statusKey: "paused" }
    case "blocked":
      return { ratio: ratio ?? 0, tone: "warning", motion: "none", dashed: false, statusKey: "blocked" }
    case "budget_limited":
      return { ratio: 1, tone: "warning", motion: "none", dashed: false, statusKey: "budgetLimited" }
    case "usage_limited":
      return { ratio: 1, tone: "warning", motion: "none", dashed: false, statusKey: "usageLimited" }
    case "complete":
      return { ratio: 1, tone: "success", motion: "pop", dashed: false, statusKey: "complete" }
    case "proposed":
      return { ratio: 0, tone: "muted", motion: "none", dashed: true, statusKey: "proposed" }
    case "cleared":
      return { ratio: 0, tone: "muted", motion: "none", dashed: false, statusKey: "cleared" }
    default:
      return { ratio: ratio ?? 0, tone: "muted", motion: "none", dashed: false, statusKey: "", rawStatus: goal.status }
  }
}

/** 一组（一轮）里最近的目标快照：组头「步骤 x/y」前的圆环有目标时用目标的颜色与微动效，字改成「任务模式 步骤 x/y」（12-17 用户定）。 */
export function latestRoundGoal(
  events: readonly { kind?: string; goal?: AgentConversationFlowGoal }[] | undefined
): AgentConversationFlowGoal | undefined {
  const list = events ?? []
  for (let i = list.length - 1; i >= 0; i -= 1) {
    const e = list[i]!
    if (e.kind === "plan" && e.goal) return e.goal
  }
  return undefined
}
