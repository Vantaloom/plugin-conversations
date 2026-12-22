
import assert from "node:assert/strict"
import { test } from "node:test"

import { initialRowEnter, nextRowEnter } from "./row-enter"

test("挂载时已有的行都不算新来的", () => {
  const state = initialRowEnter(["a", "b", "c"])
  assert.equal(state.fresh.size, 0)
})

test("追加到末尾的是新来的", () => {
  const state = nextRowEnter(initialRowEnter(["a", "b"]), ["a", "b", "c", "d"])
  assert.deepEqual([...state.fresh], ["c", "d"])
})

test("往前补的更早一页、夹在中间的新 key 不算", () => {
  const prepended = nextRowEnter(initialRowEnter(["c", "d"]), ["a", "b", "c", "d"])
  assert.equal(prepended.fresh.size, 0)
  const regrouped = nextRowEnter(initialRowEnter(["a", "b", "c"]), ["a", "g1", "c"])
  assert.equal(regrouped.fresh.size, 0)
})

test("没有新 key：原样返回（不触发更新）", () => {
  const state = initialRowEnter(["a", "b"])
  assert.equal(nextRowEnter(state, ["a", "b"]), state)
  assert.equal(nextRowEnter(state, ["a"]), state)
})

test("整份换掉（一行都对不上）= 重置，全部静止；空会话的第一条是新来的", () => {
  assert.equal(nextRowEnter(initialRowEnter(["a", "b"]), ["x", "y"]).fresh.size, 0)
  assert.deepEqual([...nextRowEnter(initialRowEnter([]), ["u1"]).fresh], ["u1"])
})

test("新来的行之后又来一行：上一批不再算新的（它挂着就不会再放一遍）", () => {
  const first = nextRowEnter(initialRowEnter(["a"]), ["a", "b"])
  const second = nextRowEnter(first, ["a", "b", "c"])
  assert.deepEqual([...second.fresh], ["c"])
})
