// Markdown 块解析的回归（#61）。
//
// 钉的判据：
//   ① 流式增量解析在**每一帧**都与整篇解析逐项一致（随机文档 × 随机步长展开，
//      含未闭合的围栏 / 数学块、表格的「下一行才知道是不是表头」、末行半截）；
//   ② 稳定点之前的块对象引用复用——渲染层的 memo 靠的就是它；
//   ③ 非延长（替换 / 回退 / 含 \r\n）时整篇重来，结果仍然正确；
//   ④ 缓存的条数与总字符数都有上限，超大单条不进缓存。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  computeMarkdownBlocks,
  getMarkdownBlocks,
  markdownBlockCacheStats,
  StreamingMarkdownParser,
} from "./markdown-blocks"

function rng(seed: number): () => number {
  let state = seed >>> 0
  return () => {
    state = (state * 1664525 + 1013904223) >>> 0
    return state / 0x1_0000_0000
  }
}

function sampleDocument(random: () => number): string {
  const pick = <T,>(items: T[]) => items[Math.floor(random() * items.length)]!
  const word = () => pick(["思考", "alpha", "**粗体**", "`code`", "$x^2$", "链接[a](b)", "--", "1.5"])
  const sentence = () => Array.from({ length: 1 + Math.floor(random() * 6) }, word).join(" ")
  const parts: string[] = []
  const count = 2 + Math.floor(random() * 14)
  for (let i = 0; i < count; i++) {
    switch (Math.floor(random() * 11)) {
      case 0:
        parts.push(`${"#".repeat(1 + Math.floor(random() * 4))} ${sentence()}`)
        break
      case 1:
        parts.push(Array.from({ length: 1 + Math.floor(random() * 3) }, (_, n) => `- ${sentence()} ${n}`).join("\n"))
        break
      case 2:
        parts.push(Array.from({ length: 1 + Math.floor(random() * 3) }, (_, n) => `${n + 1}. ${sentence()}`).join("\n"))
        break
      case 3:
        // 单元格里偶尔塞一个带 `|` 标签的交付物 token（#174：别被当成列分隔符）。
        parts.push(
          `| a | b |\n|---|:-:|\n| ${word()} | ${
            random() < 0.4 ? "[[artifact:image /x.png|我的图]]" : word()
          } |`
        )
        break
      case 9:
        // 引用块（#174）：偶尔带交付物、空引用行、嵌套引用、引用里的列表 / 表格 / 围栏。
        parts.push(
          Array.from({ length: 1 + Math.floor(random() * 4) }, (_, n) =>
            pick([
              `> ${n === 0 && random() < 0.4 ? "[[artifact:file /a.txt|名]]" : sentence()}`,
              ">",
              `> > ${sentence()}`,
              `> - ${sentence()}`,
              "> | a | b |\n> |---|---|\n> | [[artifact:image /q.png|图]] | y |",
              "> ```ts\n> code\n> ```",
            ])
          ).join("\n")
        )
        break
      case 4:
        parts.push("```" + pick(["", "ts", "mermaid"]) + `\n${sentence()}\n\n${sentence()}` + (random() < 0.8 ? "\n```" : ""))
        break
      case 5:
        parts.push(random() < 0.5 ? `$$\nx = ${word()}\n\ny\n$$` : `\\[\na+b\n\\]`)
        break
      case 6:
        parts.push("---")
        break
      case 7:
        parts.push(`${sentence()}\n${sentence()}`)
        break
      case 8:
        parts.push(`| 不是表格的竖线 ${word()}`)
        break
      default:
        parts.push(sentence())
    }
    parts.push(pick(["\n", "\n\n", "\n\n\n", "\n \n"]))
  }
  return parts.join("")
}

test("流式增量解析在每一帧都与整篇解析逐项一致", () => {
  for (let seed = 1; seed <= 300; seed++) {
    const random = rng(seed)
    const doc = sampleDocument(random)
    const parser = new StreamingMarkdownParser()
    let shown = 0
    while (shown < doc.length) {
      shown = Math.min(doc.length, shown + 1 + Math.floor(random() * (random() < 0.5 ? 3 : 40)))
      const prefix = doc.slice(0, shown)
      assert.deepEqual(parser.parse(prefix), computeMarkdownBlocks(prefix), `seed ${seed} @${shown}`)
    }
  }
})

test("稳定点之前的块对象引用复用", () => {
  const parser = new StreamingMarkdownParser()
  const first = parser.parse("# 标题\n\n第一段\n\n第二段正在写")
  const second = parser.parse("# 标题\n\n第一段\n\n第二段正在写，继续")
  assert.equal(second[0], first[0], "标题块应是同一个对象")
  assert.equal(second[1], first[1], "第一段应是同一个对象")
  assert.notEqual(second[2], first[2], "正在写的最后一段要重新解析")
})

test("非延长时整篇重来，结果仍与整篇解析一致", () => {
  const parser = new StreamingMarkdownParser()
  parser.parse("段落一\n\n段落二\n\n段落三")
  // 回退 / 替换（例如只推尾部窗口时，正文整体平移）。
  for (const next of ["段落一\n\n段", "完全不同的内容\n\n- 列表", "第一行\r\n\r\n第二行\r\n\r\n第三"]) {
    assert.deepEqual(parser.parse(next), computeMarkdownBlocks(next), JSON.stringify(next))
  }
  // 含 \r\n 之后继续延长，也不能拿错位的偏移去切。
  assert.deepEqual(
    parser.parse("第一行\r\n\r\n第二行\r\n\r\n第三行继续"),
    computeMarkdownBlocks("第一行\r\n\r\n第二行\r\n\r\n第三行继续")
  )
})

// ── #174：引用块 + 表格里的交付物 ──

/** 只取块的形状（kind + 嵌套），便于对整棵块树断言。 */
function shape(blocks: ReturnType<typeof computeMarkdownBlocks>): unknown[] {
  return blocks.map((block) =>
    block.kind === "blockquote" ? { quote: shape(block.blocks) } : block.kind
  )
}

test("引用内容按块递归解析：嵌套引用、列表、围栏、表格、标题都认", () => {
  const blocks = computeMarkdownBlocks(
    [
      "> ### 小标题",
      "> 第一段 [[artifact:image temp://x.png|图]]",
      ">",
      "> > 嵌套 [[artifact:file /n.txt|名]]",
      "> > - 嵌套里的列表",
      ">",
      "> - 项一",
      "> - [[artifact:video /v.mp4]]",
      "> ```ts",
      "> const a = 1",
      "> ```",
      "> | 名称 | 产物 |",
      "> | --- | --- |",
      "> | 图 | [[artifact:image /a.png|我的图]] |",
    ].join("\n")
  )
  assert.deepEqual(shape(blocks), [
    {
      quote: [
        "heading",
        "paragraph",
        { quote: ["paragraph", "list"] },
        "list",
        "code",
        "table",
      ],
    },
  ])
  const quote = blocks[0]!
  assert.ok(quote.kind === "blockquote")
  const [, paragraph, nested, list, code, table] = quote.blocks
  assert.ok(paragraph?.kind === "paragraph")
  assert.equal(paragraph.lines[0]!.text, "第一段 [[artifact:image temp://x.png|图]]")
  // 内层 start 是原文里的真实偏移：「第一段」在第二行的 "> " 之后。
  assert.equal(paragraph.start, "> ### 小标题\n> ".length)
  assert.ok(nested?.kind === "blockquote" && nested.blocks[0]?.kind === "paragraph")
  assert.equal(nested.blocks[0].lines[0]!.text, "嵌套 [[artifact:file /n.txt|名]]")
  assert.ok(list?.kind === "list")
  assert.equal(list.items[1]!.text, "[[artifact:video /v.mp4]]")
  assert.ok(code?.kind === "code" && code.closed)
  assert.equal(code.text, "const a = 1")
  assert.ok(table?.kind === "table")
  assert.deepEqual(table.rows[0], ["图", "[[artifact:image /a.png|我的图]]"])
})

test("只剩 > 的空引用行在引用里分段", () => {
  const [quote] = computeMarkdownBlocks("> 第一段\n>\n> 第二段")
  assert.ok(quote?.kind === "blockquote")
  assert.deepEqual(shape(quote.blocks), ["paragraph", "paragraph"])
})

test("blockquote 与前后段落正确断块（> 行不被吸进段落）", () => {
  const blocks = computeMarkdownBlocks("前面一段\n> 引用\n后面一段")
  assert.deepEqual(
    blocks.map((block) => block.kind),
    ["paragraph", "blockquote", "paragraph"]
  )
})

test("表格单元格保留标签含 | 的交付物 token（#174）", () => {
  const blocks = computeMarkdownBlocks(
    "| 名称 | 产物 |\n| --- | --- |\n| 图 | [[artifact:image /a.png|我的图]] |"
  )
  const table = blocks.find((block) => block.kind === "table")
  assert.ok(table && table.kind === "table")
  if (!table || table.kind !== "table") return
  assert.deepEqual(table.rows[0], ["图", "[[artifact:image /a.png|我的图]]"])
})

test("表格单元格保留 target 含 | 的链接（#174）", () => {
  const blocks = computeMarkdownBlocks(
    "| a | b |\n|---|---|\n| x | [看](temp://p?q=1|2) |"
  )
  const table = blocks.find((block) => block.kind === "table")
  assert.ok(table && table.kind === "table")
  if (!table || table.kind !== "table") return
  assert.deepEqual(table.rows[0], ["x", "[看](temp://p?q=1|2)"])
})

test("普通散文里的裸竖线仍照常断成单元格（保护不误伤）", () => {
  const blocks = computeMarkdownBlocks("| a | b |\n|---|---|\n| 左 | 右 |")
  const table = blocks.find((block) => block.kind === "table")
  assert.ok(table && table.kind === "table")
  if (!table || table.kind !== "table") return
  assert.deepEqual(table.rows[0], ["左", "右"])
})

test("缓存的条数与总字符数都有上限，超大单条不进缓存", () => {
  const big = "字".repeat(200_000)
  for (let i = 0; i < 40; i++) {
    getMarkdownBlocks(`${i}\n\n${big}`)
  }
  const stats = markdownBlockCacheStats()
  assert.ok(stats.chars <= 4_000_000, `缓存总字符 ${stats.chars} 超过上限`)
  assert.ok(stats.entries <= 512)
  const before = markdownBlockCacheStats()
  getMarkdownBlocks("巨".repeat(1_500_000))
  assert.deepEqual(markdownBlockCacheStats(), before, "超过总量四分之一的单条不该进缓存")
  // 命中缓存返回同一份结果。
  const once = getMarkdownBlocks("命中\n\n测试")
  assert.equal(getMarkdownBlocks("命中\n\n测试"), once)
})

test("200k 字的流式展开不再是平方级", () => {
  const paragraph = "这是一段很长的思考内容，模型在反复推敲同一个问题。".repeat(20)
  const doc = Array.from({ length: 400 }, () => paragraph).join("\n\n") // 约 20 万字
  const parser = new StreamingMarkdownParser()
  const started = performance.now()
  for (let shown = 2000; shown <= doc.length; shown += 2000) {
    parser.parse(doc.slice(0, shown))
  }
  const incremental = performance.now() - started
  assert.ok(incremental < 2000, `增量展开 100 帧用了 ${incremental.toFixed(0)}ms`)
})

// ── L57：Codex 计划模式的 <proposed_plan> ──

const PLAN_DOCS = [
  "<proposed_plan>\n# 示例计划\n\n## Summary\n- 目标：验证\n- 交付物：示例\n</proposed_plan>",
  "前言一句。\n\n<proposed_plan>\n\n# 隔了空行的标题\n\n正文\n\n</proposed_plan>\n\n后记",
  "<proposed_plan>\n先是一段话\n# 不是第一块的标题\n</proposed_plan>",
  "说明：`<proposed_plan>` 是标记。\n\n```\n<proposed_plan>\n```",
  "段落一行\n</proposed_plan>\n# 结束后的标题",
]

test("<proposed_plan> 标签行不显示，紧跟的标题带计划标记，行内与代码块里的照原样", () => {
  const [a, b, c, d, e] = PLAN_DOCS.map((doc) => computeMarkdownBlocks(doc))
  assert.deepEqual(
    a!.map((x) => [x.kind, x.kind === "heading" ? x.plan ?? false : null]),
    [["heading", true], ["heading", false], ["list", null]]
  )
  assert.equal(JSON.stringify(a).includes("proposed_plan"), false, "标签不进任何块")
  const heading = b!.find((x) => x.kind === "heading")
  assert.ok(heading && heading.kind === "heading" && heading.plan, "标签与标题之间隔空行也算紧跟")
  assert.equal(JSON.stringify(b).includes("proposed_plan"), false)
  assert.ok(c!.every((x) => x.kind !== "heading" || !x.plan), "第一块不是标题就不加标记")
  assert.ok(JSON.stringify(d).includes("`<proposed_plan>`"), "行内代码里提到的照原样")
  assert.ok(d!.some((x) => x.kind === "code" && x.text.includes("<proposed_plan>")), "代码块里的照原样")
  assert.deepEqual(
    e!.map((x) => x.kind),
    ["paragraph", "heading"],
    "段落遇到结束标签就断开，标签不并进段落"
  )
  assert.equal(JSON.stringify(e).includes("proposed_plan"), false)
})

test("<proposed_plan> 流式逐字展开时增量解析与整篇解析一致", () => {
  for (const doc of PLAN_DOCS) {
    const parser = new StreamingMarkdownParser()
    for (let shown = 1; shown <= doc.length; shown++) {
      const prefix = doc.slice(0, shown)
      assert.deepEqual(parser.parse(prefix), computeMarkdownBlocks(prefix), `${JSON.stringify(doc)} @${shown}`)
    }
  }
})
