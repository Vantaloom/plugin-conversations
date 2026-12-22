// 挂起的跳转（#199）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  PENDING_JUMP_MS,
  settlePendingJump,
  startPendingJump,
} from "./pending-jump"

test("#199 原样：补历史那次提交比固定延时晚 ⇒ 行没到就接着等，到了那次落过去", () => {
  const rows = new Set<string>(["run-9-user"])
  const has = (id: string) => rows.has(id)
  const pending = startPendingJump("run-2-user", 1000)
  // 旧做法在 60ms 处调一次、找不到行就作废；现在几次提交都只是等。
  assert.equal(settlePendingJump(pending, has, 1060), "wait")
  assert.equal(settlePendingJump(pending, has, 1900), "wait")
  rows.add("run-2-user")
  assert.equal(settlePendingJump(pending, has, 2400), "land")
})

test("过期作废：行一直没来就不再跳，哪怕之后才出现", () => {
  const pending = startPendingJump("run-2-user", 0)
  assert.equal(settlePendingJump(pending, () => false, PENDING_JUMP_MS), "wait")
  assert.equal(settlePendingJump(pending, () => true, PENDING_JUMP_MS + 1), "expire")
})

test("没有挂起的跳转不做事", () => {
  assert.equal(settlePendingJump(null, () => true, 0), "none")
})
