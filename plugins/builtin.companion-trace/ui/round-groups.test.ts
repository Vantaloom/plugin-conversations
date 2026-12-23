import assert from "node:assert/strict"
import test from "node:test"

import type { AgentConversationFlowEvent } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { flattenRoundGroups, newestFoldedRound } from "./round-groups"

// A finished round folds its calls into a 「工作了」 group and keeps its pinned events (the error row, the final reply)
// outside it as well; once the group is expanded for the trace, the same event is in both places. One row per event:
// two rows with one id share a React key (the two 「上游响应超时」 rows seen in L75 phase 1).
test("an event pinned outside its round's group comes once, at its place in the round", () => {
  const error = { id: "err-u-1-42", kind: "error", title: "上游响应超时" } as AgentConversationFlowEvent
  const reply = { id: "rp-1", kind: "assistant", title: "done" } as AgentConversationFlowEvent
  const events = [
    { id: "u-1", kind: "user", title: "go" },
    {
      id: "roundgroup-u-1",
      kind: "roundgroup",
      title: "",
      groupedEvents: [{ id: "tc-1", kind: "tool", title: "git status" }, error, reply],
    },
    error,
    reply,
    { id: "u-2", kind: "user", title: "next" },
  ] as AgentConversationFlowEvent[]
  assert.deepEqual(
    flattenRoundGroups(events).map((e) => e.id),
    ["u-1", "tc-1", "err-u-1-42", "rp-1", "u-2"]
  )
})

test("a round whose group is not loaded yet keeps its pinned events", () => {
  const events = [
    { id: "u-1", kind: "user", title: "go" },
    { id: "roundgroup-u-1", kind: "roundgroup", title: "" },
    { id: "err-u-1-42", kind: "error", title: "上游响应超时" },
  ] as AgentConversationFlowEvent[]
  assert.deepEqual(flattenRoundGroups(events).map((e) => e.id), ["u-1", "err-u-1-42"])
})

test("the newest folded round is asked for once the conversation arrives, and again when another round folds", () => {
  const folded = (id: string) => ({ id: `roundgroup-${id}`, kind: "roundgroup", title: "", lazyRoundId: id }) as AgentConversationFlowEvent
  const live = { id: "tc-3", kind: "tool", title: "git status" } as AgentConversationFlowEvent
  assert.equal(newestFoldedRound([]), undefined)
  assert.equal(newestFoldedRound([folded("u-1"), folded("u-2"), live]), "u-2")
  assert.equal(newestFoldedRound([folded("u-1"), folded("u-2"), folded("u-3")]), "u-3")
})
