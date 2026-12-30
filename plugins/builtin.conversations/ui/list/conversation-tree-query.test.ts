import assert from "node:assert/strict"
import test from "node:test"

import type { ConversationRecord } from "../modules/conversation-data/api"
import { buildSidebarTree, partitionSidebarConversations } from "./conversation-tree-query"
import type { ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"

function makeView(overrides: Partial<ViewState> = {}): ViewState {
  return {
    sort: "recent",
    group: "none",
    filters: {},
    appearance: {},
    revealChildren: true,
    showArchived: false,
    ...overrides,
  }
}

test("buildSidebarTree breaks parentConversationId cycles and self-loops so nodes never vanish", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "a", title: "Cycle A", parentConversationId: "b", subagentStatus: "running", updatedAt: now },
    { id: "b", title: "Cycle B", parentConversationId: "a", subagentStatus: "running", updatedAt: now - 60_000 },
    { id: "self", title: "Self Loop", parentConversationId: "self", subagentStatus: "running", updatedAt: now - 120_000 },
  ]
  const tree = buildSidebarTree(records)
  assert.deepEqual(
    tree.map((c) => c.id),
    ["a", "b", "self"]
  )
  assert.equal(tree.every((c) => !c.children || c.children.length === 0), true)
})

test("partitionSidebarConversations promotes children to flat top-level items when revealChildren is false", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "p1", title: "Parent", updatedAt: now - 120_000 },
    { id: "c1", title: "Forked Child", parentConversationId: "p1", subagentStatus: "running", updatedAt: now },
  ]
  const items = buildSidebarTree(records)
  assert.equal(items.length, 1)
  assert.equal(items[0]?.children?.[0]?.id, "c1")

  const flat = partitionSidebarConversations({
    items,
    folders: [],
    view: makeView({ revealChildren: false }),
  })
  assert.deepEqual(
    flat.loose.map((c) => c.id),
    ["c1", "p1"]
  )
  assert.equal(flat.loose.every((c) => c.children === undefined), true)
})

test("archive separation keeps archived children out of active parent and promotes active children of archived parents", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "p-active", title: "Active Parent", archived: false, updatedAt: now },
    {
      id: "c-archived",
      title: "Archived Child",
      parentConversationId: "p-active", subagentStatus: "running",
      archived: true,
      updatedAt: now,
    },
    { id: "p-archived", title: "Archived Parent", archived: true, updatedAt: now - 60_000 },
    {
      id: "c-active",
      title: "Active Child of Archived",
      parentConversationId: "p-archived", subagentStatus: "running",
      archived: false,
      updatedAt: now - 60_000,
    },
  ]
  const items = buildSidebarTree(records)
  const part = partitionSidebarConversations({
    items,
    folders: [],
    view: makeView({ revealChildren: true, showArchived: true }),
  })

  assert.deepEqual(
    part.loose.map((c) => c.id),
    ["p-active", "c-active"]
  )
  assert.equal(part.loose[0]?.children, undefined)
  assert.deepEqual(
    part.archivedItems.map((c) => c.id),
    ["c-archived", "p-archived"]
  )
})

test("running children keep the parent in running while filters still promote matching descendants", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "p-idle", title: "Idle Parent", running: false, tags: ["base"], updatedAt: now - 60_000 },
    {
      id: "c-run",
      title: "Running Fork",
      parentConversationId: "p-idle", subagentStatus: "running",
      running: true,
      tags: ["hot"],
      updatedAt: now,
    },
    {
      id: "c-pin",
      title: "Pinned Fork",
      parentConversationId: "p-idle", subagentStatus: "running",
      pinned: true,
      tags: ["hot"],
      updatedAt: now - 30_000,
    },
    {
      id: "c-tagged",
      title: "Tagged Idle Fork",
      parentConversationId: "p-idle", subagentStatus: "running",
      tags: ["urgent"],
      updatedAt: now - 90_000,
    },
  ]
  const items = buildSidebarTree(records)

  const unfiltered = partitionSidebarConversations({
    items,
    folders: [],
    view: makeView({ revealChildren: true }),
  })
  assert.deepEqual(unfiltered.running.map((c) => c.id), ["p-idle"])
  assert.equal(unfiltered.running[0]?.running, false)
  assert.deepEqual(unfiltered.running[0]?.children?.map((c) => c.id), ["c-run"])
  assert.deepEqual(unfiltered.pinned.map((c) => c.id), ["c-pin"])
  assert.deepEqual(unfiltered.loose.map((c) => c.id), ["c-tagged"])

  // Filtered by tag "urgent": p-idle fails filter, c-tagged is promoted to loose
  const tagFiltered = partitionSidebarConversations({
    items,
    folders: [],
    view: makeView({ revealChildren: true, filters: { tags: ["urgent"] } }),
  })
  assert.deepEqual(tagFiltered.loose.map((c) => c.id), ["c-tagged"])
})

test("a pinned root follows its running grandchild and returns to pinned on completion", () => {
  const records: ConversationRecord[] = [
    { id: "p", title: "Parent", pinned: true },
    { id: "mid", title: "Child", parentConversationId: "p", subagentStatus: "stopped" },
    { id: "leaf", title: "Leaf", parentConversationId: "mid", subagentStatus: "running", running: true },
  ]
  const active = partitionSidebarConversations({
    items: buildSidebarTree(records), folders: [], view: makeView({ filters: { status: ["running"] } }),
  })
  assert.equal(active.running[0]?.children?.[0]?.children?.[0]?.id, "leaf")
  const idle = partitionSidebarConversations({
    items: buildSidebarTree(records.slice(0, 2)), folders: [], view: makeView(),
  })
  assert.equal(idle.running.length, 0)
  assert.equal(idle.pinned[0]?.id, "p")
  assert.equal(idle.pinned[0]?.children, undefined)
})

test("a sub-agent's conversation leaves the sidebar once it has ended", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "p", title: "Parent", updatedAt: now - 60_000 },
    { id: "live", title: "Waiting", parentConversationId: "p", subagentStatus: "waiting", updatedAt: now },
    { id: "done", title: "Done", parentConversationId: "p", subagentStatus: "finished", updatedAt: now },
    { id: "failed", title: "Failed", parentConversationId: "p", subagentStatus: "failed", updatedAt: now },
    { id: "legacy", title: "No status", parentConversationId: "p", updatedAt: now },
  ]
  const tree = buildSidebarTree(records)
  assert.deepEqual(tree.map((c) => c.id), ["p"])
  assert.deepEqual(tree[0]?.children?.map((c) => c.id), ["live"])
})

test("buildSidebarTree bubbles a waiting sub-agent up to every ancestor row", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "root", title: "主会话", updatedAt: now },
    { id: "mid", title: "子代理", parentConversationId: "root", subagentStatus: "running", updatedAt: now },
    { id: "leaf", title: "孙代理", parentConversationId: "mid", subagentStatus: "running", running: true, pendingApproval: true, updatedAt: now },
    { id: "calm", title: "安静的", updatedAt: now },
    { id: "calm-child", title: "停下的子代理", parentConversationId: "calm", subagentStatus: "waiting", running: false, pendingApproval: true, updatedAt: now },
  ]
  const tree = buildSidebarTree(records)
  const root = tree.find((c) => c.id === "root")!
  const mid = root.children![0]!
  const leaf = mid.children![0]!
  assert.equal(root.childNeedsInput, true)
  assert.equal(mid.childNeedsInput, true)
  assert.equal(leaf.childNeedsInput, undefined)
  // A stale flag on a conversation that is not running does not bubble.
  assert.equal(tree.find((c) => c.id === "calm")!.childNeedsInput, undefined)
})

const temporaryOf = (r: ConversationRecord) => (r.temporary ? "temporary" : undefined)

test("categories: claimed conversations leave running / pinned / recent and list in their own section; sub-agents follow", () => {
  const now = Date.now()
  const records: ConversationRecord[] = [
    { id: "n1", title: "Normal", updatedAt: now },
    { id: "t1", title: "Temp loose", temporary: true, updatedAt: now - 1_000 },
    { id: "t2", title: "Temp running pinned", temporary: true, running: true, pinned: true, updatedAt: now - 2_000 },
    { id: "t1-sub", title: "Its sub-agent", parentConversationId: "t1", subagentStatus: "running", updatedAt: now - 500 },
    { id: "ta", title: "Temp archived", temporary: true, archived: true, updatedAt: now - 3_000 },
  ]
  const items = buildSidebarTree(records, temporaryOf)
  assert.equal(items.find((c) => c.id === "t1")?.children?.[0]?.category, "temporary")

  const parts = partitionSidebarConversations({
    items,
    folders: [],
    view: makeView({ showArchived: true }),
    categories: [{ id: "temporary" }],
  })
  assert.deepEqual(parts.running.map((c) => c.id), [])
  assert.deepEqual(parts.pinned.map((c) => c.id), [])
  assert.deepEqual(parts.rest.map((c) => c.id), ["n1"])
  const temp = parts.categorySections[0]!
  assert.equal(temp.present, true)
  assert.deepEqual(temp.members.map((c) => c.id), ["t1", "t2"])
  assert.deepEqual(temp.members[0]?.children?.map((c) => c.id), ["t1-sub"])
  // Archived ones stay in the archive section.
  assert.deepEqual(parts.archivedItems.map((c) => c.id), ["ta"])

  // Without the category (its plugin off) they are plain conversations again.
  const plain = partitionSidebarConversations({ items: buildSidebarTree(records), folders: [], view: makeView() })
  assert.deepEqual(plain.running.map((c) => c.id), ["t2"])
  assert.deepEqual(plain.loose.map((c) => c.id).sort(), ["n1", "t1"])
})

test("categories: no temporary conversation → the section is not shown", () => {
  const parts = partitionSidebarConversations({
    items: buildSidebarTree([{ id: "n1", title: "Normal" }], temporaryOf),
    folders: [],
    view: makeView(),
    categories: [{ id: "temporary" }],
  })
  assert.equal(parts.categorySections[0]?.present, false)
})

test("folder placement (L65 8a): temporary-only folders move to the temporary section, mixed ones show in both, emptied ones stay in recent", () => {
  const folders = [
    { id: "f-temp", name: "Kept as temporary" },
    { id: "f-temp-sub", name: "Nested", parentFolderId: "f-temp" },
    { id: "f-mixed", name: "Mixed" },
    { id: "f-empty", name: "Empty" },
    { id: "f-empty-under-temp", name: "Empty under temp", parentFolderId: "f-temp" },
    { id: "f-normal", name: "Normal" },
  ]
  const records: ConversationRecord[] = [
    { id: "a", title: "a", temporary: true, folderId: "f-temp-sub" },
    { id: "b", title: "b", temporary: true, folderId: "f-mixed" },
    { id: "c", title: "c", folderId: "f-mixed" },
    { id: "d", title: "d", folderId: "f-normal" },
    { id: "e", title: "e", temporary: true },
  ]
  const parts = partitionSidebarConversations({
    items: buildSidebarTree(records, temporaryOf),
    folders,
    view: makeView(),
    categories: [{ id: "temporary" }],
  })
  assert.deepEqual([...parts.normalFolderIds].sort(), ["f-empty", "f-mixed", "f-normal"])
  const temp = parts.categorySections[0]!
  assert.deepEqual([...temp.folderIds].sort(), ["f-empty-under-temp", "f-mixed", "f-temp", "f-temp-sub"])
  assert.deepEqual(temp.loose.map((c) => c.id), ["e"])
  assert.deepEqual(parts.rest.filter((c) => c.folderId === "f-mixed").map((c) => c.id), ["c"])
  assert.deepEqual(temp.members.filter((c) => c.folderId === "f-mixed").map((c) => c.id), ["b"])

  // Once its temporary conversations are cleaned up, the folder is an ordinary empty folder in recent.
  const emptied = partitionSidebarConversations({
    items: buildSidebarTree(records.filter((r) => r.id !== "a"), temporaryOf),
    folders,
    view: makeView(),
    categories: [{ id: "temporary" }],
  })
  assert.equal(emptied.normalFolderIds.has("f-temp"), true)
  assert.equal(emptied.normalFolderIds.has("f-temp-sub"), true)
  assert.equal(emptied.categorySections[0]?.folderIds.has("f-temp"), false)
})

// L58: the conversations panel leaves out sessions of live projects (they are in the projects panel); with no live
// project (projects plugin off) they come back here; a project's tree has only its own sessions, sub-agents included.
test("buildSidebarTree scopes: conversations panel vs one project", () => {
  const records = [
    { id: "loose", title: "Loose" },
    { id: "p1", title: "In P", projectId: "proj-1" },
    { id: "p1-sub", title: "Sub", projectId: "proj-1", parentConversationId: "p1", subagentStatus: "running" as const },
    { id: "gone", title: "Dead project", projectId: "proj-gone" },
  ]
  const ids = (items: { id: string; children?: { id: string }[] }[]) => items.map((c) => c.id)
  assert.deepEqual(ids(buildSidebarTree(records, undefined, { kind: "conversations", liveProjects: new Set(["proj-1"]) })), ["loose", "gone"])
  assert.deepEqual(ids(buildSidebarTree(records, undefined, { kind: "conversations", liveProjects: new Set() })), ["loose", "p1", "gone"])
  assert.deepEqual(ids(buildSidebarTree(records)), ["loose"], "no list of live projects: every project session stays out")
  const project = buildSidebarTree(records, undefined, { kind: "project", projectId: "proj-1" })
  assert.deepEqual(ids(project), ["p1"])
  assert.deepEqual(project[0]!.children?.map((c) => c.id), ["p1-sub"])
})
