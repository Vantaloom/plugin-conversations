// 视口之上的行量高后的滚动补偿（#193）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  PENDING_ROW_RESIZE_TTL_MS,
  notePendingRowResize,
  ownScrollDelta,
  settlePendingRowResizes,
  type PendingRowResize,
} from "./above-viewport-adjust"

test("#193 原样：量高那次提交模型还没带上新高度 ⇒ 不补；重复回报不重复计；模型追上那次补一次", () => {
  const pending = new Map<string, PendingRowResize>()
  const model = new Map([
    ["a", 260],
    ["b", 72],
  ])
  const heightOf = (key: string) => model.get(key)

  // 行挂载那次提交：子行量到真实高度。
  notePendingRowResize(pending, "a", 260, 1206, 0)
  notePendingRowResize(pending, "b", 72, 71, 0)
  // 同一次提交里父组件结算：模型还是估算高度 ⇒ 一个像素都不能写（写了会被夹到旧底部）。
  assert.equal(settlePendingRowResizes(pending, heightOf, 1), 0)
  // StrictMode 重跑 effect / ResizeObserver 首次回调：同样的高度再报一次，模型仍旧。
  notePendingRowResize(pending, "a", 260, 1206, 5)
  notePendingRowResize(pending, "b", 72, 71, 5)
  assert.equal(settlePendingRowResizes(pending, heightOf, 6), 0)
  // 新高度进了模型：补且只补一次 (1206-260)+(71-72)。
  model.set("a", 1206)
  model.set("b", 71)
  assert.equal(settlePendingRowResizes(pending, heightOf, 10), 945)
  assert.equal(pending.size, 0)
  assert.equal(settlePendingRowResizes(pending, heightOf, 11), 0)
})

test("模型追上之前又量到别的高度：起点不动、终点挪到最新值", () => {
  const pending = new Map<string, PendingRowResize>()
  notePendingRowResize(pending, "a", 200, 500, 0)
  notePendingRowResize(pending, "a", 200, 640, 1)
  assert.equal(settlePendingRowResizes(pending, () => 500, 2), 0)
  assert.equal(settlePendingRowResizes(pending, () => 640, 3), 440)
})

test("变回原高度 = 净零，记录直接消掉；本来就一样高不记", () => {
  const pending = new Map<string, PendingRowResize>()
  notePendingRowResize(pending, "a", 200, 500, 0)
  notePendingRowResize(pending, "a", 200, 200, 1)
  assert.equal(pending.size, 0)
  notePendingRowResize(pending, "b", 300, 300.4, 2)
  assert.equal(pending.size, 0)
})

test("行不在模型里了、或者等太久：丢掉不补", () => {
  const pending = new Map<string, PendingRowResize>()
  notePendingRowResize(pending, "gone", 100, 400, 0)
  notePendingRowResize(pending, "stale", 100, 400, 0)
  const heightOf = (key: string) => (key === "stale" ? 100 : undefined)
  assert.equal(settlePendingRowResizes(pending, heightOf, PENDING_ROW_RESIZE_TTL_MS + 1), 0)
  assert.equal(pending.size, 0)
})

test("#283 线：结算时复查仍在视口之上——滚进视口的行丢掉不补", () => {
  const pending = new Map<string, PendingRowResize>()
  const model = new Map([
    ["above", 100],
    ["visible", 200],
    ["pending", 300],
  ])
  notePendingRowResize(pending, "above", 100, 500, 0)
  notePendingRowResize(pending, "visible", 200, 600, 0)
  notePendingRowResize(pending, "pending", 300, 700, 0)
  const heightOf = (key: string) => model.get(key)
  // 记账时三行都在视口之上；结算时 visible 已滚进视口（增长画在屏上，不补），
  // pending 的高度模型还没追上（模型仍是 300）留到下次。
  const stillAbove = (key: string) => key !== "visible"
  model.set("above", 500)
  model.set("visible", 600)
  assert.equal(settlePendingRowResizes(pending, heightOf, 1, stillAbove), 400)
  assert.equal(pending.size, 1)
  assert.ok(pending.has("pending"))
  // 下一帧模型追上 pending：行仍在视口之上 → 补。
  model.set("pending", 700)
  assert.equal(settlePendingRowResizes(pending, heightOf, 2, stillAbove), 400)
  assert.equal(pending.size, 0)
})

test("#283 线：复查用旧底边——行整行在上、长大到刚抵视口仍然要补", () => {
  const pending = new Map<string, PendingRowResize>()
  // 行旧底边 1000 正好在折叠线（scrollTop=1000）：长到 500 后新底边 1400 已过线，
  // 但增长全在折叠线以上——必须补。谓词按旧高度算：offset(900)+from(100)≤1000。
  const rowOffset = 900
  const scrollTop = 1000
  const model = new Map([["row", 100]])
  notePendingRowResize(pending, "row", 100, 500, 0, rowOffset)
  model.set("row", 500)
  const stillAbove = (key: string, entry: PendingRowResize) =>
    (entry.offset ?? rowOffset) + entry.from <= scrollTop
  assert.equal(settlePendingRowResizes(pending, (k) => model.get(k), 1, stillAbove), 400)
  // 用户滚进了该行（scrollTop 990 < 旧底边）：增长画在屏上，丢掉不补。
  const pending2 = new Map<string, PendingRowResize>()
  notePendingRowResize(pending2, "row", 100, 500, 0, rowOffset)
  const scrolledIntoView = (key: string, entry: PendingRowResize) =>
    (entry.offset ?? rowOffset) + entry.from <= 990
  assert.equal(settlePendingRowResizes(pending2, (k) => model.get(k), 1, scrolledIntoView), 0)
  assert.equal(pending2.size, 0)
})

test("#283 线：同批量高里前行增高推大偏移——按记账时 offset 复查，收缩仍补", () => {
  // A 在 B 之上：A 100→500（+400），B 200→50（−150）。记账时 B.offset=100；
  // 结算时模型里 B 的偏移已被 A 推大到 500。scrollTop=650：B 的旧底边
  // 100+200=300 ≤ 650，两行都整行在视口之上——收缩的 −150 必须补。
  // 用现行偏移判（500+200=700>650）会误丢，谓词必须按记账时 offset。
  const pending = new Map<string, PendingRowResize>()
  notePendingRowResize(pending, "a", 100, 500, 0, 0)
  notePendingRowResize(pending, "b", 200, 50, 0, 100)
  const model = new Map([["a", 500], ["b", 50]])
  const stillAbove = (key: string, entry: PendingRowResize) =>
    (entry.offset ?? 0) + entry.from <= 650
  assert.equal(settlePendingRowResizes(pending, (k) => model.get(k), 1, stillAbove), 250)
  assert.equal(pending.size, 0)
})

test("ownScrollDelta：程序化写入从滚动位移里剔出来", () => {
  // 纯回声：位移全是写入那一份 → own 部分 = 全部位移。
  assert.equal(ownScrollDelta({ delta: 4900, ownDelta: 4900 }), 4900)
  // 写入 + 同向滚轮：own 部分只算债，多出来的位移是用户的。
  assert.equal(ownScrollDelta({ delta: 5200, ownDelta: 4900 }), 4900)
  // 反向滚轮：own 债务方向不符 → 不扣。
  assert.equal(ownScrollDelta({ delta: -300, ownDelta: 4900 }), 0)
  // 被浏览器裁掉的写入（写入 915000 实到 4600）：own 部分封顶为实际位移，
  // 不凭空造出反向位移（调用方扣一次就清零，残债不跨帧重复扣）。
  assert.equal(ownScrollDelta({ delta: 4600, ownDelta: 915000 }), 4600)
  // 无位移 → 0。
  assert.equal(ownScrollDelta({ delta: 0, ownDelta: 4900 }), 0)
})
