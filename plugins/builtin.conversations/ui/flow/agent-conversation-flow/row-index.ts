// 虚拟行的查找：按 rowKey 取行、按纵坐标找行。纯函数。
//
// 行数上万（十万次工具调用的会话）时，每帧都 `rows.find(按 key)`、从头扫到视口那一行，就是每帧几毫秒的白耗（压测
// 实测：拖滚动条 / 触控板甩动时这几处加起来占脚本时间的三成）。行数组每次重建都是新数组：按数组身份缓存一张
// key → 下标的表（第一次用到时建，之后 O(1)）；行按 offset 递增排列，按纵坐标找行用二分。

type KeyedRow = { rowKey: string }
type PlacedRow = { offset: number; height: number }

const INDEX = new WeakMap<readonly KeyedRow[], Map<string, number>>()

/**
 * 新的行数组和旧的那份 rowKey 一一对应、顺序不变（只是行高 / 位置变了）时，直接沿用旧数组那张表——量高、算高
 * 每改一次行高就重建一次行数组，表跟着重建就是每次几千上万项的白耗。调用方保证「同一批行、同一个顺序」。
 */
export function adoptRowIndex(rows: readonly KeyedRow[], previous: readonly KeyedRow[]): void {
  if (rows === previous || INDEX.has(rows)) return
  const index = INDEX.get(previous)
  if (index && previous.length === rows.length) INDEX.set(rows, index)
}

/** rows 里 rowKey 对应的下标；没有给 -1。 */
export function rowIndexOf(rows: readonly KeyedRow[], rowKey: string): number {
  let index = INDEX.get(rows)
  if (!index) {
    index = new Map()
    for (let i = 0; i < rows.length; i++) index.set(rows[i]!.rowKey, i)
    INDEX.set(rows, index)
  }
  return index.get(rowKey) ?? -1
}

/** rows 里 rowKey 对应的行（和 `rows.find((r) => r.rowKey === rowKey)` 一样，但不扫全表）。 */
export function rowByKey<T extends KeyedRow>(rows: readonly T[], rowKey: string): T | undefined {
  const i = rowIndexOf(rows, rowKey)
  return i < 0 ? undefined : rows[i]
}

/**
 * 第一条下边缘（offset + height）大于 y 的行的下标；都不大于给 rows.length。行按 offset 递增、高度非负，
 * 下边缘单调不减，所以可以二分（和从头扫到第一条满足的结果相同）。
 */
export function firstRowEndingAfter(rows: readonly PlacedRow[], y: number): number {
  let lo = 0
  let hi = rows.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    const row = rows[mid]!
    if (row.offset + row.height > y) hi = mid
    else lo = mid + 1
  }
  return lo
}

/** 第一条下边缘（offset + height）不小于 y 的行的下标；都小于给 rows.length。 */
export function firstRowEndingAtOrAfter(rows: readonly PlacedRow[], y: number): number {
  let lo = 0
  let hi = rows.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    const row = rows[mid]!
    if (row.offset + row.height >= y) hi = mid
    else lo = mid + 1
  }
  return lo
}

/** 第一条上边缘（offset）大于 y 的行的下标；都不大于给 rows.length。 */
export function firstRowStartingAfter(rows: readonly PlacedRow[], y: number): number {
  let lo = 0
  let hi = rows.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    if (rows[mid]!.offset > y) hi = mid
    else lo = mid + 1
  }
  return lo
}
