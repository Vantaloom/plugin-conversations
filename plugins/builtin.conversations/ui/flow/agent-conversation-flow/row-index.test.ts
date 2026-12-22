import assert from "node:assert/strict"
import test from "node:test"

import {
  firstRowEndingAfter,
  firstRowEndingAtOrAfter,
  firstRowStartingAfter,
  rowByKey,
  rowIndexOf,
} from "./row-index"

/** 随机行：高度 0～120（含 0 高的行），offset 累加。 */
function rowsOf(seed: number, count: number) {
  let s = seed
  const rand = () => ((s = (s * 1103515245 + 12345) % 2147483648) / 2147483648)
  const rows: { rowKey: string; offset: number; height: number }[] = []
  let offset = 0
  for (let i = 0; i < count; i++) {
    const height = rand() < 0.1 ? 0 : Math.floor(rand() * 120)
    rows.push({ rowKey: `r${i}`, offset, height })
    offset += height
  }
  return rows
}

const linear = <T,>(rows: readonly T[], hit: (row: T) => boolean) => {
  const i = rows.findIndex(hit)
  return i < 0 ? rows.length : i
}

test("二分找行和从头扫的结果相同（含 0 高的行、边界值）", () => {
  for (let seed = 1; seed < 30; seed++) {
    const rows = rowsOf(seed, 300)
    const total = rows.at(-1)!.offset + rows.at(-1)!.height
    const probes = [-10, 0, 1, total - 1, total, total + 10, ...rows.slice(0, 40).flatMap((r) => [r.offset, r.offset + r.height, r.offset + 0.5])]
    for (const y of probes) {
      assert.equal(firstRowEndingAfter(rows, y), linear(rows, (r) => r.offset + r.height > y), `endingAfter ${y}`)
      assert.equal(firstRowEndingAtOrAfter(rows, y), linear(rows, (r) => r.offset + r.height >= y), `endingAtOrAfter ${y}`)
      assert.equal(firstRowStartingAfter(rows, y), linear(rows, (r) => r.offset > y), `startingAfter ${y}`)
    }
  }
})

test("按 key 取行：有的给行、没有的给 undefined；换一个数组重新建表", () => {
  const rows = rowsOf(7, 50)
  assert.equal(rowByKey(rows, "r17"), rows[17])
  assert.equal(rowIndexOf(rows, "r49"), 49)
  assert.equal(rowByKey(rows, "nope"), undefined)
  const next = rows.slice(10)
  assert.equal(rowIndexOf(next, "r17"), 7)
  assert.equal(rowIndexOf(next, "r3"), -1)
})

test("空数组", () => {
  assert.equal(firstRowEndingAfter([], 5), 0)
  assert.equal(firstRowStartingAfter([], 5), 0)
  assert.equal(rowByKey([], "x"), undefined)
})
