import assert from "node:assert/strict"
import { describe, it } from "node:test"

import type { PlanViewerEntry } from "../../modules/flow-rows-plan/extension-points"
import { pickPlanViewer } from "./plan-viewer-pick"

const open = () => {}

describe("pickPlanViewer", () => {
  it("nobody registered: no viewer for any kind (rows draw no open affordance)", () => {
    assert.equal(pickPlanViewer([], "plan"), undefined)
    assert.equal(pickPlanViewer([], "spec"), undefined)
    assert.equal(pickPlanViewer([], "tasks"), undefined)
  })

  it("picks the first viewer (in list order) that declares the kind", () => {
    const docs: PlanViewerEntry = { id: "docs", opens: ["plan", "spec"], open }
    const tasks: PlanViewerEntry = { id: "tasks", opens: ["tasks"], open }
    const all: PlanViewerEntry = { id: "all", opens: ["plan", "spec", "tasks"], open }
    assert.equal(pickPlanViewer([docs, tasks, all], "plan"), docs)
    assert.equal(pickPlanViewer([docs, tasks, all], "spec"), docs)
    assert.equal(pickPlanViewer([docs, tasks, all], "tasks"), tasks)
    assert.equal(pickPlanViewer([docs], "tasks"), undefined)
  })
})
