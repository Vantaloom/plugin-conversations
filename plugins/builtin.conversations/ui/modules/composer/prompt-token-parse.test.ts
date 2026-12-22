// prompt token 分段器的回归。
//
// 这一组的核心是**无损往返**：所有 segment 的 text/raw 依序拼接必须逐字节等于原文。
// 用户消息「发送前后一个字不动」这条产品承诺就架在它上面——一旦某个 token 的正则
// 多吃或少吃了字符，用户打的字就会凭空少一截或多一截，而这在 UI 上表现为「我明明
// 写了的东西不见了」，极难往回追到正则上。

import assert from "node:assert/strict"
import { test } from "node:test"

import { parsePromptSegments, type PromptSegment } from "./prompt-token-parse"

/** 把分段还原成原文。 */
function rejoin(segments: PromptSegment[]): string {
  return segments.map((s) => (s.type === "text" ? s.text : s.raw)).join("")
}

/** 取出某一类 token 的显示名。 */
function names(segments: PromptSegment[], kind: string): string[] {
  return segments
    .filter((s): s is Extract<PromptSegment, { type: "token" }> => s.type === "token")
    .filter((s) => s.kind === kind)
    .map((s) => s.name)
}

const CASES: string[] = [
  "",
  "普通一句话，没有任何 token。",
  "/plan 把这件事做完",
  "/compact",
  "看看 /skill:review 这份技能",
  '读一下 @"D:\\我的 文件\\a.txt" 谢谢',
  "读 @src/main.go 和 @chat:abc123",
  "在[pic_1]的上方加一行字",
  "引用[quote_2]那段",
  // canvas：裸形态、引号形态、与其它 token 混排
  "/canvas:设计稿A 看看这个",
  '/canvas:"我的 设计 稿" 里的登录页怎么样',
  '前面有字 /canvas:主站改版 中间 @"C:\\a b.txt" 后面 /skill:review 结尾',
  "/canvas:A /canvas:B /canvas:C 三块一起看",
  // 边界：不该被当成 token 的
  "邮箱 a@b.com 不该成 chip",
  "斜杠在词中间 a/canvas:x 不该成 token",
  "只有前缀 /canvas 没有冒号",
  "/canvas: 冒号后面是空的",
  // command（#79）
  "/command:ui 做一个登录页",
  "/command:design",
  "只有前缀 /command 没有冒号",
  "词中间 a/command:ui 不该成 token",
  "/command:9abc 名字不能以数字开头",
  // model（#114）：头部专属的命名空间 token
  '/model:"Anthropic 官方:claude-opus-5-5"',
  "/model:route-1:gpt-5",
  '前面有字 /model:"a:b" 不在文首不成 token',
  "/model 旧形态 别名",
]

test("分段无损：拼回去必须逐字节等于原文", () => {
  for (const input of CASES) {
    const segments = parsePromptSegments(input)
    assert.equal(
      rejoin(segments),
      input,
      `往返失真：\n输入 ${JSON.stringify(input)}\n还原 ${JSON.stringify(rejoin(segments))}`
    )
  }
})

test("canvas token：裸形态与引号形态都解得出名字", () => {
  assert.deepEqual(names(parsePromptSegments("/canvas:设计稿A 看看"), "canvas"), [
    "设计稿A",
  ])
  assert.deepEqual(
    names(parsePromptSegments('/canvas:"我的 设计 稿" 里的登录页'), "canvas"),
    ["我的 设计 稿"]
  )
  assert.deepEqual(
    names(parsePromptSegments("/canvas:A /canvas:B /canvas:C"), "canvas"),
    ["A", "B", "C"]
  )
})

test("canvas 裸形态在句读处收住，不吞掉后半句", () => {
  // 这条是与后端注入正则（server/prompt_token_canvas.go）逐字同源的约束：
  // 中文用户写完 token 直接跟逗号是常态，吞掉后半句会让引用的画布名整个错掉，
  // 而且不会报错——只会静默引用一块不存在的画布。
  const cases: Array<[string, string]> = [
    ["/canvas:夜航音乐，帮我看看", "夜航音乐"],
    ["/canvas:夜航音乐。", "夜航音乐"],
    ["/canvas:A、B 两块", "A"],
    ["/canvas:A, 还有别的", "A"],
    ["/canvas:A; 再看", "A"],
    ["/canvas:登录页？", "登录页"],
  ]
  for (const [input, want] of cases) {
    const segments = parsePromptSegments(input)
    assert.deepEqual(names(segments, "canvas"), [want], input)
    assert.equal(rejoin(segments), input, `往返失真: ${input}`)
  }
})

test("canvas 引号形态可以包含句读与空格", () => {
  const input = '/canvas:"夜航音乐，第二版" 看看'
  assert.deepEqual(names(parsePromptSegments(input), "canvas"), ["夜航音乐，第二版"])
  assert.equal(rejoin(parsePromptSegments(input)), input)
})

test("canvas token 只在词边界成立", () => {
  // 斜杠贴在别的字后面不是命令——否则 URL 里的 /canvas: 会被吃掉。
  assert.deepEqual(names(parsePromptSegments("a/canvas:x"), "canvas"), [])
  assert.deepEqual(
    names(parsePromptSegments("https://x.com/canvas:y"), "canvas"),
    []
  )
})

test("canvas 前缀不完整时一个字都不吞", () => {
  for (const input of ["只有前缀 /canvas 没有冒号", "/canvas: 冒号后面是空的"]) {
    const segments = parsePromptSegments(input)
    assert.deepEqual(names(segments, "canvas"), [], `不该解出 canvas: ${input}`)
    assert.equal(rejoin(segments), input)
  }
})

test("canvas 与其它 token 混排时互不侵蚀", () => {
  const input = '/canvas:主站改版 中间 @"C:\\a b.txt" 后面 /skill:review'
  const segments = parsePromptSegments(input)
  assert.deepEqual(names(segments, "canvas"), ["主站改版"])
  assert.deepEqual(names(segments, "skill"), ["review"])
  // file 段的 name 是**显示名**（basename），整条路径在 raw 里。
  assert.deepEqual(names(segments, "file"), ["a b.txt"])
  assert.equal(rejoin(segments), input)
})

// ── 文法分隔符并进 token（#75） ─────────────────────────────────────────────

import {
  absorbTokenDelimiters,
  insertNeedsTrailingDelimiter,
  tokenSegmentMark,
} from "./prompt-token-parse"

function shape(segments: PromptSegment[]): string[] {
  return segments.map((s) => (s.type === "text" ? `t:${s.text}` : `k:${s.raw}`))
}

test("文法要的分隔空格并进 token，拼接仍逐字节等于原文", () => {
  for (const text of [
    ...CASES,
    "/skill:review 帮我看看",
    "看 @\"C:/a b/c.ts\" 的第三行",
    "看 @chat:conv-1-abc 那个会话",
    "[pic_1] [pic_2] 两张",
    "/compact",
    "/model gpt-5 再试",
    "a  /skill:x  b",
  ]) {
    assert.equal(rejoin(absorbTokenDelimiters(parsePromptSegments(text))), text, text)
  }
})

test("非自界定 token 吞后一个空格；需要前导边界的吞前一个空格；只吞一个", () => {
  assert.deepEqual(shape(absorbTokenDelimiters(parsePromptSegments("/skill:review 帮我"))), [
    "k:/skill:review ",
    "t:帮我",
  ])
  assert.deepEqual(
    shape(absorbTokenDelimiters(parsePromptSegments("看 @chat:conv-1 那个"))),
    ["t:看", "k: @chat:conv-1 ", "t:那个"]
  )
  assert.deepEqual(shape(absorbTokenDelimiters(parsePromptSegments("a  /skill:x  b"))), [
    "t:a ",
    "k: /skill:x ",
    "t: b",
  ])
})

test("自界定 token 后面的空格是用户的字，不并", () => {
  assert.deepEqual(shape(absorbTokenDelimiters(parsePromptSegments("[pic_1] 看"))), [
    "k:[pic_1]",
    "t: 看",
  ])
  // 引号路径：前面的边界要并，后面的空格不并。
  assert.deepEqual(
    shape(absorbTokenDelimiters(parsePromptSegments('看 @"C:/a b" 的'))),
    ['t:看', 'k: @"C:/a b"', "t: 的"]
  )
})

test("换行不并（它本身就是分隔，用户看得见）", () => {
  assert.deepEqual(shape(absorbTokenDelimiters(parsePromptSegments("/skill:x\n下一行"))), [
    "k:/skill:x",
    "t:\n下一行",
  ])
})

test("插入时补不补分隔空格：只给需要的 token 补", () => {
  assert.equal(insertNeedsTrailingDelimiter("/skill:review"), true)
  assert.equal(insertNeedsTrailingDelimiter("@chat:conv-1"), true)
  assert.equal(insertNeedsTrailingDelimiter("/compact"), true)
  assert.equal(insertNeedsTrailingDelimiter('@"C:/a b"'), false)
  assert.equal(insertNeedsTrailingDelimiter("[pic_1]"), false)
  assert.equal(insertNeedsTrailingDelimiter('/canvas:"夜航 音乐"'), false)
  assert.equal(insertNeedsTrailingDelimiter("/canvas:夜航"), true)
  // 不是单个 token 的插入照旧补。
  assert.equal(insertNeedsTrailingDelimiter("gpt-5"), true)
})

test("前缀符号：命令 / 、引用 @、附件与引文 #", () => {
  const mark = (text: string) => {
    const token = parsePromptSegments(text).find((s) => s.type === "token")
    return token && token.type === "token" ? tokenSegmentMark(token) : ""
  }
  assert.equal(mark("/skill:x"), "#")
  assert.equal(mark("/command:ui"), "#")
  assert.equal(mark('/canvas:"夜航"'), "@")
  assert.equal(mark("/compact"), "/")
  assert.equal(mark("@chat:a"), "@")
  assert.equal(mark('@"C:/x"'), "@")
  assert.equal(mark("[pic_1]"), "#")
  assert.equal(mark("[quote_2]"), "#")
})

// ── 命名空间 token（#79） ──────────────────────────────────────────────────

import { tokenSegmentNamespaceLabel } from "./prompt-token-parse"

test("/command:<名字> 是 command token；名字文法与发送拦截同源", () => {
  const segments = parsePromptSegments("/command:ui 做一个登录页")
  assert.deepEqual(names(segments, "command"), ["ui"])
  assert.equal(rejoin(segments), "/command:ui 做一个登录页")
  // 没有冒号、不在词边界、名字以数字开头：都不是 token。
  assert.deepEqual(names(parsePromptSegments("只有前缀 /command 没有冒号"), "command"), [])
  assert.deepEqual(names(parsePromptSegments("a/command:ui"), "command"), [])
  assert.deepEqual(names(parsePromptSegments("/command:9abc"), "command"), [])
  // 名字收在第一个非法字符前（中文不进命令名）。
  assert.deepEqual(names(parsePromptSegments("/command:ui做页面"), "command"), ["ui"])
})

test("command token 需要前后分隔（和技能一样），插入时补空格并进 token", () => {
  assert.equal(insertNeedsTrailingDelimiter("/command:ui"), true)
  assert.deepEqual(
    shape(absorbTokenDelimiters(parsePromptSegments("/command:ui 做页面"))),
    ["k:/command:ui ", "t:做页面"]
  )
})

test("命名空间 token 的类别：画布 / 技能 / 命令；其余不带", () => {
  assert.equal(tokenSegmentNamespaceLabel("canvas"), "画布:")
  assert.equal(tokenSegmentNamespaceLabel("skill"), "技能:")
  assert.equal(tokenSegmentNamespaceLabel("command"), "命令:")
  assert.equal(tokenSegmentNamespaceLabel("file"), "")
  assert.equal(tokenSegmentNamespaceLabel("attach"), "")
})

// ── /model token（#114） ───────────────────────────────────────────────────

test("/model:\"渠道:模型\" 是头部专属的 model token；显示 #模型:渠道:模型", () => {
  const segments = parsePromptSegments('/model:"Anthropic 官方:claude-opus-5-5"')
  assert.deepEqual(names(segments, "model"), ["Anthropic 官方:claude-opus-5-5"])
  const token = segments[0]
  assert.ok(token && token.type === "token")
  assert.equal(tokenSegmentMark(token), "#")
  assert.equal(tokenSegmentNamespaceLabel("model"), "模型:")
  // 裸形态兜底（名字本身带引号时退回原始 id）。
  assert.deepEqual(names(parsePromptSegments("/model:route-1:gpt-5"), "model"), ["route-1:gpt-5"])
})

test("model token 只认文首；旧的「/model 别名」与裸 /model 都只是正文", () => {
  assert.deepEqual(names(parsePromptSegments('前面有字 /model:"a:b"'), "model"), [])
  assert.deepEqual(names(parsePromptSegments(' /model:"a:b"'), "model"), [])
  // /model 不再是 slash-head：筛选途中的「/model 」是纯文本（与「/canvas 」一致）。
  assert.deepEqual(names(parsePromptSegments("/model 旧形态"), "slash-head"), [])
  assert.deepEqual(names(parsePromptSegments("/model"), "slash-head"), [])
  // /compact、/plan 照旧是 slash-head。
  assert.deepEqual(names(parsePromptSegments("/compact"), "slash-head"), ["compact"])
  assert.deepEqual(names(parsePromptSegments("/plan 做完"), "slash-head"), ["plan"])
  // 智能体自己报的命令也是 slash-head；命名空间形态与路径不是。
  assert.deepEqual(names(parsePromptSegments("/review 123"), "slash-head"), ["review"])
  assert.deepEqual(names(parsePromptSegments("/mcp:deploy prod"), "slash-head"), ["mcp:deploy"])
  assert.deepEqual(names(parsePromptSegments("/skill:x 做"), "slash-head"), [])
  assert.deepEqual(names(parsePromptSegments("/usr/bin 不是命令"), "slash-head"), [])
  assert.deepEqual(names(parsePromptSegments("看看 /review"), "slash-head"), [])
})

test("model token 引号形态自界定、裸形态要分隔", () => {
  assert.equal(insertNeedsTrailingDelimiter('/model:"a b:c"'), false)
  assert.equal(insertNeedsTrailingDelimiter("/model:a:c"), true)
  assert.deepEqual(
    shape(absorbTokenDelimiters(parsePromptSegments("/model:a:c 后面"))),
    ["k:/model:a:c ", "t:后面"]
  )
})

import { chatTokenRaw } from "./prompt-token-parse"

test("chatTokenRaw 引号形态自界定且无损保留会话标题与 id", () => {
  const raw = chatTokenRaw("c-88a1b2", 'Vantaloom "M13" 设计')
  assert.equal(raw, '@chat:"Vantaloom ”M13” 设计 · c-88a1b2"')
  const text = `请结合 ${raw} 一起分析`
  const segments = parsePromptSegments(text)
  assert.equal(rejoin(segments), text)
  assert.deepEqual(names(segments, "chat"), ["Vantaloom ”M13” 设计"])
  assert.equal(insertNeedsTrailingDelimiter(raw), false)
  assert.deepEqual(
    shape(absorbTokenDelimiters(parsePromptSegments(`${raw}紧跟中文`))),
    [`k:${raw}`, "t:紧跟中文"]
  )
})
