// 用户气泡收起态只画开头一段（#283）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  USER_BUBBLE_PREVIEW_CHARS,
  USER_BUBBLE_PREVIEW_LINES,
  userBubblePreview,
} from "./user-bubble-preview"

test("短消息原样画，不算截断", () => {
  assert.deepEqual(userBubblePreview("你好\n第二行"), { text: "你好\n第二行", truncated: false })
  const exact = Array.from({ length: USER_BUBBLE_PREVIEW_LINES }, (_, i) => `l${i}`).join("\n")
  assert.deepEqual(userBubblePreview(exact), { text: exact, truncated: false })
})

test("几千行的粘贴只画开头若干行，切在行尾", () => {
  const lines = Array.from({ length: 5000 }, (_, i) => `[INFO] line ${i} [file_1]`)
  const preview = userBubblePreview(lines.join("\n"))
  assert.equal(preview.truncated, true)
  assert.deepEqual(preview.text.split("\n"), lines.slice(0, USER_BUBBLE_PREVIEW_LINES))
})

test("没有换行的整段按字截；有换行时退到字数线之前的行尾", () => {
  const oneLine = "x".repeat(USER_BUBBLE_PREVIEW_CHARS * 10)
  assert.deepEqual(userBubblePreview(oneLine), {
    text: "x".repeat(USER_BUBBLE_PREVIEW_CHARS),
    truncated: true,
  })
  const wide = ["a".repeat(2000), "b".repeat(2000), "c"].join("\n")
  assert.deepEqual(userBubblePreview(wide), { text: "a".repeat(2000), truncated: true })
})
