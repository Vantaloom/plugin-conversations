// 交互视图（#260）的解析与沙箱文档。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  buildInteractiveDocument,
  clampInteractiveHeight,
  interactiveRenderable,
  isInteractiveSource,
  parseInteractiveSource,
  readInteractiveMessage,
} from "./interactive-view-model"

const full = `@interactive
@title 房贷月供计算器
@height 420
@placeholder 正在搭计算器…
@css
.row{display:flex}
@html
<div class="row"><input id="p" value="100"></div>
@js
document.getElementById("p").addEventListener("input", () => {})
@end`

test("判定：只看开头的 @interactive", () => {
  assert.equal(isInteractiveSource(full), true)
  assert.equal(isInteractiveSource("  \n@interactive\n"), true)
  assert.equal(isInteractiveSource("[card tt:磁盘]"), false)
  assert.equal(isInteractiveSource(""), false)
})

test("完整产出按分节解析", () => {
  const view = parseInteractiveSource(full)
  assert.equal(view.title, "房贷月供计算器")
  assert.equal(view.height, 420)
  assert.equal(view.placeholder, "正在搭计算器…")
  assert.equal(view.css, ".row{display:flex}")
  assert.match(view.html, /<input id="p"/)
  assert.match(view.js, /addEventListener/)
  assert.equal(view.ended, true)
  assert.equal(interactiveRenderable(view), true)
})

test("流式中途 / 被截断：不抛错，ended=false，已到的部分照样在", () => {
  const view = parseInteractiveSource(full.slice(0, full.indexOf("@js")))
  assert.equal(view.ended, false)
  assert.match(view.html, /input/)
  assert.equal(view.js, "")
})

test("容错：围栏剥掉、缺分节按空、未知指令当正文、高度夹在上下限", () => {
  const view = parseInteractiveSource("```\n@interactive\n@height 99999\n@html\n<p>@foo 不是指令</p>\n```")
  assert.equal(view.height, clampInteractiveHeight(99999))
  assert.equal(view.css, "")
  assert.match(view.html, /@foo/)
  assert.equal(parseInteractiveSource("@interactive\n@title x").html, "")
  assert.equal(interactiveRenderable(parseInteractiveSource("@interactive\n@title x")), false)
})

test("沙箱文档：CSP 不放行 http（够不着本机运行时）、脚本里的 </script> 被转义、错误被接住", () => {
  const doc = buildInteractiveDocument(
    parseInteractiveSource('@interactive\n@html\n<p>hi</p>\n@js\nconst s = "</script><script>alert(1)";\n@end'),
    { dark: true, vars: { "--vt-fg": "#fff", "--evil": "red;}</style>" }, fontFamily: "sans-serif" },
    "ch-1"
  )
  const csp = /Content-Security-Policy" content="([^"]+)"/.exec(doc)?.[1] ?? ""
  assert.ok(csp.includes("connect-src https: wss:"))
  assert.ok(!/\bhttp:/.test(csp), "CSP 里不能出现 http:")
  assert.ok(!doc.includes('"</script><script>alert(1)"'), "用户脚本里的 </script> 必须被转义")
  assert.ok(doc.includes("--vt-fg:#fff;"))
  assert.ok(!doc.includes("--evil"), "带危险字符的主题变量值必须被丢掉")
  assert.ok(doc.includes("window.__vtReport"), "用户脚本外面要有 try/catch 报错兜底")
  assert.ok(doc.includes("color-scheme:dark"))
})

test("宿主只认对频道、形状对的消息", () => {
  assert.deepEqual(readInteractiveMessage({ channel: "c", type: "height", value: 300 }, "c"), { type: "height", value: 300 })
  assert.equal(readInteractiveMessage({ channel: "other", type: "height", value: 300 }, "c"), null)
  assert.equal(readInteractiveMessage({ channel: "c", type: "open", url: "http://127.0.0.1:8780/v1" }, "c"), null)
  assert.deepEqual(readInteractiveMessage({ channel: "c", type: "open", url: "https://example.com" }, "c"), { type: "open", url: "https://example.com" })
  assert.equal(readInteractiveMessage({ channel: "c", type: "ask", text: "   " }, "c"), null)
  assert.equal(readInteractiveMessage({ channel: "c", type: "eval", code: "x" }, "c"), null)
  assert.equal(readInteractiveMessage("nope", "c"), null)
})
