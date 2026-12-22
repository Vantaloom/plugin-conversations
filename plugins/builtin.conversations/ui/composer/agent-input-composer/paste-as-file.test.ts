// 粘贴大段文字时问一句「以文件形式粘贴？」（#282）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  LARGE_PASTE_CHARS,
  LARGE_PASTE_LINES,
  largePasteStats,
  pastedFileName,
} from "./paste-as-file"

test("普通长度的粘贴不问", () => {
  assert.equal(largePasteStats("一行"), null)
  const lines = Array.from({ length: LARGE_PASTE_LINES }, (_, i) => `line ${i}`)
  assert.equal(largePasteStats(lines.join("\n")), null)
  // 末尾换行不多算一行。
  assert.equal(largePasteStats(`${lines.join("\n")}\n`), null)
})

test("行数或字数任一超线就问，并报出行数与字数", () => {
  const lines = Array.from({ length: LARGE_PASTE_LINES + 1 }, () => "x")
  assert.deepEqual(largePasteStats(lines.join("\n")), {
    lines: LARGE_PASTE_LINES + 1,
    chars: lines.join("\n").length,
  })
  const wide = "y".repeat(LARGE_PASTE_CHARS + 1)
  assert.deepEqual(largePasteStats(wide), { lines: 1, chars: LARGE_PASTE_CHARS + 1 })
})

test("文件名带月日时分", () => {
  assert.equal(pastedFileName(new Date(2026, 9, 31, 9, 5)), "粘贴-1031-0905.txt")
})
