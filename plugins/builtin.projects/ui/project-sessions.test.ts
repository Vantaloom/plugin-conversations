// 在工程里新建会话怎么套模板、删工程时会话怎么处理（L58 第 2、4、15 条与 12-16 拍板）。

import assert from "node:assert/strict"
import test from "node:test"

import type { ConversationRecord } from "../../builtin.conversations/ui/modules/conversation-data/api"

import { EMPTY_TEMPLATE, type ProjectRecord, type ProjectSessionsChoice } from "./modules/projects/contract"
import { projectSessionOptions, projectTopLevelSessions, removeProject } from "./project-sessions"

const project = (template: Partial<ProjectRecord["template"]> = {}): ProjectRecord => ({
  id: "proj-1",
  title: "重构",
  template: { ...EMPTY_TEMPLATE, ...template },
  conversationIds: [],
  pinned: false,
  createdAt: 1,
  updatedAt: 1,
  revision: 1,
})

const agent = { runtime: "claude-code--work", runtimeName: "Claude Code", launchConfigJson: "{}" }

test("a new session in a project carries the project and the template's folders; gateway sessions get its models", () => {
  const p = project({
    workspaceRoots: ["D:\\work", "D:\\docs"],
    modelsSet: true,
    allowedModelIds: ["ch::a", "ch::b"],
    subagentModelIds: ["ch::b", "ch::gone"],
    subagentInheritDisabled: true,
    accessibleMachineIds: ["m-2", "m-3"],
  })
  const gateway = projectSessionOptions(p, agent, { trackMode: "custom", connectionPoolKey: "k" })
  assert.equal(gateway.projectId, "proj-1")
  assert.equal(gateway.projectTitle, "重构")
  assert.deepEqual(gateway.workspaceRoots, ["D:\\work", "D:\\docs"])
  assert.deepEqual(gateway.accessibleMachineIds, ["m-2", "m-3"])
  assert.deepEqual(gateway.allowedModelIds, ["ch::a", "ch::b"])
  assert.deepEqual(gateway.subagentModelIds, ["ch::b"], "sub-agent models stay within the allowed ones")
  assert.equal(gateway.subagentInheritDisabled, true)
  assert.equal(gateway.runtime, agent.runtime)
  assert.equal(gateway.launchConfigJson, "{}")
  assert.equal(gateway.machine, undefined, "no machine in the template = this machine")

  for (const trackMode of ["official", "direct"] as const) {
    const o = projectSessionOptions(p, agent, { trackMode, connectionPoolKey: "k" })
    assert.equal(o.allowedModelIds, undefined, `${trackMode}: the agent's own model pool, the template's gateway models do not fit`)
    assert.equal(o.subagentModelIds, undefined)
    assert.deepEqual(o.workspaceRoots, ["D:\\work", "D:\\docs"])
  }
})

test("models not set: the session follows the usual rules; it goes to the machine of the agent picked", () => {
  const p = project({ machineId: "m-2" })
  const o = projectSessionOptions(p, { ...agent, machine: "m-2" }, { trackMode: "custom", connectionPoolKey: "k" })
  assert.equal(o.allowedModelIds, undefined)
  assert.equal(o.workspaceRoots, undefined)
  assert.equal(o.machine, "m-2")
  // The template's machine offline: the menu listed this machine's agents; the session stays with the agent picked.
  assert.equal(projectSessionOptions(p, agent, { trackMode: "custom", connectionPoolKey: "k" }).machine, undefined)
})

test("the template is read at creation only: changing it later does not touch what was created", () => {
  const p = project({ workspaceRoots: ["D:\\a"] })
  const o = projectSessionOptions(p, agent, { trackMode: "custom", connectionPoolKey: "k" })
  ;(p.template.workspaceRoots as string[]).push("D:\\b")
  assert.deepEqual(o.workspaceRoots, ["D:\\a"])
})

test("a project's sessions: top-level ones of that project only, most recent first", () => {
  const records: ConversationRecord[] = [
    { id: "a", title: "A", projectId: "proj-1", updatedAt: 10 },
    { id: "b", title: "B", projectId: "proj-1", updatedAt: 30 },
    { id: "sub", title: "sub", projectId: "proj-1", parentConversationId: "a", updatedAt: 40 },
    { id: "x", title: "X", projectId: "proj-2", updatedAt: 50 },
    { id: "loose", title: "L", updatedAt: 60 },
  ]
  assert.deepEqual(projectTopLevelSessions(records, "proj-1").map((r) => r.id), ["b", "a"])
})

function deps(ids: string[], deletes: Record<string, boolean> = {}) {
  const log: string[] = []
  return {
    log,
    deps: {
      sessionIds: () => ids,
      deleteConversation: async (id: string) => {
        log.push(`delete ${id}`)
        return deletes[id] ?? true
      },
      deleteProject: async (choice: ProjectSessionsChoice) => {
        log.push(`project ${choice}`)
      },
    },
  }
}

test("keep and keep-temporary leave the sessions to the backend (folder, temporary): nothing is deleted here", async () => {
  for (const choice of ["keep", "keep-temporary"] as const) {
    const { log, deps: d } = deps(["a", "b"])
    assert.equal(await removeProject(d, choice), true)
    assert.deepEqual(log, [`project ${choice}`])
  }
})

test("delete removes the sessions one at a time the way a person does, then the project", async () => {
  const { log, deps: d } = deps(["a", "b"])
  assert.equal(await removeProject(d, "delete"), true)
  assert.deepEqual(log, ["delete a", "delete b", "project delete"])
})

test("delete stops at the first session that is not deleted (cancelled prompt, failure): the project stays", async () => {
  const { log, deps: d } = deps(["a", "b", "c"], { b: false })
  assert.equal(await removeProject(d, "delete"), false)
  assert.deepEqual(log, ["delete a", "delete b"])
})

test("an empty project is deleted directly", async () => {
  const { log, deps: d } = deps([])
  assert.equal(await removeProject(d, "delete"), true)
  assert.deepEqual(log, ["project delete"])
})

test("H-06 & HIGH-1: projectSessionOptions propagates remote machine:// workspaceRoots and remoteWorkspaces without escalating readOnly mounts into accessibleMachineIds", () => {
  const p = project({
    workspaceRoots: ["D:\\local-work", "machine://node-ro/srv/datasets", "machine://node-rw/srv/app"],
    accessibleMachineIds: ["node-extra"],
    machineWorkspaceMeta: {
      "machine://node-ro/srv/datasets": { label: "RO Datasets", readOnly: true },
      "machine://node-rw/srv/app": { label: "RW App" },
    },
  })
  const opts = projectSessionOptions(p, agent, { trackMode: "custom", connectionPoolKey: "k" })
  assert.deepEqual(opts.workspaceRoots, [
    "D:\\local-work",
    "machine://node-ro/srv/datasets",
    "machine://node-rw/srv/app",
  ])
  // Writable node-rw is implied in accessibleMachineIds; readOnly node-ro stays mount-only!
  assert.deepEqual(opts.accessibleMachineIds, ["node-extra", "node-rw"])
  assert.deepEqual(opts.remoteWorkspaces, [
    { nodeId: "node-ro", path: "/srv/datasets", label: "RO Datasets", readOnly: true },
    { nodeId: "node-rw", path: "/srv/app", label: "RW App" },
  ])
})

test("MEDIUM-3: projectSessionOptions normalizes agent.machine and partitions workspaceRoots relative to local or remote session ownerNode", () => {
  const LOCAL_CANONICAL = "node-self-112233445566"
  const normalizeNodeId = (id?: string) => {
    const clean = id?.trim() || "local"
    return clean === "local" || clean === LOCAL_CANONICAL ? "local" : clean
  }

  const multiNodeProject = project({
    workspaceRoots: [
      "D:\\work",
      "D:\\ro-archive",
      "machine://node-b/srv/app",
      "machine://node-b/mnt/ro-models",
      "machine://node-c/opt/shared",
    ],
    accessibleMachineIds: ["node-b", "local"],
    machineWorkspaceMeta: {
      "D:\\ro-archive": { label: "Local RO Archive", readOnly: true },
      "machine://node-b/mnt/ro-models": { label: "NodeB RO Models", readOnly: true },
      "machine://node-c/opt/shared": { label: "Shared Data" },
    },
  })

  // 1. Agent carrying canonical local machine ID normalizes to local session (machine = undefined):
  //    host-local readOnly root ("D:\\ro-archive") is NOT escalated into writable workspaceRoots,
  //    while remote readOnly root ("machine://node-b/mnt/ro-models") is preserved as readOnly in remoteWorkspaces!
  const localOpts = projectSessionOptions(
    multiNodeProject,
    { ...agent, machine: LOCAL_CANONICAL },
    { trackMode: "custom", connectionPoolKey: "k" },
    { normalizeNodeId, localCanonicalNodeId: LOCAL_CANONICAL }
  )
  assert.equal(localOpts.machine, undefined)
  assert.deepEqual(localOpts.workspaceRoots, [
    "D:\\work",
    "machine://node-b/srv/app",
    "machine://node-b/mnt/ro-models",
    "machine://node-c/opt/shared",
  ])
  assert.deepEqual(localOpts.remoteWorkspaces, [
    { nodeId: "node-b", path: "/srv/app" },
    { nodeId: "node-b", path: "/mnt/ro-models", label: "NodeB RO Models", readOnly: true },
    { nodeId: "node-c", path: "/opt/shared", label: "Shared Data" },
  ])
  assert.deepEqual(localOpts.accessibleMachineIds, ["node-b", "node-c"])

  // 2. Remote-hosted session on "node-b" promotes writable "machine://node-b/srv/app" to plain "/srv/app",
  //    does NOT escalate readOnly "machine://node-b/mnt/ro-models" into writable "/mnt/ro-models" on node-b,
  //    and mounts local "D:\\work" + readOnly "D:\\ro-archive" via localCanonicalNodeId!
  const remoteOpts = projectSessionOptions(
    multiNodeProject,
    { ...agent, machine: "node-b" },
    { trackMode: "custom", connectionPoolKey: "k" },
    { normalizeNodeId, localCanonicalNodeId: LOCAL_CANONICAL }
  )
  assert.equal(remoteOpts.machine, "node-b")
  assert.deepEqual(remoteOpts.workspaceRoots, [
    `machine://${LOCAL_CANONICAL}/D:\\work`,
    `machine://${LOCAL_CANONICAL}/D:\\ro-archive`,
    "/srv/app",
    "machine://node-c/opt/shared",
  ])
  assert.deepEqual(remoteOpts.remoteWorkspaces, [
    { nodeId: LOCAL_CANONICAL, path: "D:\\work" },
    { nodeId: LOCAL_CANONICAL, path: "D:\\ro-archive", label: "Local RO Archive", readOnly: true },
    { nodeId: "node-c", path: "/opt/shared", label: "Shared Data" },
  ])
  assert.deepEqual(remoteOpts.accessibleMachineIds, [LOCAL_CANONICAL, "node-c"])

  // 3. Remote-hosted session on "node-b" when localCanonicalNodeId is unknown omits unroutable "local"
  //    so Windows "D:\\repo" is NEVER injected as a plain local path on Linux "node-b"!
  const unpairedRemoteOpts = projectSessionOptions(
    multiNodeProject,
    { ...agent, machine: "node-b" },
    { trackMode: "custom", connectionPoolKey: "k" },
    { normalizeNodeId }
  )
  assert.equal(unpairedRemoteOpts.machine, "node-b")
  assert.deepEqual(unpairedRemoteOpts.workspaceRoots, ["/srv/app", "machine://node-c/opt/shared"])
  assert.deepEqual(unpairedRemoteOpts.remoteWorkspaces, [
    { nodeId: "node-c", path: "/opt/shared", label: "Shared Data" },
  ])
  assert.deepEqual(unpairedRemoteOpts.accessibleMachineIds, ["node-c"])

  // 4. Read-only local mount on remote session without explicit "local" in accessibleMachineIds
  //    stays in remoteWorkspaces (readOnly: true) without escalating LOCAL_CANONICAL into accessibleMachineIds!
  const roOnlyProject = project({
    workspaceRoots: ["D:\\repo", "machine://node-b/srv/app"],
    accessibleMachineIds: [],
    machineWorkspaceMeta: {
      "D:\\repo": { label: "Local RO", readOnly: true },
    },
  })
  const remoteRoOpts = projectSessionOptions(
    roOnlyProject,
    { ...agent, machine: "node-b" },
    { trackMode: "custom", connectionPoolKey: "k" },
    { normalizeNodeId, localCanonicalNodeId: LOCAL_CANONICAL }
  )
  assert.deepEqual(remoteRoOpts.remoteWorkspaces, [
    { nodeId: LOCAL_CANONICAL, path: "D:\\repo", label: "Local RO", readOnly: true },
  ])
  assert.equal(remoteRoOpts.accessibleMachineIds, undefined)
})
