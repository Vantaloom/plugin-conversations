// 回复正文算高的算术（外边距折叠、列表、引用、代码块、表格）。量尺是假的：每个字一样宽、宽度够就不折行——
// 浏览器里折几行由 pretext 管（stress.mjs 的 heights 一项逐行对照真实 DOM），这里只钉竖向怎么加。

import assert from "node:assert/strict"
import test from "node:test"

import { getMarkdownBlocks } from "../markdown-blocks"
import { parseSessionLink, type SessionLink, sessionLinkText } from "../session-links"
import { CSS_LINE_METRICS } from "./line-metrics"
import { collapseInto, inlineVideoHeight, markdownBox, stackBoxes, TABLE_VIDEO_HEIGHT } from "./markdown-layout"
import type { InlineRun, TextMeasurer } from "./types"

const CHAR = 10
const width = (runs: readonly InlineRun[]) =>
  runs.reduce((sum, run) => sum + ("box" in run ? run.box : Array.from(run.text).length * CHAR + (run.extraWidth ?? 0)), 0)
const FAKE: TextMeasurer = {
  lineCount: (runs, max) => {
    const w = width(runs)
    return w === 0 ? 0 : Math.ceil(w / max)
  },
  naturalWidth: (runs, preWrap) => {
    if (!preWrap) return width(runs)
    let widest = 0
    for (const run of runs) if ("text" in run) for (const line of run.text.split("\n")) widest = Math.max(widest, Array.from(line).length * CHAR)
    return widest
  },
}
const LINE = CSS_LINE_METRICS.body
const box = (md: string, w = 600) =>
  markdownBox(getMarkdownBlocks(md), w, { measurer: FAKE, metrics: CSS_LINE_METRICS, hasDeliverable: false, containerMt: 4 })

test("相邻外边距取大的；没有内外边距的容器让首末块的外边距穿出去", () => {
  assert.deepEqual(stackBoxes([{ mt: 0, h: 10, mb: 8 }, { mt: 16, h: 20, mb: 8 }]), { mt: 0, h: 46, mb: 8 })
  assert.deepEqual(collapseInto({ mt: 20, h: 30, mb: 8 }, 4, 6), { mt: 20, h: 30, mb: 8 })
  assert.deepEqual(collapseInto({ mt: 0, h: 0, mb: 0 }, 4, 6), { mt: 6, h: 0, mb: 0 })
})

test("一段字：行数 × 行高，段后 8 与容器下边距 6 折叠成 8", () => {
  const short = box("一句话")
  assert.equal(short.h, LINE)
  assert.equal(short.mt, 4)
  assert.equal(short.mb, 8)
  // 70 个字 × 10px = 700px，600px 宽折成两行；软换行（段内的换行）各算一行。
  assert.equal(box("字".repeat(70)).h, 2 * LINE)
  assert.equal(box("第一行\n第二行\n第三行").h, 3 * LINE)
})

test("两段之间隔 8；标题的上边距压过前一段的下边距；开头的标题上边距是 4", () => {
  assert.equal(box("甲\n\n乙").h, 2 * LINE + 8)
  const withHeading = box("甲\n\n## 标题")
  assert.equal(withHeading.h, LINE + 18 + CSS_LINE_METRICS.heading[1])
  assert.equal(box("# 开头").mt, 4)
})

test("列表：缩进 28、项间 6、子列表上边距 6", () => {
  const list = box("- 一\n- 二\n  - 二点一")
  assert.equal(list.h, LINE + 6 + (LINE + 6 + LINE))
  // 缩进 28 让字少了一截：58 个字在 600 宽里一行（580），在列表里（572）就得两行。
  assert.equal(box("字".repeat(58)).h, LINE)
  assert.equal(box(`- ${"字".repeat(58)}`).h, 2 * LINE)
})

test("引用：左边让出 17，最后一块不带下边距，整块下边距 8", () => {
  const quote = box("> 甲\n>\n> 乙")
  assert.equal(quote.h, 2 * LINE + 8)
  assert.equal(quote.mb, 8)
})

test("代码块：上下内边距 14、边框 1、行高 18；最长的一行比框宽就多一条 5px 的横向滚动条", () => {
  assert.equal(box("```\na\nb\n```").h, 2 + 28 + 2 * 18)
  assert.equal(box(`\`\`\`\n${"x".repeat(80)}\n\`\`\``).h, 2 + 28 + 18 + 5)
})

test("表格：边框 1 + 滚动区上下 6 + 每行 34；放得下就不折", () => {
  assert.equal(box("| a | b |\n| --- | --- |\n| 1 | 2 |\n| 3 | 4 |").h, 2 + 12 + 3 * 34)
})

test("块级图片 / 公式 / 图表：给猜测值并标成不精确", () => {
  assert.equal(box("一句话").exact, true)
  assert.equal(box("![图](a.png)").exact, false)
  assert.equal(box("$$\nx^2\n$$").exact, false)
  assert.equal(box("```mermaid\ngraph TD; A-->B\n```").exact, false)
})

test("L57：<proposed_plan> 标签行不占高；计划标题首行让出图标宽度（1.3em）", () => {
  const H1 = CSS_LINE_METRICS.heading[0]
  // 10 个字 = 100px；宽 120 时普通标题一行放得下，计划标题首行少了 24 × 1.3 = 31.2px，折成两行。
  assert.equal(box("# 0123456789", 120).h, H1)
  assert.equal(box("<proposed_plan>\n# 0123456789\n</proposed_plan>", 120).h, 2 * H1)
  // 宽度够的时候和普通标题一样高：标签行本身没有高度。
  assert.equal(box("<proposed_plan>\n# 0123456789\n</proposed_plan>", 600).h, box("# 0123456789", 600).h)
})

test("文件引用 / 产物 token 前面的彩色图标与外边距算进宽度（L68 13a）；反引号里的路径算代码里的图标", () => {
  const at = (md: string, w: number, hasDeliverable: boolean) =>
    markdownBox(getMarkdownBlocks(md), w, { measurer: FAKE, metrics: CSS_LINE_METRICS, hasDeliverable, containerMt: 4 }).h / LINE
  // token 只显示文件名（12-16 用户定）：「看 src/abcdefgh.ts」原文 17 个字 = 170px；是 token 时算「看 」20px +
  // 「abcdefgh.ts」110px + 图标与外边距 (0.16 + 0.92 + 0.14 + 0.16) × 14 ≈ 19.3px = 149.3px。
  assert.equal(at("看 src/abcdefgh.ts", 160, false), 2)
  assert.equal(at("看 src/abcdefgh.ts", 160, true), 1)
  assert.equal(at("看 src/abcdefgh.ts", 140, true), 2)
  // 产物标记按显示名算 token 宽（不是块级图片）。
  assert.equal(at("[[artifact:image artifact://art_1|c.png]]", 600, true), 1)
  // `src/abcdefgh.ts`：代码里只显示「abcdefgh.ts」11 个字 = 110 + 代码左右内边距 2 × 0.4 × 12.6 + 图标 1.06 × 12.6 ≈ 133.4；
  // 不是 token 时是整段 16 个字 = 160 + 10.1 = 170.1。
  assert.equal(at("`src/abcdefgh.ts`", 140, true), 1)
  assert.equal(at("`src/abcdefgh.ts`", 130, true), 2)
  assert.equal(at("`src/abcdefgh.ts`", 140, false), 2)
})

test("L55 会话链接：token 的字就是渲染用的那个（宿主给的当前标题），图标与外边距和文件引用一样算进宽度", () => {
  const labels: Record<string, string | null> = { "conv-a": "修登录页", "conv-b": null }
  const sessionLabel = (link: SessionLink) => {
    const title = labels[link.conversationId] ?? null
    return title && link.roundId ? `${title} · 第 3 轮` : title
  }
  const texts: string[] = []
  const capturing: TextMeasurer = {
    lineCount: (runs, max) => {
      for (const run of runs) if ("text" in run) texts.push(run.text)
      return FAKE.lineCount(runs, max)
    },
    naturalWidth: FAKE.naturalWidth,
  }
  const at = (md: string, w: number, withLinks = true) =>
    markdownBox(getMarkdownBlocks(md), w, {
      measurer: capturing,
      metrics: CSS_LINE_METRICS,
      hasDeliverable: true,
      ...(withLinks ? { sessionLabel } : {}),
      containerMt: 4,
    }).h / LINE

  // 「修登录页」4 个字 = 40px + 图标与外边距 (0.16 + 0.92 + 0.14 + 0.16) × 14 = 19.32px：60 宽放得下，59 宽折行。
  const md = "[旧的长长长长长标题](vantaloom://sessions/conv-a)"
  assert.equal(at(md, 60), 1)
  assert.equal(at(md, 59), 2)
  // 量的是宿主给的标题（和 token 渲染的 sessionLinkText 同一个字），不是作者写的旧字。
  texts.length = 0
  at(md, 600)
  assert.equal(texts.join(""), sessionLinkText(sessionLabel(parseSessionLink("vantaloom://sessions/conv-a")!), "旧的长长长长长标题", parseSessionLink("vantaloom://sessions/conv-a")!))
  assert.equal(texts.join(""), "修登录页")
  // 带轮次：「修登录页 · 第 3 轮」。
  texts.length = 0
  at("[x](vantaloom://sessions/conv-a/rounds/r3)", 600)
  assert.equal(texts.join(""), "修登录页 · 第 3 轮")
  // 会话不在会话记录里：作者写的字。
  texts.length = 0
  at("[已删的会话](vantaloom://sessions/conv-b)", 600)
  assert.equal(texts.join(""), "已删的会话")
  // 没有会话链接的办法（宿主没给）：普通链接，量链接文字、不带图标。
  texts.length = 0
  assert.equal(at("[旧的长长长长长标题](vantaloom://sessions/conv-a)", 600, false), 1)
  assert.equal(texts.join(""), "旧的长长长长长标题")
  // 形状不对的不认：按普通链接文字算。
  texts.length = 0
  at("[旧的](vantaloom://sessions/conv-a/extra)", 600)
  assert.equal(texts.join(""), "旧的")
})

test("回复里的视频按 16:9 框算（L70）：宽 min(行宽, 32rem)、上下外边距 16；表格里 12rem 宽；仍标成不精确", () => {
  assert.equal(inlineVideoHeight(600), 16 + 288)
  assert.equal(inlineVideoHeight(512), 16 + 288)
  assert.equal(inlineVideoHeight(320), 16 + 180)
  assert.equal(TABLE_VIDEO_HEIGHT, 4 + 108 + 4)
  const at = (md: string, w: number) =>
    markdownBox(getMarkdownBlocks(md), w, { measurer: FAKE, metrics: CSS_LINE_METRICS, hasDeliverable: true, containerMt: 4 })
  const video = "[[artifact:video https://x.test/a.mp4|a.mp4]]"
  // 段落至少一行（和图片同一口径），视频块本身按框宽算：宽一点框就高一点，过了 32rem 不再长。
  assert.equal(at(video, 600).h, inlineVideoHeight(600) + LINE)
  assert.equal(at(video, 600).h - at(video, 320).h, 288 - 180)
  assert.equal(at(video, 900).h, at(video, 600).h)
  assert.equal(at(video, 600).exact, false)
  // 图片仍是猜的 216，和视频不同。
  assert.notEqual(at("[[artifact:image https://x.test/a.png|a.png]]", 600).h, at(video, 600).h)
})
