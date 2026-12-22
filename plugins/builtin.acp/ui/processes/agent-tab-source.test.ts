import assert from "node:assert/strict"
import { describe, it } from "node:test"

import type { AgentTask, AgentTaskClient } from "./agent-task-client"
import { taskReader, taskSnapshot } from "./agent-tab-source"

const task = (over: Partial<AgentTask>) =>
  ({ taskId: "t1", command: "npm run dev", purpose: "", kind: "terminal", running: true, status: "", hasOutput: true, ...over }) as unknown as AgentTask

describe("agent-tab-source: the agent's own background task in a tab (H8)", () => {
  it("says how it ended; gone from the agent's list = ended, keeping what was known", () => {
    assert.equal(taskSnapshot(task({ running: false, status: "failed" })).status, "failed")
    assert.equal(taskSnapshot(task({ running: false, status: "stopped" })).status, "stopped")
    assert.equal(taskSnapshot(task({ running: false, status: "completed" })).status, "exited")
    const known = taskSnapshot(task({}))
    const gone = taskSnapshot(undefined, known)
    assert.equal(gone.running, false)
    assert.equal(gone.command, "npm run dev")
  })

  it("an output that cannot be read is said, not shown as empty; the task keeps its state", async () => {
    const client = {
      list: async () => [task({})],
      readOutput: async () => {
        throw new Error("输出文件已经不在了：C:\\tmp\\t1.output")
      },
      stop: async () => true,
    } as unknown as AgentTaskClient
    const res = await taskReader(client, "c1", "t1", "local").read()
    assert.equal(res.output, null)
    assert.match(res.outputError ?? "", /输出文件已经不在了/)
    assert.equal(res.snapshot?.running, true)
  })
})
