// 错误事件折叠 / 尾错误判据的回归（A7）。
//
// 钉住：① 只有结束最近一次运行的那条错误是尾错误（之后只可能跟系统提醒行）；
// ② 相邻同类错误折叠到最后一张、计数正确、中间的系统提醒行保留；③ 任何非系统
// 提醒事件都切断折叠链；④ 没有错误时原样返回同一个数组（引用不变）。

import assert from "node:assert/strict"
import { test } from "node:test"

import { annotateErrorEvents } from "./error-folding"

type FlowEvent = {
  id: string
  kind: string
  title: string
  status?: string
  meta?: string
  detail?: string
  retryable?: boolean
  isTailError?: boolean
  repeatCount?: number
}

function error(id: string, title = "account is disabled", extra: Partial<FlowEvent> = {}): FlowEvent {
  return { id, kind: "error", title, status: "failed", meta: "403", retryable: true, ...extra }
}
function note(id: string): FlowEvent {
  return { id, kind: "system-note", title: "后台命令结果送达（1 项）", status: "done" }
}
function user(id: string): FlowEvent {
  return { id, kind: "user", title: "继续" }
}
function assistant(id: string): FlowEvent {
  return { id, kind: "assistant", title: "好的", status: "done" }
}

const annotate = (events: FlowEvent[]) =>
  annotateErrorEvents(events as never) as unknown as FlowEvent[]

test("没有错误：原样返回同一个数组", () => {
  const events = [user("u1"), assistant("a1")]
  const result = annotate(events)
  assert.equal(result, events as unknown as FlowEvent[])
})

test("只有最后一条、之后没有用户/助手输出的错误是尾错误", () => {
  const result = annotate([
    user("u1"),
    error("e1"),
    user("u2"),
    error("e2", "timeout"),
    note("n1"),
  ])
  assert.deepEqual(
    result.map((event) => [event.id, Boolean(event.isTailError)]),
    [["u1", false], ["e1", false], ["u2", false], ["e2", true], ["n1", false]]
  )
  // 非错误事件按引用透传。
  assert.equal(result[0]?.kind, "user")
})

test("错误之后有了新的用户消息或助手输出 ⇒ 不再是尾错误", () => {
  const afterUser = annotate([error("e1"), user("u1")])
  assert.equal(afterUser[0]?.isTailError, undefined)
  const afterAssistant = annotate([error("e1"), note("n1"), assistant("a1")])
  assert.equal(afterAssistant[0]?.isTailError, undefined)
})

test("相邻同类错误折叠成最后一张并标 × N，中间的系统提醒行保留", () => {
  const result = annotate([
    user("u1"),
    error("e1"),
    error("e2"),
    note("n1"),
    error("e3"),
    error("e4"),
  ])
  assert.deepEqual(
    result.map((event) => event.id),
    ["u1", "n1", "e4"]
  )
  assert.equal(result[2]?.repeatCount, 4)
  assert.equal(result[2]?.isTailError, true)
})

test("status / meta / title / detail 任一不同就不折叠", () => {
  const result = annotate([
    error("e1"),
    error("e2", "account is disabled", { meta: "429" }),
    error("e3", "account is disabled", { meta: "429", detail: "x" }),
    error("e4", "account is disabled", { meta: "429", detail: "x", status: "done" }),
  ])
  assert.deepEqual(result.map((event) => event.id), ["e1", "e2", "e3", "e4"])
  assert.ok(result.every((event) => event.repeatCount === undefined))
})

test("任何非系统提醒事件都切断折叠链", () => {
  const result = annotate([error("e1"), user("u1"), error("e2")])
  assert.deepEqual(result.map((event) => event.id), ["e1", "u1", "e2"])
  assert.equal(result[2]?.repeatCount, undefined)
  const viaAssistant = annotate([error("e1"), assistant("a1"), error("e2")])
  assert.deepEqual(viaAssistant.map((event) => event.id), ["e1", "a1", "e2"])
})

test("单张错误没有 repeatCount；折叠后不动输入数组", () => {
  const input = [error("e1"), error("e2")]
  const snapshot = input.map((event) => event.id)
  const result = annotate(input)
  assert.equal(result.length, 1)
  assert.equal(result[0]?.id, "e2")
  assert.equal(result[0]?.repeatCount, 2)
  assert.deepEqual(input.map((event) => event.id), snapshot)
  assert.equal(annotate([error("e1")])[0]?.repeatCount, undefined)
})
