// 一轮的产物卡片怎么排（L68 第 3–5、7 条）：小方卡、大卡按比例、最多两行、放不下最后一格是「还有 N 个」，整块的高精确。

import assert from "node:assert/strict"
import test from "node:test"

import {
  ARTIFACT_CARD,
  type ArtifactCardInput,
  bigPreviewWidth,
  isVisualArtifact,
  layoutArtifactCards,
  middleEllipsis,
} from "./artifact-cards-layout"

const file = (id: string, name = `${id}.md`): ArtifactCardInput => ({ id, name, kind: "report" })
const image = (id: string, width: number, height: number): ArtifactCardInput => ({ id, name: `${id}.png`, kind: "image", width, height })
const SMALL = ARTIFACT_CARD.small
const BIG_H = ARTIFACT_CARD.previewHeight + ARTIFACT_CARD.nameHeight
const PAD = ARTIFACT_CARD.padTop + ARTIFACT_CARD.padBottom
const GAP = ARTIFACT_CARD.gap

test("哪些是大卡：图片、SVG、HTML；视频、文档、代码是小方卡", () => {
  assert.equal(isVisualArtifact({ id: "a", name: "a.png", kind: "image" }), true)
  assert.equal(isVisualArtifact({ id: "a", name: "chart.svg", kind: "image", mimeType: "image/svg+xml" }), true)
  assert.equal(isVisualArtifact({ id: "a", name: "page.html", kind: "html" }), true)
  assert.equal(isVisualArtifact({ id: "a", name: "clip.mp4", kind: "video" }), false)
  assert.equal(isVisualArtifact({ id: "a", name: "a.md", kind: "report" }), false)
  assert.equal(isVisualArtifact({ id: "a", name: "a.go", kind: "code" }), false)
})

test("大卡固定高、宽按比例（夹在 92–280，不超过行宽）；HTML 与量不出尺寸的按 4:3", () => {
  assert.equal(bigPreviewWidth(image("a", 200, 100), 600), 240)
  assert.equal(bigPreviewWidth(image("a", 100, 400), 600), 92)
  assert.equal(bigPreviewWidth(image("a", 1000, 100), 600), 280)
  assert.equal(bigPreviewWidth(image("a", 1000, 100), 200), 200)
  assert.equal(bigPreviewWidth({ id: "h", name: "p.html", kind: "html" }, 600), 160)
  assert.equal(bigPreviewWidth({ id: "s", name: "s.svg", kind: "image" }, 600), 160)
})

test("小方卡一行放好几个，放不下换行；高 = 行高之和 + 行间距 + 上下内边距", () => {
  // 600 宽放得下 6 张（6×92 + 5×8 = 592）。
  const one = layoutArtifactCards(["a", "b", "c"].map((id) => file(id)), 600)
  assert.equal(one.lines.length, 1)
  assert.equal(one.hidden, 0)
  assert.equal(one.height, PAD + SMALL)
  const two = layoutArtifactCards(Array.from({ length: 8 }, (_, i) => file(`f${i}`)), 600)
  assert.deepEqual(two.lines.map((line) => line.cards.length), [6, 2])
  assert.equal(two.height, PAD + SMALL + GAP + SMALL)
})

test("大小混排：一行的高是最高的那张", () => {
  const layout = layoutArtifactCards([file("a"), image("b", 160, 120), file("c")], 600)
  assert.equal(layout.lines.length, 1)
  assert.equal(layout.lines[0]!.height, BIG_H)
  assert.equal(layout.height, PAD + BIG_H)
})

test("超过两行：最后一格换成「还有 N 个」，整体不超出两行", () => {
  const items = Array.from({ length: 20 }, (_, i) => file(`f${i}`))
  const layout = layoutArtifactCards(items, 600)
  assert.equal(layout.lines.length, 2)
  // 两行 12 格，最后一格让给「还有 N 个」：放 11 张，藏 9 张。
  assert.deepEqual(layout.lines.map((line) => line.cards.length), [6, 5])
  assert.equal(layout.lines[1]!.more, 9)
  assert.equal(layout.hidden, 9)
  assert.equal(layout.height, PAD + SMALL + GAP + SMALL)
  const shown = layout.lines.reduce((sum, line) => sum + line.cards.length, 0)
  assert.equal(shown + layout.hidden, items.length)
})

test("大卡占满两行时也让出一格给「还有 N 个」", () => {
  const items = Array.from({ length: 6 }, (_, i) => image(`i${i}`, 280, 120))
  // 每张 280 宽，600 宽一行放两张；三行放不下 → 两行里放 3 张 + 「还有 3 个」。
  const layout = layoutArtifactCards(items, 600)
  assert.equal(layout.lines.length, 2)
  assert.deepEqual(layout.lines.map((line) => line.cards.length), [2, 1])
  assert.equal(layout.hidden, 3)
  assert.equal(layout.height, PAD + BIG_H + GAP + BIG_H)
})

test("没有产物或宽度未知：高 0", () => {
  assert.equal(layoutArtifactCards([], 600).height, 0)
  assert.equal(layoutArtifactCards([file("a")], 0).height, 0)
})

test("文件名中间省略、留住前后缀", () => {
  const measure = (text: string) => Array.from(text).length * 10
  assert.equal(middleEllipsis("short.md", 200, measure), "short.md")
  const cut = middleEllipsis("quarterly-report-final-v2.html", 150, measure)
  assert.ok(measure(cut) <= 150, cut)
  assert.ok(cut.endsWith("v2.html"), cut)
  assert.ok(cut.startsWith("quart"), cut)
  assert.ok(cut.includes("…"))
  // 太窄：只留扩展名。
  const tight = middleEllipsis("averyveryverylongname.html", 70, measure)
  assert.ok(measure(tight) <= 70 && tight.endsWith(".html"), tight)
})
