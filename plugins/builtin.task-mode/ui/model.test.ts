import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  buildActiveShouldTree,
  buildArchivedShouldList,
  extractTaskModePlanCard,
  isTaskModeApplicable,
  isTaskModeContinueNote,
  type ShouldItemView,
} from "./model"

function mkShould(partial: Partial<ShouldItemView> & { id: string; statement: string }): ShouldItemView {
  return {
    id: partial.id,
    parentId: partial.parentId ?? "",
    statement: partial.statement,
    origin: partial.origin ?? "user",
    originNote: partial.originNote ?? "",
    status: partial.status ?? "pending",
    evidence: partial.evidence ?? "",
    archived: partial.archived ?? false,
    createdAtUnixMs: partial.createdAtUnixMs ?? 1000,
    updatedAtUnixMs: partial.updatedAtUnixMs ?? 1000,
    finishedAtUnixMs: partial.finishedAtUnixMs ?? 0,
  }
}

describe("L82 Task Mode frontend models", () => {
  it("enforces L82 §1 scope gating across official, direct, and gateway tracks", () => {
    assert.equal(isTaskModeApplicable({ trackMode: "official", hasNativeGoal: false }), false)
    assert.equal(isTaskModeApplicable({ trackMode: "official", hasNativeGoal: true }), false)
    // Direct track keeping native tools with native goal (Claude Code, Codex) -> vendor native
    assert.equal(
      isTaskModeApplicable({ trackMode: "direct", preserveNativeToolsInDirect: true, hasNativeGoal: true }),
      false
    )
    // Direct track WITHOUT native goal (pi, Antigravity, Vantaloom) -> Vantaloom Task Mode
    assert.equal(
      isTaskModeApplicable({ trackMode: "direct", preserveNativeToolsInDirect: true, hasNativeGoal: false }),
      true
    )
    // Gateway track -> always Vantaloom Task Mode
    assert.equal(isTaskModeApplicable({ trackMode: "custom", hasNativeGoal: true }), true)
    assert.equal(isTaskModeApplicable({ trackMode: "custom", hasNativeGoal: false }), true)
  })

  it("builds active hierarchical tree with finished children collapsed under unfinished parents and hides finished roots", () => {
    const items: ShouldItemView[] = [
      mkShould({ id: "S1", statement: "计划页应该可切换计划与 should 表", status: "in_progress" }),
      mkShould({
        id: "S2",
        parentId: "S1",
        statement: "已完成子项应该默认折叠",
        status: "finished",
        archived: true,
        evidence: "ui-audit verified",
        finishedAtUnixMs: 2000,
      }),
      mkShould({ id: "S3", parentId: "S1", statement: "取消归档后应该重新回到当前表", origin: "agent" }),
      mkShould({
        id: "S4",
        statement: "已完成的顶层目标应该只出现在已归档视图",
        status: "finished",
        archived: true,
        evidence: "go test passed",
        finishedAtUnixMs: 3000,
      }),
    ]

    const tree = buildActiveShouldTree(items)
    assert.equal(tree.length, 1)
    assert.equal(tree[0]!.item.id, "S1")
    assert.equal(tree[0]!.children.length, 1)
    assert.equal(tree[0]!.children[0]!.item.id, "S3")
    assert.equal(tree[0]!.doneChildren.length, 1)
    assert.equal(tree[0]!.doneChildren[0]!.id, "S2")

    const archived = buildArchivedShouldList(items)
    assert.deepEqual(
      archived.map((x) => x.id),
      ["S4", "S2"]
    )
  })

  it("matches task-mode continuation divider notes and extracts plan card payload", () => {
    assert.equal(
      isTaskModeContinueNote({ id: "n1", kind: "system-note", title: "任务模式自动续跑", source: "task-mode-continue" } as never),
      true
    )
    assert.equal(
      isTaskModeContinueNote({ id: "n2", kind: "system-note", title: "普通提醒" } as never),
      false
    )

    const card = extractTaskModePlanCard({
      id: "p1",
      kind: "plugin:task-mode-plan",
      title: "完成 L82",
      taskModePlan: {
        objective: "完成 L82",
        framework: "Go + Cordis 双端插件",
        decisionsAndNotes: "严守单文件 < 500 行",
        unfinishedCount: 3,
        doneCount: 1,
        status: "active",
      },
    } as never)
    assert.equal(card.objective, "完成 L82")
    assert.equal(card.unfinishedCount, 3)
    assert.equal(card.doneCount, 1)
  })
})
