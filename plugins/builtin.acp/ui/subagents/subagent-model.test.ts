import assert from "node:assert/strict"
import test from "node:test"

import type { ConversationRecord } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../../../builtin.conversations/ui/modules/conversation-flow/api"

import {
  runningSubagents,
  subagentAction,
  subagentContextTokens,
  subagentConversation,
  subagentDispatchInput,
  subagentIssue,
  subagentName,
} from "./subagent-model"

function call(id: string, tool: string, extra: Partial<AgentConversationFlowEvent> = {}): AgentConversationFlowEvent {
  return {
    id,
    kind: "subagent",
    title: `task ${id}`,
    status: "running",
    createdAt: 1000,
    toolMeta: { originToolName: tool },
    ...extra,
  } as AgentConversationFlowEvent
}

const record = (id: string, extra: Partial<ConversationRecord> = {}): ConversationRecord => ({ id, title: id, ...extra })

test("dispatch status follows the child even after a successful dispatch", () => {
  const dispatched = call("a", "invoke_subagent", { status: "done" })
  assert.equal(subagentIssue(dispatched, { subagentStatus: "failed" }), "failed")
  assert.equal(subagentIssue(dispatched, { subagentStatus: "stopped" }), "stopped")
  assert.equal(subagentIssue(dispatched, { subagentStatus: "finished" }), undefined)
  assert.equal(subagentIssue(dispatched), undefined)
  assert.equal(subagentIssue(call("b", "Agent", { status: "failed" })), "failed")
})

test("subagentAction tells a dispatch from the other orchestration calls", () => {
  assert.equal(subagentAction(call("a", "Agent")), "dispatch")
  assert.equal(subagentAction(call("b", "spawn_subagent")), "dispatch")
  assert.equal(subagentAction(call("c", "spawnAgent")), "dispatch")
  assert.equal(subagentAction(call("d", "sendInput")), "message")
  assert.equal(subagentAction(call("e", "wait")), "wait")
  assert.equal(subagentAction(call("f", "closeAgent")), "stop")
  assert.equal(subagentAction(call("g", "mcp__x__resume_agent")), "resume")
  assert.equal(subagentAction(call("h", "ListAgents")), "list")
  assert.equal(subagentAction(call("i", "define_subagent")), "manage")
})

test("L81: the action the backend decided wins; orchestration is not a dispatch", () => {
  const kill = call("k", "manage_subagents", { subagents: [{ id: "x", title: "x", action: "stop" }] })
  assert.equal(subagentAction(kill), "stop")
  const list = call("l", "manage_subagents", { subagents: [{ id: "x", title: "x", action: "list" }] })
  assert.equal(subagentAction(list), "list")
  assert.equal(subagentAction(call("w", "Workflow")), "orchestrate")
  assert.equal(subagentAction(call("s", "swarm")), "orchestrate")
  assert.equal(subagentAction(call("m", "sendMessage")), "message")
  assert.equal(subagentAction(call("st", "stop_agent")), "stop")
  // An orchestration call is not counted among the running dispatches.
  assert.deepEqual(runningSubagents([call("s2", "swarm")], [], "p"), [])
})

test("subagentName and the dispatch input prefer the description and the full raw prompt", () => {
  const event = call("a", "Agent", {
    title: "Explore the repo",
    subagents: [{ id: "a", title: "Explore the repo", detail: "List the Go…" }],
    diagnostics: { rawInput: JSON.stringify({ description: "Explore the repo", prompt: "List the Go modules and their owners." }) },
  })
  assert.equal(subagentName(event), "Explore the repo")
  assert.deepEqual(subagentDispatchInput(event), {
    description: "Explore the repo",
    prompt: "List the Go modules and their owners.",
  })
  // Without a raw input: what assimilation kept.
  const bare = call("b", "Agent", { subagents: [{ id: "b", title: "T", detail: "short prompt" }] })
  assert.deepEqual(subagentDispatchInput(bare), { description: "T", prompt: "short prompt" })
})

test("runningSubagents lists running dispatches plus live (running / waiting) background children, newest first", () => {
  const events = [
    call("old", "Agent", { status: "done", createdAt: 500 }),
    call("e1", "Agent", { createdAt: 1000 }),
    call("msg", "sendInput", { createdAt: 1100 }),
    call("e2", "spawn_subagent", { createdAt: 1200 }),
    call("e3", "Agent", { status: "done", createdAt: 1300 }),
  ]
  const records = [
    record("child-e2", { parentConversationId: "p", parentEventId: "e2", subagentStatus: "waiting" }),
    record("child-bg", { parentConversationId: "p", parentEventId: "e3", subagentStatus: "running", createdAt: 1350 }),
    record("child-done", { parentConversationId: "p", parentEventId: "old", subagentStatus: "finished" }),
    record("child-failed", { parentConversationId: "p", parentEventId: "x", subagentStatus: "failed", createdAt: 1400 }),
    record("other", { parentConversationId: "q", subagentStatus: "running" }),
  ]
  const list = runningSubagents(events, records, "p")
  assert.deepEqual(
    list.map((s) => [s.key, s.conversation?.id ?? null, s.status]),
    [
      ["child-bg", "child-bg", "running"],
      ["e2", "child-e2", "waiting"],
      ["e1", null, "running"],
    ]
  )
})

test("subagentConversation finds the child of a dispatch row", () => {
  const records = [record("c1", { parentConversationId: "p", parentEventId: "e1" }), record("c2", { parentConversationId: "x", parentEventId: "e1" })]
  assert.equal(subagentConversation(records, "p", "e1")?.id, "c1")
  assert.equal(subagentConversation(records, "p", "e2"), undefined)
})

test("a sub-agent's own actions read as its own verbs, without a name", () => {
  const finish = call("f", "finish_subagent", { diagnostics: { rawInput: JSON.stringify({ result: "done" }) } } as Partial<AgentConversationFlowEvent>)
  const toParent = call("m", "send_message", { diagnostics: { rawInput: JSON.stringify({ to: "parent", message: "hi" }) } } as Partial<AgentConversationFlowEvent>)
  const toChild = call("c", "send_message", { diagnostics: { rawInput: JSON.stringify({ to: "查日志", message: "hi" }) } } as Partial<AgentConversationFlowEvent>)
  assert.equal(subagentAction(finish), "finish")
  assert.equal(subagentName(finish), "")
  assert.equal(subagentAction(toParent), "messageParent")
  assert.equal(subagentAction(toChild), "message")
})

test("上下文用量只写子代理报过的：没报过就不写，窗口没报过只写用量", () => {
  assert.equal(subagentContextTokens(undefined), "")
  assert.equal(subagentContextTokens(record("a")), "")
  assert.equal(subagentContextTokens(record("b", { contextWindowTokens: 272000 })), "")
  assert.equal(subagentContextTokens(record("c", { contextUsedTokens: 950 })), "950")
  assert.equal(subagentContextTokens(record("d", { contextUsedTokens: 950, contextWindowTokens: 800 })), "950 / 800")
})
