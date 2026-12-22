
import assert from "node:assert/strict"
import { test } from "node:test"

import {
  decayedSpeed,
  isOwnScrollWrite,
  isShrinkClamp,
  OVERSCAN_ENTER,
  OVERSCAN_EXIT,
  OVERSCAN_FAST_MAX,
  overscanForSide,
  retainedTrailingBase,
  windowTopFromAnchor,
} from "./flow-window"

test("速度取「本次跳的」与「上次衰减后的」的较大者", () => {
  assert.equal(decayedSpeed(0, 1200), 1200)
  // 下一次只动了 20px，但上一跳很快：窗口按衰减后的 720 撑住。
  assert.equal(decayedSpeed(1200, 20), 720)
  // 一直很慢就回到静态量级。
  let speed = 2000
  for (let i = 0; i < 20; i += 1) speed = decayedSpeed(speed, 10)
  assert.ok(speed < OVERSCAN_ENTER / 1.8)
})

test("朝运动方向的一面按速度放大，背向的一面保持静态", () => {
  assert.equal(overscanForSide({ speed: 0, toward: true, base: OVERSCAN_ENTER }), OVERSCAN_ENTER)
  assert.equal(overscanForSide({ speed: 900, toward: false, base: OVERSCAN_ENTER }), OVERSCAN_ENTER)
  assert.equal(overscanForSide({ speed: 900, toward: true, base: OVERSCAN_ENTER }), 1620)
  // 封顶：再快也是有限的一窗。
  assert.equal(overscanForSide({ speed: 99999, toward: true, base: OVERSCAN_ENTER }), OVERSCAN_FAST_MAX)
  // 速度低于静态量时不缩小。
  assert.equal(overscanForSide({ speed: 10, toward: true, base: OVERSCAN_EXIT }), OVERSCAN_EXIT)
})

test("窗口上边缘由锚定行算出，插入一整页也不变", () => {
  const rows = [
    { rowKey: "a", offset: 0 },
    { rowKey: "b", offset: 5000 },
    { rowKey: "c", offset: 9000 },
  ]
  // 视口顶边落在 b 之上 120px（即视口顶边 = b 的顶边 - (-120)?）
  const anchor = { rowKey: "b", delta: -120 }
  assert.equal(windowTopFromAnchor(anchor, rows), 5120)
  // 前面插了一页（4000px）：平移之后锚定行算出来的原点跟着平移 —— 视口里还是同一段内容。
  const shifted = rows.map((row) => ({ ...row, offset: row.offset + 4000 }))
  assert.equal(windowTopFromAnchor(anchor, shifted), 9120)
})

test("锚定行没了 / 没有锚：退回按 scrollTop 裁", () => {
  const rows = [{ rowKey: "a", offset: 0 }]
  assert.equal(windowTopFromAnchor({ rowKey: "gone", delta: 10 }, rows), null)
  assert.equal(windowTopFromAnchor(null, rows), null)
  assert.equal(windowTopFromAnchor(undefined, rows), null)
  // 顶边不会被算成负数。
  assert.equal(windowTopFromAnchor({ rowKey: "a", delta: 80 }, rows), 0)
})

test("值对得上才算「这一帧的滚动是我们自己写的」", () => {
  assert.equal(isOwnScrollWrite({ current: 1000, written: 1000, sinceWriteMs: 20, windowMs: 250 }), true)
  assert.equal(isOwnScrollWrite({ current: 1001.2, written: 1000, sinceWriteMs: 20, windowMs: 250 }), false)
  assert.equal(isOwnScrollWrite({ current: 1000, written: 1000, sinceWriteMs: 400, windowMs: 250 }), false)
})

test("头部裁剪的浏览器钳位不算用户上滚（#283 裁剪路径）", () => {
  const base = {
    scrollHeightBefore: 109562,
    scrollHeightAfter: 12678,
    clientHeight: 862,
    overscroll: 0,
  }
  // 裁剪后 scrollTop 被钳到新底部：是布局钳位，不是用户往回翻。
  assert.equal(
    isShrinkClamp({ ...base, delta: -92633, scrollTop: 11816 }),
    true
  )
  // 贴底的误差放一像素内。
  assert.equal(
    isShrinkClamp({ ...base, delta: -5000, scrollTop: 11815.2 }),
    true
  )
  // 高度没缩水时贴底的负位移照旧算用户滚动。
  assert.equal(
    isShrinkClamp({
      ...base,
      scrollHeightBefore: 12678,
      delta: -800,
      scrollTop: 11816,
    }),
    false
  )
  // 缩水了但落点不在新底部（用户趁机往上翻）不算钳位。
  assert.equal(
    isShrinkClamp({ ...base, delta: -90000, scrollTop: 4000 }),
    false
  )
  // 正位移（往下滚）与微小噪声都不是钳位。
  assert.equal(isShrinkClamp({ ...base, delta: 20, scrollTop: 11816 }), false)
  assert.equal(isShrinkClamp({ ...base, delta: -0.4, scrollTop: 11816 }), false)
})

test("高速行进时身后侧的离场余量跟着速度放大（#283 遗留）", () => {
  // 静止 / 慢速：仍是静态余量，日常滚动行为不变。
  assert.equal(retainedTrailingBase(0), OVERSCAN_EXIT)
  assert.equal(retainedTrailingBase(500), OVERSCAN_EXIT)
  // 高速：超过 EXIT 后按速度放大，身后行不批量卸载（scrollHeight 不来回缩涨）。
  assert.equal(retainedTrailingBase(20000), 20000)
  // 上限同样是 FAST_MAX，不会因为极端速度无限放大。
  assert.equal(retainedTrailingBase(99999), OVERSCAN_FAST_MAX)
})
