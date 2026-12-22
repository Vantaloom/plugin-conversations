import assert from "node:assert/strict"
import test from "node:test"

import { artifactIdOf, type InlineToken, linkRendering, parseInlineMarkdown } from "./inline-tokens"

const kinds = (text: string, deliverable = false) => parseInlineMarkdown(text, deliverable).map((token) => token.kind)

test("纯文字是一段；转义的字符单独起一段，和后面紧挨着的字并在一起", () => {
  assert.deepEqual(parseInlineMarkdown("hello 世界", false), [{ kind: "text", text: "hello 世界", start: 0 }])
  assert.deepEqual(parseInlineMarkdown("a\\*b", false), [
    { kind: "text", text: "a", start: 0 },
    { kind: "text", text: "*b", start: 2 },
  ])
})

test("粗体 / 斜体 / 粗斜体 / 删除线嵌套；子 token 记的是在整段原文里的位置", () => {
  const tokens = parseInlineMarkdown("x **粗 *斜* 字** y", false)
  assert.deepEqual(tokens.map((t) => t.kind), ["text", "strong", "text"])
  const strong = tokens[1] as Extract<InlineToken, { kind: "strong" | "em" | "del" | "strong-em" }>
  assert.deepEqual(strong.children.map((t: InlineToken) => t.kind), ["text", "em", "text"])
  assert.equal(strong.children[0]!.start, 4)
  assert.deepEqual(kinds("***都有***"), ["strong-em"])
  assert.deepEqual(kinds("~~删~~"), ["del"])
  // 词中间的下划线不是斜体（snake_case）。
  assert.deepEqual(kinds("user_id_value"), ["text"])
})

test("行内代码里一切照原样；双反引号去掉两头的垫空格；跨机地址只留路径", () => {
  const [code] = parseInlineMarkdown("`**不是粗体**`", false)
  assert.deepEqual(code, { kind: "code", content: "**不是粗体**", start: 1 })
  const [ticks] = parseInlineMarkdown("`` a`b ``", false)
  assert.equal(ticks?.kind === "code" && ticks.content, "a`b")
  const [machine] = parseInlineMarkdown(`\`machine://${"a".repeat(32)}/src/x.ts\``, false)
  assert.equal(machine?.kind === "code" && machine.machinePath, "src/x.ts")
})

test("链接、图片、自动链接、行内公式", () => {
  assert.deepEqual(kinds("看 [文档](https://a.com) 和 ![图](b.png) 以及 <https://c.com> 还有 $x^2$"), [
    "text", "link", "text", "image", "text", "autolink", "text", "math",
  ])
  assert.equal(linkRendering("https://a.com", true), "anchor")
  assert.equal(linkRendering("src/a.ts", true), "file")
  assert.equal(linkRendering("#section", true), "anchor")
  assert.equal(linkRendering("src/a.ts", false), "anchor")
  assert.equal(linkRendering("shot.png", false), "image")
})

test("文件引用（L68）：正文里的路径拆成 file token，反引号里整段是路径的带 fileRef；没有交付物上下文不认", () => {
  const tokens = parseInlineMarkdown("改了 src/a.ts:12 和 `D:\\work\\b.md` 两处", true)
  assert.deepEqual(
    tokens.map((token) => token.kind),
    ["text", "file", "text", "code", "text"]
  )
  const file = tokens[1]
  assert.ok(file?.kind === "file")
  assert.equal(file.text, "src/a.ts:12")
  assert.deepEqual(file.ref, { path: "src/a.ts", line: 12 })
  assert.equal(file.start, 3)
  const code = tokens[3]
  assert.ok(code?.kind === "code")
  assert.deepEqual(code.fileRef, { path: "D:\\work\\b.md" })
  // 粗体里面的路径也认（位置照原文）。
  const [strong] = parseInlineMarkdown("**看 a/b.go**", true)
  assert.ok(strong?.kind === "strong")
  assert.deepEqual(strong.children.map((token) => [token.kind, token.start]), [["text", 2], ["file", 4]])
  assert.deepEqual(kinds("改了 src/a.ts", false), ["text"])
  const [plain] = parseInlineMarkdown("`npm run build`", true)
  assert.ok(plain?.kind === "code" && plain.fileRef === undefined)
})

test("产物标记的地址 artifact://<id>", () => {
  assert.equal(artifactIdOf("artifact://art_1"), "art_1")
  assert.equal(artifactIdOf("artifact://"), undefined)
  assert.equal(artifactIdOf("D:/a.png"), undefined)
  const [token] = parseInlineMarkdown("[[artifact:image artifact://art_9|chart.png]]", true)
  assert.ok(token?.kind === "artifact")
  assert.equal(token.target, "artifact://art_9")
  assert.equal(token.label, "chart.png")
})

test("交付物 token 只在有交付物上下文时认", () => {
  assert.deepEqual(kinds("[[artifact:file report.pdf|报告]]", true), ["artifact"])
  assert.notDeepEqual(kinds("[[artifact:file report.pdf|报告]]", false), ["artifact"])
  const [token] = parseInlineMarkdown("[[artifact:视频 a.gif]]", true)
  // 按扩展名纠正：.gif 标成视频的当图片。
  assert.equal(token?.kind === "artifact" && token.type, "image")
})

test("没闭合的粗体吃到结尾；落单的特殊字符当字", () => {
  assert.deepEqual(kinds("**没闭合"), ["strong"])
  assert.deepEqual(parseInlineMarkdown("a [b c", false), [{ kind: "text", text: "a [b c", start: 0 }])
})
