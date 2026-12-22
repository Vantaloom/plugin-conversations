// 无感补页的判据与行锚定（#70）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  findTopAnchor,
  scrollTopForAnchor,
  shouldPrefetchEarlier,
  upwardVelocity,
} from "./earlier-prefetch"

test("往上滚的速度：往上为正；往下、停着、采样太旧都是 0", () => {
  assert.equal(upwardVelocity({ top: 1000, at: 0 }, { top: 900, at: 50 }), 2)
  assert.equal(upwardVelocity({ top: 900, at: 0 }, { top: 1000, at: 50 }), 0)
  assert.equal(upwardVelocity({ top: 900, at: 0 }, { top: 900, at: 50 }), 0)
  assert.equal(upwardVelocity({ top: 2000, at: 0 }, { top: 900, at: 1000 }), 0)
  assert.equal(upwardVelocity(null, { top: 900, at: 50 }), 0)
})

test("离顶部不到一屏半就补；远离顶部且慢速不补", () => {
  assert.equal(shouldPrefetchEarlier({ scrollTop: 1100, viewportHeight: 800, velocity: 0 }), true)
  assert.equal(shouldPrefetchEarlier({ scrollTop: 1300, viewportHeight: 800, velocity: 0 }), false)
  assert.equal(shouldPrefetchEarlier({ scrollTop: 5000, viewportHeight: 800, velocity: 1 }), false)
})

test("甩得快提前量变大：按当前速度 0.9 秒内到顶就补", () => {
  // 6 px/ms × 900ms = 5400px 的提前量。
  assert.equal(shouldPrefetchEarlier({ scrollTop: 5000, viewportHeight: 800, velocity: 6 }), true)
  assert.equal(shouldPrefetchEarlier({ scrollTop: 6000, viewportHeight: 800, velocity: 6 }), false)
})

test("视口没量到不补", () => {
  assert.equal(shouldPrefetchEarlier({ scrollTop: 0, viewportHeight: 0, velocity: 0 }), false)
})

const rows = [
  { rowKey: "a", offset: 0, height: 100 },
  { rowKey: "b", offset: 100, height: 300 },
  { rowKey: "c", offset: 400, height: 100 },
]

test("视口顶边上那一行：第一条下边缘越过视口顶边的行；delta 可为负", () => {
  // contentTop = 40（内边距 + 占位）。scrollTop = 200 ⇒ b 的顶边在 140，下边缘 440。
  assert.deepEqual(findTopAnchor(rows, 200, 40), { rowKey: "b", delta: -60 })
  assert.deepEqual(findTopAnchor(rows, 0, 40), { rowKey: "a", delta: 40 })
  assert.equal(findTopAnchor(rows, 10_000, 40), null)
})

test("往前插入一页之后，锚定行回到原来的距离上——与底部同时长高无关", () => {
  const anchor = findTopAnchor(rows, 200, 40)!
  // 前面插入 700px，底部同时长了 500px（流式回复）。
  const after = [
    { rowKey: "x", offset: 0, height: 700 },
    ...rows.map((row) => ({ ...row, offset: row.offset + 700 })),
    { rowKey: "tail", offset: 1200, height: 500 },
  ]
  // 旧口径（总高差）会补 1200，新口径只补 700。
  assert.equal(scrollTopForAnchor(after, anchor, 40), 900)
  // 顶部占位消失（contentTop 40 → 4）：同一行的视觉位置不变。
  assert.equal(scrollTopForAnchor(after, anchor, 4), 864)
  // 锚定行不在了：交给调用方退回。
  assert.equal(scrollTopForAnchor([{ rowKey: "z", offset: 0, height: 10 }], anchor, 40), null)
})
