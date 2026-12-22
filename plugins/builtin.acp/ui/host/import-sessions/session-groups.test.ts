import assert from "node:assert/strict"
import { test } from "node:test"

import {
  appendPage,
  canSelectSessionRow,
  type ExternalSessionRow,
  folderName,
  formatSessionTime,
  formatSize,
  groupSelection,
  groupSessionsByFolder,
  parseCustomRoundsInput,
  resolveImportRange,
  sessionRowKey,
  toggleGroup,
} from "./session-groups"

function row(id: string, cwd: string, updatedAtMs: number, extra: Partial<ExternalSessionRow> = {}): ExternalSessionRow {
  return {
    sessionId: id,
    runtimeId: "claude-code",
    title: id,
    cwd,
    sourcePath: `/s/${id}.jsonl`,
    updatedAtMs,
    sizeBytes: 10,
    cwdMissing: false,
    ...extra,
  }
}

test("groups by folder, newest group and newest row first", () => {
  const groups = groupSessionsByFolder([
    row("a1", "/w/a", 10),
    row("b1", "D:\\w\\b\\", 30),
    row("a2", "/w/a/", 20),
    row("n1", "", 5),
    row("b2", "D:\\w\\b", 25, { cwdMissing: true }),
  ])
  assert.deepEqual(
    groups.map((g) => [g.name, g.rows.map((r) => r.sessionId)]),
    [
      ["b", ["b1", "b2"]],
      ["a", ["a2", "a1"]],
      ["", ["n1"]],
    ]
  )
  assert.equal(groups[0]!.cwdMissing, true)
  assert.equal(groups[1]!.cwdMissing, false)
})

test("appendPage keeps the first copy of a session", () => {
  const first = [row("a", "/w", 1), row("b", "/w", 2)]
  const merged = appendPage(first, [row("b", "/w", 9), row("c", "/w", 3)])
  assert.deepEqual(merged.map((r) => [r.sessionId, r.updatedAtMs]), [["a", 1], ["b", 2], ["c", 3]])
})

test("group selection skips imported sessions", () => {
  const [group] = groupSessionsByFolder([
    row("a", "/w", 3),
    row("b", "/w", 2, { importedConversationId: "c-1" }),
    row("c", "/w", 1),
  ])
  let selected = new Set<string>()
  assert.equal(groupSelection(group!, selected), "none")
  selected = toggleGroup(group!, selected)
  assert.equal(selected.size, 2)
  assert.equal(selected.has(sessionRowKey(row("b", "/w", 2))), false)
  assert.equal(groupSelection(group!, selected), "all")
  selected.delete(sessionRowKey(row("a", "/w", 3)))
  assert.equal(groupSelection(group!, selected), "some")
  selected = toggleGroup(group!, toggleGroup(group!, selected))
  assert.equal(selected.size, 0)
})

test("folder names and sizes", () => {
  assert.equal(folderName("C:\\Users\\me\\proj\\"), "proj")
  assert.equal(folderName("/home/me/proj"), "proj")
  assert.equal(formatSize(512), "512 B")
  assert.equal(formatSize(2048), "2 KB")
  assert.equal(formatSize(1536), "1.5 KB")
  assert.equal(formatSize(745 * 1024 * 1024), "745 MB")
  assert.equal(formatSize(3.25 * 1024 ** 3), "3.3 GB")
})

test("time shows the clock today and the date before", () => {
  const now = new Date(2026, 11, 16, 15, 0)
  const today = (t: string) => `today ${t}`
  assert.equal(formatSessionTime(new Date(2026, 11, 16, 9, 5).getTime(), now, today), "today 09:05")
  assert.equal(formatSessionTime(new Date(2026, 10, 2, 9, 5).getTime(), now, today), "2026-11-02")
  assert.equal(formatSessionTime(0, now, today), "")
})

test("L90: range parsing and partial import expand eligibility", () => {
  assert.equal(parseCustomRoundsInput("1"), 1)
  assert.equal(parseCustomRoundsInput(" 30 "), 30)
  assert.equal(parseCustomRoundsInput("0"), null)
  assert.equal(parseCustomRoundsInput("-5"), null)
  assert.equal(parseCustomRoundsInput("3.5"), null)
  assert.equal(parseCustomRoundsInput(""), null)
  assert.equal(parseCustomRoundsInput("abc"), null)

  assert.deepEqual(resolveImportRange("all", ""), { valid: true, lastNRounds: null })
  assert.deepEqual(resolveImportRange("30", ""), { valid: true, lastNRounds: 30 })
  assert.deepEqual(resolveImportRange("custom", "15"), { valid: true, lastNRounds: 15 })
  assert.deepEqual(resolveImportRange("custom", "0"), { valid: false, lastNRounds: null })

  const fresh = row("s1", "/w", 3)
  const full = row("s2", "/w", 2, { importedConversationId: "c-2", importedRounds: 20, totalSourceRounds: 20, partialImport: false })
  const partial = row("s3", "/w", 1, { importedConversationId: "c-3", importedRounds: 10, totalSourceRounds: 50, partialImport: true })

  assert.equal(canSelectSessionRow(fresh, 10), true)
  assert.equal(canSelectSessionRow(full, null), false)
  assert.equal(canSelectSessionRow(partial, 10), false)
  assert.equal(canSelectSessionRow(partial, 5), false)
  assert.equal(canSelectSessionRow(partial, 30), true)
  assert.equal(canSelectSessionRow(partial, null), true)
})
