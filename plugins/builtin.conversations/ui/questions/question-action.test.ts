import assert from "node:assert/strict"
import { test } from "node:test"

import { isSettled, SettledRequests } from "../requests/settled-requests"
import { runQuestionAction } from "./question-action"

const gone = "question is no longer waiting for an answer"
const answered = "question was already answered"

test("touch、提交和跳过只在宿主确认结束后收卡", async () => {
  for (const action of ["touch", "answer", "skip"] as const) {
    assert.equal(await runQuestionAction(action, Promise.resolve()), action !== "touch")
    for (const err of [new Error(`[not found] ${gone}`), `[not_found] ${gone}`, { code: 5, rawMessage: gone },
      new Error(`[failed_precondition] ${answered}`), { code: 9, rawMessage: answered }]) {
      assert.equal(await runQuestionAction(action, Promise.reject(err)), true)
    }
    for (const err of [new Error("offline"), new Error("[not_found] node not found"), new Error("[failed_precondition] busy"),
      new Error(`[unavailable] ${gone}`), { code: 14, rawMessage: gone }, new Error("[invalid_argument] invalid answer")]) {
      await assert.rejects(runQuestionAction(action, Promise.reject(err)), (failure) => failure === err)
    }
  }
})

test("确认结束的题目不会在暂藏计时结束或切换会话后复活，不误伤其他请求", (t) => {
  t.mock.timers.enable({ apis: ["setTimeout", "Date"] })
  const store = new SettledRequests()
  let changes = 0
  const unsubscribe = store.subscribe(() => changes++)
  const before = store.snapshot()
  const key = "agent-questions:q-1"
  store.settle("child", key)
  store.settle("child", key)
  assert.equal(changes, 1)
  unsubscribe()
  t.mock.timers.tick(60_000)
  assert.equal(isSettled(before, "child", key), false)
  assert.equal(isSettled(store.snapshot(), "child", key), true)
  assert.equal(isSettled(store.snapshot(), "parent", key), false)
  assert.equal(isSettled(store.snapshot(), "child", "command-approval:q-1"), false)
  assert.equal(isSettled(store.snapshot(), "child", "agent-questions:q-2"), false)
})
