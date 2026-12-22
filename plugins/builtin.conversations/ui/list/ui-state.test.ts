import assert from "node:assert/strict"
import test from "node:test"

import { CONVERSATIONS_VIEW_KEY, PROJECTS_VIEW_KEY, CONVERSATION_LIST_UI_STATE } from "./ui-state"

test("the conversation / project panel views migrate from localStorage once, as stored", async () => {
  const stored: Record<string, string> = {
    "vtl.v3.conversations.view": JSON.stringify({ sort: "created", filters: { agent: ["codex"] } }),
  }
  assert.deepEqual(await CONVERSATION_LIST_UI_STATE.legacy!.read((k) => stored[k] ?? null), {
    [CONVERSATIONS_VIEW_KEY]: { sort: "created", filters: { agent: ["codex"] } },
  })
  assert.deepEqual(CONVERSATION_LIST_UI_STATE.legacy!.keys, ["vtl.v3.conversations.view", "vtl.v3.projects.view"])
  assert.ok(!(PROJECTS_VIEW_KEY in (await CONVERSATION_LIST_UI_STATE.legacy!.read((k) => stored[k] ?? null))))
})
