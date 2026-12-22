import assert from "node:assert/strict"
import test from "node:test"

import { linkRendering, parseInlineMarkdown } from "./inline-tokens"
import { computeMarkdownBlocks, StreamingMarkdownParser } from "./markdown-blocks"
import { parseSessionLink, sessionLinkText } from "./session-links"

test("only the two exact shapes are session links", () => {
  assert.deepEqual(parseSessionLink("vantaloom://sessions/conv-19a2-3f4e5a"), {
    href: "vantaloom://sessions/conv-19a2-3f4e5a",
    conversationId: "conv-19a2-3f4e5a",
  })
  assert.deepEqual(parseSessionLink("vantaloom://sessions/c-88a1b2/rounds/ev-1734_a.b"), {
    href: "vantaloom://sessions/c-88a1b2/rounds/ev-1734_a.b",
    conversationId: "c-88a1b2",
    roundId: "ev-1734_a.b",
  })
  assert.equal(parseSessionLink("vantaloom://sessions/side:abc")?.conversationId, "side:abc")
  assert.deepEqual(parseSessionLink("vantaloom://machines/node-be2f01/sessions/conv-19a2-3f4e5a"), {
    href: "vantaloom://machines/node-be2f01/sessions/conv-19a2-3f4e5a",
    machineId: "node-be2f01",
    conversationId: "conv-19a2-3f4e5a",
  })
  assert.deepEqual(parseSessionLink("vantaloom://machines/node-be2f01/sessions/c-88a1b2/rounds/ev-1734_a.b"), {
    href: "vantaloom://machines/node-be2f01/sessions/c-88a1b2/rounds/ev-1734_a.b",
    machineId: "node-be2f01",
    conversationId: "c-88a1b2",
    roundId: "ev-1734_a.b",
  })
  for (const bad of [
    "vantaloom://machines//sessions/conv-a",
    "vantaloom://machines/-bad/sessions/conv-a",
    "vantaloom://machines/node-a/sessions/",
    "vantaloom://machines/node-a/sessions/conv-a/",
    "vantaloom://machines/node-a/sessions/conv-a/rounds/",
    "vantaloom://machines/node-a/threads/conv-a",
    "vantaloom://machines/node-a/sessions/conv-a?tab=1",
    "vantaloom://sessions/",
    "vantaloom://sessions/conv-a/",
    "vantaloom://sessions/conv-a/rounds/",
    "vantaloom://sessions/conv-a/rounds/r1/",
    "vantaloom://sessions/conv-a/rounds/r1/events/e1",
    "vantaloom://sessions/conv-a/round/r1",
    "vantaloom://sessions/conv-a/extra",
    "vantaloom://sessions/conv-a?tab=1",
    "vantaloom://sessions/conv-a#round",
    "vantaloom://sessions/conv%20a",
    "vantaloom://sessions/-conv",
    "vantaloom://sessions/conv a",
    "vantaloom://sessions/" + "a".repeat(201),
    "Vantaloom://sessions/conv-a",
    "vantaloom://Sessions/conv-a",
    "vantaloom://threads/conv-a",
    "codex://threads/conv-a",
    " vantaloom://sessions/conv-a",
    "https://vantaloom.dev/sessions/conv-a",
  ]) {
    assert.equal(parseSessionLink(bad), null, bad)
  }
})

test("a session link renders as a session token only when the host gives the means; otherwise it stays a link", () => {
  assert.equal(linkRendering("vantaloom://sessions/conv-a", true, true), "session")
  assert.equal(linkRendering("vantaloom://sessions/conv-a/rounds/r1", true, true), "session")
  assert.equal(linkRendering("vantaloom://sessions/conv-a", true, false), "anchor")
  assert.equal(linkRendering("vantaloom://sessions/conv-a?x=1", true, true), "anchor")
  // 会话 id 碰巧像图片名也还是会话 token。
  assert.equal(linkRendering("vantaloom://sessions/shot.png", true, true), "session")
})

test("the token shows the host's label; without one, what the author wrote, else the id", () => {
  const link = parseSessionLink("vantaloom://sessions/conv-a")!
  assert.equal(sessionLinkText("修登录页 · 第 3 轮", "旧标题", link), "修登录页 · 第 3 轮")
  assert.equal(sessionLinkText(null, " 旧标题 ", link), "旧标题")
  assert.equal(sessionLinkText(null, "", link), "conv-a")
})

test("streaming a reply with session links parses exactly like the whole text, at every prefix", () => {
  const text =
    "看这两个会话：[修登录页](vantaloom://sessions/conv-a) 和 [第二轮](vantaloom://sessions/conv-b/rounds/r-2)。\n\n" +
    "- 列表里也有 [一个](vantaloom://sessions/conv-c)\n- 坏的 [不算](vantaloom://sessions/conv-d?x=1)\n\n" +
    "> 引用里 [还有](vantaloom://sessions/conv-e)\n"
  const parser = new StreamingMarkdownParser()
  for (let i = 1; i <= text.length; i++) {
    const prefix = text.slice(0, i)
    assert.deepEqual(parser.parse(prefix), computeMarkdownBlocks(prefix), `prefix ${i}`)
  }
  const blocks = computeMarkdownBlocks(text)
  const first = blocks[0]
  assert.ok(first?.kind === "paragraph")
  const links = parseInlineMarkdown(first.lines[0]!.text, true).filter((t) => t.kind === "link")
  assert.deepEqual(
    links.map((t) => (t.kind === "link" ? [t.label, linkRendering(t.target, true, true)] : null)),
    [
      ["修登录页", "session"],
      ["第二轮", "session"],
    ]
  )
})
