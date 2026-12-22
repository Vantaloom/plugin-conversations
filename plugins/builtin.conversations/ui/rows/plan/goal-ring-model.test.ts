// 目标行的圆环（L81）：状态 → 比例、颜色、微动效、虚线、状态词。

import assert from "node:assert/strict"
import { test } from "node:test"

import type { AgentConversationFlowGoal } from "../../modules/conversation-flow/api"
import { goalRingModel, latestRoundGoal } from "./goal-ring-model"

const goal = (status: string, extra: Partial<AgentConversationFlowGoal> = {}): AgentConversationFlowGoal => ({
  objective: "把测试修绿",
  status,
  ...extra,
})

test("进行中：没有预算画固定 1/4 弧，信息色、呼吸", () => {
  const m = goalRingModel(goal("active"))
  assert.equal(m.ratio, 0.25)
  assert.equal(m.tone, "info")
  assert.equal(m.motion, "breathe")
  assert.equal(m.dashed, false)
  assert.equal(m.statusKey, "active")
})

test("有预算按已用 / 预算，封顶 1", () => {
  assert.equal(goalRingModel(goal("active", { tokenBudget: 1000, tokensUsed: 250 })).ratio, 0.25)
  assert.equal(goalRingModel(goal("active", { tokenBudget: 1000, tokensUsed: 600 })).ratio, 0.6)
  assert.equal(goalRingModel(goal("active", { tokenBudget: 1000, tokensUsed: 5000 })).ratio, 1)
})

test("完成：满环、成功色、弹一下", () => {
  const m = goalRingModel(goal("complete"))
  assert.deepEqual([m.ratio, m.tone, m.motion, m.statusKey], [1, "success", "pop", "complete"])
})

test("暂停：灰、不动，停在当前比例", () => {
  const m = goalRingModel(goal("paused", { tokenBudget: 100, tokensUsed: 40 }))
  assert.deepEqual([m.ratio, m.tone, m.motion], [0.4, "muted", "none"])
})

test("受阻 / 预算或额度用尽：警告色；用尽是满环", () => {
  assert.equal(goalRingModel(goal("blocked")).tone, "warning")
  for (const status of ["budget_limited", "usage_limited"]) {
    const m = goalRingModel(goal(status))
    assert.deepEqual([m.ratio, m.tone, m.motion], [1, "warning", "none"])
  }
  assert.equal(goalRingModel(goal("budget_limited")).statusKey, "budgetLimited")
  assert.equal(goalRingModel(goal("usage_limited")).statusKey, "usageLimited")
})

test("待确认：虚线底圈、无弧", () => {
  const m = goalRingModel(goal("proposed"))
  assert.deepEqual([m.ratio, m.dashed, m.tone, m.motion], [0, true, "muted", "none"])
})

test("已清除：灰底圈；不认识的状态原样给字、不猜颜色", () => {
  assert.deepEqual([goalRingModel(goal("cleared")).ratio, goalRingModel(goal("cleared")).statusKey], [0, "cleared"])
  const m = goalRingModel(goal("weird"))
  assert.equal(m.statusKey, "")
  assert.equal(m.rawStatus, "weird")
  assert.equal(m.motion, "none")
})

test("组头：取这一组里最近的目标快照，没有目标就是 undefined", () => {
  assert.equal(latestRoundGoal(undefined), undefined)
  assert.equal(latestRoundGoal([{ kind: "plan" }, { kind: "tool" }]), undefined)
  const a = goal("active")
  const b = goal("complete")
  assert.equal(latestRoundGoal([{ kind: "plan", goal: a }, { kind: "tool" }, { kind: "plan", goal: b }, { kind: "plan" }]), b)
  assert.equal(latestRoundGoal([{ kind: "tool", goal: a }]), undefined)
})
