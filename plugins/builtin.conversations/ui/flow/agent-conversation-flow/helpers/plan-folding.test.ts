// 计划的显示层合并：每个计划调用拿到它之后那份整份计划；最后一个计划行是当前计划。

import assert from "node:assert/strict"
import { test } from "node:test"

import type { AgentConversationFlowEvent } from "../types"
import { foldPlans, latestPlanSteps } from "./plan-folding"

type Step = { text: string; status: "pending" | "in_progress" | "completed" }

const user = (id: string) => ({ id, kind: "user", title: "go" }) as unknown as AgentConversationFlowEvent
const call = (id: string, steps?: Step[]) =>
  ({ id, kind: "plan", title: "更新了计划", toolMeta: { name: "update_plan" }, planSteps: steps }) as unknown as AgentConversationFlowEvent
const published = (id: string, steps: Step[]) =>
  ({ id, kind: "plan", title: "计划", planSteps: steps }) as unknown as AgentConversationFlowEvent

const s = (text: string, status: Step["status"] = "pending"): Step => ({ text, status })

test("每个调用行显示这次调用之后的整份计划（追加 / 更新的参数只有几步）", () => {
  const events = [
    user("u1"),
    call("c1", [s("a"), s("b")]),
    published("p1", [s("a", "in_progress"), s("b")]),
    call("c2", [s("新增：c")]),
    published("p2", [s("a", "completed"), s("b", "in_progress"), s("c")]),
  ]
  const out = foldPlans(events)
  assert.deepEqual(out.map((e) => e.id), ["u1", "c1", "c2"])
  assert.deepEqual(out[1]!.planSteps!.map((x) => x.text), ["a", "b"])
  assert.equal(out[1]!.planSteps![0]!.status, "in_progress")
  assert.deepEqual(out[2]!.planSteps!.map((x) => x.text), ["a", "b", "c"])
  assert.deepEqual(latestPlanSteps(out).map((x) => x.status), ["completed", "in_progress", "pending"])
})

test("同一个调用之后又发布的（只改状态）更新最近那一行；没有调用的发布每轮只占一行", () => {
  const out = foldPlans([
    user("u1"),
    published("p1", [s("a")]),
    published("p2", [s("a", "completed")]),
    user("u2"),
    published("p3", [s("x")]),
  ])
  assert.deepEqual(out.map((e) => e.id), ["u1", "p1", "u2", "p3"])
  assert.equal(out[1]!.planSteps![0]!.status, "completed")
})

test("目标行之后的计划发布不并进目标行（目标不是计划）", () => {
  const goalRow = {
    id: "g1",
    kind: "plan",
    title: "把测试修绿",
    toolMeta: { name: "vantaloom_goal" },
    goal: { objective: "把测试修绿", status: "active" },
  } as unknown as AgentConversationFlowEvent
  const out = foldPlans([user("u1"), goalRow, published("p1", [s("a", "in_progress")])])
  assert.deepEqual(out.map((e) => e.id), ["u1", "g1", "p1"])
  assert.equal(out[1], goalRow)
  assert.equal(out[1]!.planSteps, undefined)
  assert.deepEqual(latestPlanSteps(out).map((x) => x.text), ["a"])
})

test("内容没变时复用上一次合并出的对象（行高缓存按对象身份记）", () => {
  const c1 = call("c1", [s("a")])
  const p1 = published("p1", [s("a", "in_progress")])
  const first = foldPlans([user("u1"), c1, p1])
  const second = foldPlans([user("u1"), c1, p1])
  assert.equal(first[1], second[1])
})
