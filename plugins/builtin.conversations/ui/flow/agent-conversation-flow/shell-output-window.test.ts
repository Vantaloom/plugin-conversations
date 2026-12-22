import assert from "node:assert/strict"
import test from "node:test"
import {
  mergeShellOutputPage,
  type ShellOutputPage,
} from "./shell-output-window"

const page = (
  start: number,
  end: number,
  total: number,
  output = `${start}-${end}\n`
): ShellOutputPage => ({
  source: "log",
  startOffset: start,
  endOffset: end,
  totalBytes: total,
  output,
})

test("incremental command output appends without duplicating previously read bytes", () => {
  const first = mergeShellOutputPage(null, page(0, 10, 10, "中文\n"), "latest")
  const next = mergeShellOutputPage(first, page(10, 20, 20, "next\n"), "append")
  assert.equal(next.output, "中文\nnext\n")
  const idle = mergeShellOutputPage(next, page(20, 20, 20, ""), "append")
  assert.equal(idle.output, next.output)
  assert.equal(idle.hasMore, false)
})

test("earlier pages retain reading order and trim newer pages at a bounded size", () => {
  let buffer = mergeShellOutputPage(
    null,
    page(320 * 1024, 384 * 1024, 384 * 1024),
    "latest"
  )
  for (let start = 256 * 1024; start >= 0; start -= 64 * 1024)
    buffer = mergeShellOutputPage(
      buffer,
      page(start, start + 64 * 1024, 384 * 1024),
      "prepend"
    )
  assert.equal(buffer.start, 0)
  assert.equal(buffer.end, 256 * 1024)
  assert.equal(buffer.hasEarlier, false)
  assert.equal(buffer.hasMore, true)
  assert.equal(buffer.pages.length, 4)
})

test("following a long log bounds memory and preserves complete page cursors", () => {
  let buffer = mergeShellOutputPage(
    null,
    page(0, 64 * 1024, 64 * 1024),
    "latest"
  )
  for (let start = 64 * 1024; start < 1024 * 1024; start += 64 * 1024)
    buffer = mergeShellOutputPage(
      buffer,
      page(start, start + 64 * 1024, start + 64 * 1024),
      "append"
    )
  assert.equal(buffer.end - buffer.start, 256 * 1024)
  assert.equal(buffer.pages.length, 4)
  assert.equal(buffer.hasEarlier, true)
  assert.equal(buffer.hasMore, false)
})

test("older runtimes replace their tail without claiming full-log paging", () => {
  const first = mergeShellOutputPage(
    null,
    { output: "old", truncated: true },
    "latest"
  )
  const next = mergeShellOutputPage(
    first,
    { output: "new", truncated: true },
    "append"
  )
  assert.equal(next.output, "new")
  assert.equal(next.pageable, false)
  assert.equal(next.hasEarlier, true)
})

test("a reset cursor drops the previous total instead of polling a phantom tail forever", () => {
  const old = mergeShellOutputPage(null, page(0, 1000, 1000), "latest")
  const current = mergeShellOutputPage(
    old,
    { ...page(0, 10, 10, "new"), reset: true },
    "append"
  )
  assert.equal(current.total, 10)
  assert.equal(current.hasMore, false)
  assert.equal(current.output, "new")
})

test("the command's own failure reason survives later pages that don't repeat it", () => {
  const failed = mergeShellOutputPage(null, { ...page(0, 0, 0, ""), diagnostic: "exit status 7" }, "latest")
  assert.equal(failed.output, "")
  assert.equal(failed.diagnostic, "exit status 7")
  assert.equal(mergeShellOutputPage(failed, page(0, 0, 0, ""), "append").diagnostic, "exit status 7")
})
