import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { formatBytes, summarize, type UsageItem } from "./storage-model"

const item = (p: Partial<UsageItem>): UsageItem => ({
  conversationId: "",
  category: "x",
  logical: 0,
  allocated: 0,
  files: 0,
  orphan: false,
  path: "",
  ...p,
})

describe("storage-model", () => {
  it("adds up every provider's items per conversation, biggest first", () => {
    const s = summarize([
      item({ conversationId: "a", category: "conversation-data", logical: 100, files: 3 }),
      item({ conversationId: "a", category: "scratchpad", logical: 400, files: 2 }),
      item({ conversationId: "a", category: "agent-runtime", logical: 50, files: 1 }),
      item({ conversationId: "b", category: "conversation-data", logical: 1000, files: 1 }),
    ])
    assert.deepEqual(
      s.conversations.map((c) => [c.id, c.logical, c.files]),
      [
        ["b", 1000, 1],
        ["a", 550, 6],
      ]
    )
    assert.deepEqual(
      s.conversations[1]?.parts.map((p) => p.category),
      ["scratchpad", "conversation-data", "agent-runtime"]
    )
  })

  it("keeps shared data and orphans apart from the conversations", () => {
    const s = summarize([
      item({ category: "browser-profile", logical: 9000, files: 10 }),
      item({ category: "agent-binaries", logical: 3000, files: 2 }),
      item({ category: "agent-binaries", logical: 1000, files: 1 }),
      item({ conversationId: "gone", category: "scratchpad", logical: 70, orphan: true }),
      item({ conversationId: "gone", category: "agent-runtime", logical: 30, orphan: true }),
      item({ category: "agent-probe-leftover", logical: 5, orphan: true }),
    ])
    assert.equal(s.conversations.length, 0)
    assert.deepEqual(
      s.global.map((g) => [g.category, g.logical, g.files]),
      [
        ["browser-profile", 9000, 10],
        ["agent-binaries", 4000, 3],
      ]
    )
    assert.deepEqual(
      s.orphans.map((o) => [o.conversationId, o.logical]),
      [
        ["gone", 100],
        ["", 5],
      ]
    )
    assert.equal(s.orphanBytes, 105)
  })

  it("formats sizes", () => {
    assert.equal(formatBytes(0), "0 B")
    assert.equal(formatBytes(1536), "1.5 KB")
    assert.equal(formatBytes(220), "220 B")
    assert.equal(formatBytes(589 * 1024 * 1024), "589 MB")
  })
})
