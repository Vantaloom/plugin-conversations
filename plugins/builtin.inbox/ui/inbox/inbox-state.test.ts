import assert from "node:assert/strict"
import test from "node:test"

import { createUiStateHandleForTests } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import { InboxState } from "./inbox-state"
import { INBOX_MUTED_KEY, INBOX_READ_KEY, INBOX_UI_STATE } from "./ui-state"

test("inbox read / muted read and write through the UI-state handle", async () => {
  const handle = createUiStateHandleForTests("builtin.inbox", { [INBOX_READ_KEY]: ["a"], [INBOX_MUTED_KEY]: [] })
  const state = new InboxState(handle)
  let notified = 0
  state.subscribe(() => notified++)
  assert.deepEqual([...state.snapshot().read], ["a"])

  state.markRead(["a"]) // already read: nothing to write
  assert.equal(handle.writes.length, 0)
  state.markRead(["b"])
  await Promise.resolve()
  assert.deepEqual(handle.writes.at(-1), { key: INBOX_READ_KEY, value: ["a", "b"] })
  assert.deepEqual([...state.snapshot().read], ["a", "b"])

  state.toggleMuted("conv-1")
  await Promise.resolve()
  assert.deepEqual([...state.snapshot().muted], ["conv-1"])

  state.pruneMuted(new Set(["conv-1"])) // still exists: nothing to write
  const writes = handle.writes.length
  state.pruneRead(new Set(["a", "b"]))
  assert.equal(handle.writes.length, writes)
  state.pruneRead(new Set(["b"]))
  await Promise.resolve()
  assert.deepEqual([...state.snapshot().read], ["b"])

  // Another window marked something read: pushed in, the snapshot follows.
  const before = notified
  handle.set(INBOX_READ_KEY, ["b", "c"])
  assert.ok(notified > before)
  assert.deepEqual([...state.snapshot().read], ["b", "c"])
  state.dispose()
})

test("the inbox migrates its old localStorage lists once", async () => {
  const stored: Record<string, string> = { "vtl.inbox.read": JSON.stringify(["x", 1, "y"]), "vtl.inbox.muted": "oops" }
  assert.deepEqual(await INBOX_UI_STATE.legacy!.read((k) => stored[k] ?? null), { [INBOX_READ_KEY]: ["x", "y"] })
  assert.deepEqual(INBOX_UI_STATE.legacy!.keys, ["vtl.inbox.read", "vtl.inbox.muted"])
})
