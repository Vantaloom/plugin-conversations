import assert from "node:assert/strict"
import { test } from "node:test"
import { shellOutputText, shellOutputAnchorOffset, stripAnsi } from "./ansi.ts"

test("command progress overwrites its current line and preserves CRLF", () => {
  assert.equal(shellOutputText("10%\r50%\r100%\nnext\r\nline"), "100%\nnext\nline")
  assert.equal(shellOutputText("\x1b[32m10%\r50%\x1b[0m\r100%\n"), "100%\n")
  assert.equal(shellOutputText("10%\r"), "10%")
  assert.equal(shellOutputText("10%\r\r"), "10%")
  assert.equal(shellOutputText("a\r\r\nb"), "a\nb")
  assert.equal(stripAnsi("one\rtwo"), "onetwo")
})

test("page boundaries share the terminal transform and retained-text anchor", () => {
  const pages = ["before\r", "\n10%\r", "50%\r100%\nend"]
  assert.equal(shellOutputText(pages.join("")), "before\n100%\nend")
  assert.equal(shellOutputAnchorOffset("before\n10%", "\r100%\nend"), "before\n".length)
  assert.equal(shellOutputAnchorOffset("before\n10%\r", "100%\nend"), "before\n".length)
  assert.equal(shellOutputAnchorOffset("before\r", "\nnext"), "before".length)
  assert.equal(shellOutputAnchorOffset("before\n", "next\n"), "before\n".length)
})
