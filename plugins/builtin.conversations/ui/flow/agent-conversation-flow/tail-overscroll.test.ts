// 对话流的尾部可滚空白（#85）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  contentBottomScrollTop,
  cubicBezierEase,
  parseCubicBezier,
} from "./tail-overscroll"

test("内容底不含尾部空白", () => {
  assert.equal(contentBottomScrollTop(2000, 800, 0), 1200)
  assert.equal(contentBottomScrollTop(2400, 800, 400), 1200)
  assert.equal(contentBottomScrollTop(500, 800, 0), 0)
})

test("缓动：解析令牌曲线，端点与单调", () => {
  assert.deepEqual(parseCubicBezier("cubic-bezier(0.2, 0, 0, 1)"), [0.2, 0, 0, 1])
  assert.equal(parseCubicBezier("ease"), null)
  assert.equal(parseCubicBezier("cubic-bezier(0.2, 0, 0)"), null)
  const ease = cubicBezierEase([0.2, 0, 0, 1])
  assert.equal(ease(0), 0)
  assert.equal(ease(1), 1)
  let previous = 0
  for (let x = 0.05; x < 1; x += 0.05) {
    const y = ease(x)
    assert.ok(y >= previous - 1e-9, `不单调：x=${x}`)
    previous = y
  }
  // 减速曲线：前半段走得多。
  assert.ok(ease(0.5) > 0.7)
  // 线性曲线 = 恒等。
  const linear = cubicBezierEase([0, 0, 1, 1])
  assert.ok(Math.abs(linear(0.3) - 0.3) < 1e-4)
})
