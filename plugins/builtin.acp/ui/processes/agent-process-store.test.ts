import assert from "node:assert/strict"
import { describe, it } from "node:test"

import type { AgentTask } from "./agent-task-client"
import { AgentProcessStore, entryCount, orderTasks } from "./agent-process-store"

const task = (taskId: string, running: boolean, startedAtUnixMs: bigint) =>
  ({ taskId, command: taskId, kind: "local_bash", running, status: "", startedAtUnixMs, endedAtUnixMs: 0n }) as unknown as AgentTask

describe("agent-process-store: the agent's own background tasks", () => {
  it("keeps running tasks only, newest first", () => {
    const out = orderTasks([task("a", true, 1n), task("b", false, 3n), task("c", true, 2n)])
    assert.deepEqual(
      out.map((t) => t.taskId),
      ["c", "a"]
    )
  })

  it("counts processes and tasks together and drops a stopped task locally", () => {
    const store = new AgentProcessStore()
    store.setTasks("cv", [task("a", true, 1n), task("c", true, 2n)])
    assert.equal(entryCount(store.get("cv")), 2)
    store.dropTask("cv", "a")
    assert.deepEqual(
      store.get("cv").tasks.map((t) => t.taskId),
      ["c"]
    )
  })

  it("keeps the two sources' errors apart", () => {
    const store = new AgentProcessStore()
    store.setTasksError("cv", "boom")
    store.setProcesses("cv", [])
    assert.equal(store.get("cv").tasksError, "boom")
    store.setTasks("cv", [])
    assert.equal(store.get("cv").tasksError, undefined)
  })
})
