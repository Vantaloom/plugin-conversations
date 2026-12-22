import assert from "node:assert/strict"
import test from "node:test"

import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"
import {
  buildDisplayEvents,
  buildRoundGroups,
  mergeConsecutiveReadEvents,
} from "./helpers"
import type { AgentConversationFlowEvent } from "./types"

registerMessages(NS, MESSAGES, "builtin.conversations")

test("mergeConsecutiveReadEvents coalesces adjacent file-read events onto the first entry", () => {
  const events: AgentConversationFlowEvent[] = [
    {
      id: "r1",
      kind: "read",
      title: "a.ts",
      status: "done",
      durationMs: 12,
      files: [{ id: "f-1", name: "a.ts", path: "src/a.ts" }],
    },
    {
      id: "r2",
      kind: "read",
      title: "b.ts",
      status: "done",
      durationMs: 18,
      files: [{ id: "f-1", name: "b.ts", path: "src/b.ts" }],
    },
    {
      id: "r3",
      kind: "read",
      title: "c.ts",
      status: "running",
      startedAtMs: 1000,
    },
  ]

  const merged = mergeConsecutiveReadEvents(events)
  assert.equal(merged.length, 1)
  assert.equal(merged[0]!.id, "r1")
  assert.equal(merged[0]!.status, "running")
  assert.equal(merged[0]!.files?.length, 3)
  assert.deepEqual(
    merged[0]!.files?.map((f) => f.name),
    ["a.ts", "b.ts", "c.ts"]
  )
  // Unique React keys across merged files
  const ids = new Set(merged[0]!.files?.map((f) => f.id))
  assert.equal(ids.size, 3)
})

test("mergeConsecutiveReadEvents does not merge non-adjacent reads separated by thoughts/tools or explore rows", () => {
  const events: AgentConversationFlowEvent[] = [
    {
      id: "r1",
      kind: "read",
      title: "a.ts",
      status: "done",
      files: [{ id: "f-1", name: "a.ts", path: "src/a.ts" }],
    },
    {
      id: "th1",
      kind: "thought",
      title: "思考",
      detail: "Checking directory structure",
      status: "done",
    },
    {
      id: "exp1",
      kind: "read",
      actionLabel: "探索",
      title: "src/",
      status: "done",
      files: [{ id: "f-1", name: "src", path: "src/" }],
    },
    {
      id: "r2",
      kind: "read",
      title: "b.ts",
      status: "done",
      files: [{ id: "f-1", name: "b.ts", path: "src/b.ts" }],
    },
    {
      id: "r3",
      kind: "read",
      title: "d.ts",
      status: "done",
      files: [{ id: "f-1", name: "d.ts", path: "src/d.ts" }],
    },
  ]

  const merged = mergeConsecutiveReadEvents(events)
  assert.equal(merged.length, 4)
  assert.equal(merged[0]!.id, "r1")
  assert.equal(merged[1]!.id, "th1")
  assert.equal(merged[2]!.id, "exp1")
  assert.equal(merged[3]!.id, "r2")
  assert.deepEqual(
    merged[3]!.files?.map((f) => f.name),
    ["b.ts", "d.ts"]
  )
})

test("buildRoundGroups and buildDisplayEvents coalesce consecutive reads inside round groups", () => {
  const events: AgentConversationFlowEvent[] = [
    { id: "u1", kind: "user", title: "Inspect files", createdAt: 100 },
    {
      id: "r1",
      kind: "read",
      title: "one.go",
      status: "done",
      files: [{ id: "f-1", name: "one.go", path: "one.go" }],
    },
    {
      id: "r2",
      kind: "read",
      title: "two.go",
      status: "done",
      files: [{ id: "f-1", name: "two.go", path: "two.go" }],
    },
    { id: "a1", kind: "assistant", title: "All clear.", createdAt: 500 },
  ]
  const grouped = buildRoundGroups(events, new Set(["a1"]))
  const display = buildDisplayEvents(grouped)
  const rg = display.find((e) => e.kind === "roundgroup")
  assert.ok(rg)
  assert.equal(rg!.groupedEvents?.length, 1)
  assert.deepEqual(
    rg!.groupedEvents![0]!.files?.map((f) => f.name),
    ["one.go", "two.go"]
  )
})

test("buildDisplayEvents lays out thoughts and commands flat without toolgroup wrappers", () => {
  const events: AgentConversationFlowEvent[] = [
    { id: "a0", kind: "assistant", title: "Step 1" },
    { id: "th1", kind: "thought", title: "思考", detail: "plan", status: "done" },
    { id: "c1", kind: "tool", title: "go version", status: "done" },
    { id: "c2", kind: "tool", title: "pwd", status: "done" },
    { id: "a1", kind: "assistant", title: "Step 2" },
  ]
  const display = buildDisplayEvents(events)
  assert.deepEqual(
    display.map((e) => e.id),
    ["a0", "th1", "c1", "c2", "a1"]
  )
})
