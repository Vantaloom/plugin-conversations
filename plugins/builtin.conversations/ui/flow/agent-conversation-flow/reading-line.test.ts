import assert from "node:assert/strict"
import test from "node:test"

import { guardRoundDirection, READING_FOCUS, readingLine, roundAtLine, scrollTopForReadingLine } from "./reading-line"

const VH = 900

test("阅读线：最顶在视口顶边，中间在四分之一处，最底在视口底边", () => {
  const max = 100_000
  assert.equal(readingLine(0, VH, max), 0)
  assert.equal(readingLine(50_000, VH, max), 50_000 + VH * READING_FOCUS)
  assert.equal(readingLine(max, VH, max), max + VH)
})

test("阅读线随 scrollTop 单调递增，从内容顶扫到内容底（每一轮都会被扫到）", () => {
  for (const max of [100, 700, 1800, 5000, 200_000]) {
    let prev = -Infinity
    for (let s = 0; s <= max; s += Math.max(1, max / 997)) {
      const y = readingLine(s, VH, max)
      assert.ok(y >= prev, `max ${max} s ${s}: ${y} < ${prev}`)
      prev = y
    }
    assert.equal(readingLine(0, VH, max), 0)
    assert.equal(readingLine(max, VH, max), max + VH)
  }
})

test("滚不动（内容不够一屏）算最后一轮", () => {
  assert.equal(readingLine(0, VH, 0), Number.POSITIVE_INFINITY)
  assert.equal(roundAtLine([0, 300, 500], readingLine(0, VH, -20)), 2)
})

test("点时间轴：让某一轮的顶边落在阅读线上", () => {
  const max = 100_000
  for (const y of [0, 10, 450, 33_333, 99_000, 100_500, 100_900]) {
    const s = scrollTopForReadingLine(y, VH, max)
    assert.ok(s >= 0 && s <= max)
    if (y > 0 && y < max + VH) assert.ok(Math.abs(readingLine(s, VH, max) - y) < 1, `y ${y} → s ${s} → ${readingLine(s, VH, max)}`)
  }
  assert.equal(scrollTopForReadingLine(-50, VH, max), 0)
  assert.equal(scrollTopForReadingLine(200_000, VH, max), max)
})

test("阅读线落在哪一轮：最后一个起点 ≤ 阅读线的；在第一轮之上也算第一轮", () => {
  const starts = [100, 400, 420, 1000]
  assert.equal(roundAtLine(starts, 0), 0)
  assert.equal(roundAtLine(starts, 100), 0)
  assert.equal(roundAtLine(starts, 419), 1)
  assert.equal(roundAtLine(starts, 420), 2)
  assert.equal(roundAtLine(starts, 5000), 3)
  assert.equal(roundAtLine([], 10), -1)
})

test("很短的一轮也轮得到：慢慢往下滚，当前轮按顺序一个一个过、不跳也不倒退", () => {
  // 几十轮，高度从 40 到 2000 不等，最后几轮都很短（挤在最后一屏里）。
  const heights = [800, 40, 60, 1200, 50, 2000, 45, 45, 300, 900, 40, 40, 40, 60]
  const starts: number[] = []
  let y = 0
  for (const h of heights) {
    starts.push(y)
    y += h
  }
  const max = y - VH
  let seen = -1
  let prev = -1
  for (let s = 0; s <= max; s += 5) {
    const next = guardRoundDirection(prev, roundAtLine(starts, readingLine(s, VH, max)), 5)
    assert.ok(next === prev || next === prev + 1, `s ${s}: ${prev} → ${next}`)
    prev = next
    seen = Math.max(seen, next)
  }
  assert.equal(prev, heights.length - 1)
  assert.equal(seen, heights.length - 1)
})

test("方向护栏：往下滚不往前跳，往上滚不往后跳，没滚不拦", () => {
  assert.equal(guardRoundDirection(5, 4, 10), 5)
  assert.equal(guardRoundDirection(5, 6, 10), 6)
  assert.equal(guardRoundDirection(5, 6, -10), 5)
  assert.equal(guardRoundDirection(5, 4, -10), 4)
  assert.equal(guardRoundDirection(5, 9, 0), 9)
  assert.equal(guardRoundDirection(-1, 3, -10), 3)
})
