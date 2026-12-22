// 围栏起始行解析器的回归。
//
// 这一组钉的是「内容不因为一个换行丢失而消失」：上游续写在拼接处把 "```text" 与
// 下一行黏成一行之后，老解析器把整个 "textfix:" 当语言丢掉，用户看到的灰框里第一行
// 凭空不见（整块黏成一行时更是只剩一个空灰框）。正常形态的行为必须逐字不变。

import assert from "node:assert/strict"
import { test } from "node:test"

import { parseFenceOpener } from "./markdown-fence"

test("正常围栏行：行为与老解析器逐字一致", () => {
  assert.deepEqual(parseFenceOpener("```ts"), {
    lang: "ts",
    gluedFirstLine: null,
    closedInline: false,
  })
  // 首词之后的属性照旧丢弃，绝不能被误当成黏连正文。
  assert.deepEqual(parseFenceOpener("```ts title=x"), {
    lang: "ts",
    gluedFirstLine: null,
    closedInline: false,
  })
  assert.deepEqual(parseFenceOpener("```"), {
    lang: "",
    gluedFirstLine: null,
    closedInline: false,
  })
  assert.deepEqual(parseFenceOpener("```mermaid"), {
    lang: "mermaid",
    gluedFirstLine: null,
    closedInline: false,
  })
  // 大小写归一（老解析器同样 toLowerCase）。
  assert.deepEqual(parseFenceOpener("```TSX"), {
    lang: "tsx",
    gluedFirstLine: null,
    closedInline: false,
  })
})

test("换行丢失：语言与首行正文黏在一起时，正文必须还原", () => {
  // 用户实际撞到的那一条。
  assert.deepEqual(
    parseFenceOpener("```textfix: 修复扣物品后按钮变量与物品快照不刷新"),
    {
      lang: "text",
      gluedFirstLine: "fix: 修复扣物品后按钮变量与物品快照不刷新",
      closedInline: false,
    }
  )
  // 最长前缀优先：取到 "tex" 会凭空多出一个 t。
  assert.equal(
    parseFenceOpener("```textfix: 修复")?.gluedFirstLine?.startsWith("fix:"),
    true
  )
})

test("整块黏成一行：闭合围栏就在这一行上", () => {
  assert.deepEqual(parseFenceOpener('```json{"a":1}```'), {
    lang: "json",
    gluedFirstLine: '{"a":1}',
    closedInline: true,
  })
  assert.deepEqual(parseFenceOpener("```text 内容```"), {
    lang: "text",
    gluedFirstLine: "内容",
    closedInline: true,
  })
})

test("认不出语言时整段当正文，一个字符也不丢", () => {
  assert.deepEqual(parseFenceOpener("```内容```"), {
    lang: "",
    gluedFirstLine: "内容",
    closedInline: true,
  })
  assert.deepEqual(parseFenceOpener("```干掉这一行"), {
    lang: "",
    gluedFirstLine: "干掉这一行",
    closedInline: false,
  })
})

test("非围栏行返回 null", () => {
  assert.equal(parseFenceOpener("普通一行文字"), null)
  assert.equal(parseFenceOpener("`` 只有两个反引号"), null)
  assert.equal(parseFenceOpener(""), null)
  assert.equal(parseFenceOpener("- 列表项里提到 ``` 三个反引号"), null)
})

test("整块黏成一行且正文为空：闭合围栏不被当成正文", () => {
  assert.deepEqual(parseFenceOpener("```text```"), {
    lang: "text",
    gluedFirstLine: "",
    closedInline: true,
  })
  assert.deepEqual(parseFenceOpener("```ts ```"), {
    lang: "ts",
    gluedFirstLine: "",
    closedInline: true,
  })
})
