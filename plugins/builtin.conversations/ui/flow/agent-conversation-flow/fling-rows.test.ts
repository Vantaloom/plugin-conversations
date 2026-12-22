import assert from "node:assert/strict"
import test from "node:test"

import { FLING_SETTLE_MS, isFastScroll, isFlinging, pickRealRows } from "./fling-rows"

const rows = Array.from({ length: 20 }, (_, i) => ({ rowKey: `r${i}`, offset: i * 100, height: 100 }))

test("甩动：连着几次都超过大半屏、且刚滚过；单独一次大跳不算", () => {
  assert.equal(isFastScroll(3000, 900), true)
  assert.equal(isFastScroll(-600, 900), true)
  assert.equal(isFastScroll(300, 900), false)
  assert.equal(isFlinging({ fastStreak: 3, sinceUserScrollMs: 10 }), true)
  assert.equal(isFlinging({ fastStreak: 1, sinceUserScrollMs: 10 }), false)
  assert.equal(isFlinging({ fastStreak: 3, sinceUserScrollMs: FLING_SETTLE_MS + 1 }), false)
})

test("甩动中：只有已经挂着的真行留着，新进来的都是占位", () => {
  const { real, pending } = pickRealRows({ rows, realBefore: new Set(["r3", "r4"]), flinging: true, viewTop: 500, viewBottom: 1400 })
  assert.deepEqual([...real].sort(), ["r3", "r4"])
  assert.equal(pending, 18)
})

test("停下：视口里的全换真行，视口外按离中心远近每帧换几行", () => {
  const { real, pending } = pickRealRows({ rows, realBefore: new Set(), flinging: false, viewTop: 500, viewBottom: 900, budget: 2 })
  // 视口 500～900 碰到 r5..r8；再加离中心（700）最近的两行 r4、r9。1.5 屏（600px）以内还剩 r0..r3、r10..r14 九行
  assert.deepEqual([...real].sort(), ["r4", "r5", "r6", "r7", "r8", "r9"].sort())
  assert.equal(pending, 9)
})

test("离视口很远的占位不换、也不算还剩", () => {
  const far = [...rows, { rowKey: "far", offset: 50_000, height: 100 }]
  const all = new Set(rows.map((r) => r.rowKey))
  const { real, pending } = pickRealRows({ rows: far, realBefore: all, flinging: false, viewTop: 0, viewBottom: 900 })
  assert.equal(real.has("far"), false)
  assert.equal(pending, 0)
})

test("全是真行时没有待换的", () => {
  const all = new Set(rows.map((r) => r.rowKey))
  assert.equal(pickRealRows({ rows, realBefore: all, flinging: false, viewTop: 0, viewBottom: 900 }).pending, 0)
})
