// 工程主题的载荷（ListProjectsResponse 的 protojson）解出来就是界面里的工程；模板来回不丢东西。

import assert from "node:assert/strict"
import test from "node:test"

import { create } from "@bufbuild/protobuf"
import {
  MachinePathSchema,
  ProjectSchema,
  ProjectSessionsDisposition,
  ProjectTemplateSchema,
} from "@vantaloom/contracts"

import { dispositionOf, projectFromWire, projectsFromTopic, templateFromWire, templateToWire } from "./project-wire"

test("the projects.list payload decodes into projects; a retracted topic is no list", () => {
  const list = projectsFromTopic({
    projects: [
      {
        id: "proj-1",
        title: "重构",
        template: { workspaceRoots: ["D:\\work"], modelsSet: true, allowedModelIds: ["ch::a"], machineId: "m-2" },
        conversationIds: ["c-1", "c-2"],
        pinned: true,
        createdAtUnixMs: "1700000000000",
        updatedAtUnixMs: "1700000001000",
        revision: "4",
      },
    ],
  })
  assert.ok(list)
  const p = list[0]!
  assert.equal(p.id, "proj-1")
  assert.equal(p.createdAt, 1_700_000_000_000)
  assert.equal(p.revision, 4)
  assert.deepEqual(p.conversationIds, ["c-1", "c-2"])
  assert.equal(p.pinned, true)
  assert.deepEqual(p.template.workspaceRoots, ["D:\\work"])
  assert.equal(p.template.machineId, "m-2")
  assert.deepEqual(p.template.accessibleMachineIds, [])
  assert.equal(projectsFromTopic(undefined), null)
  assert.equal(projectsFromTopic(null), null)
  assert.deepEqual(projectsFromTopic({}), [])
})

test("a template survives the wire; model lists are dropped when models are not set", () => {
  const t = {
    workspaceRoots: ["/home/u/w"],
    modelsSet: true,
    allowedModelIds: ["ch::a", "ch::b"],
    subagentModelIds: ["ch::b"],
    subagentInheritDisabled: true,
    machineId: "",
    accessibleMachineIds: ["m-2"],
  }
  assert.deepEqual(templateFromWire(templateToWire(t)), t)
  const unset = templateToWire({ ...t, modelsSet: false })
  assert.deepEqual(unset.allowedModelIds, [])
  assert.equal(unset.subagentInheritDisabled, false)
})

test("the delete dialog's three choices", () => {
  assert.equal(dispositionOf("keep"), ProjectSessionsDisposition.KEEP)
  assert.equal(dispositionOf("keep-temporary"), ProjectSessionsDisposition.KEEP_TEMPORARY)
  assert.equal(dispositionOf("delete"), ProjectSessionsDisposition.DELETE)
})

test("H-06: templateFromWire & templateToWire round-trip remote machine://<node>/<path> <-> machineWorkspaceRoots without data loss", () => {
  // 1. Backend topic / RPC response carrying local workspaceRoots + remote machineWorkspaceRoots (POSIX & Windows)
  const fromBackend = templateFromWire(
    create(ProjectTemplateSchema, {
      workspaceRoots: ["D:\\local-work"],
      machineWorkspaceRoots: [
        create(MachinePathSchema, {
          nodeId: "node-linux-gpu",
          path: "/srv/datasets",
          label: "GPU Datasets",
          readOnly: true,
        }),
        create(MachinePathSchema, {
          nodeId: "node-win-peer",
          path: "E:\\build-cache",
        }),
      ],
      accessibleMachineIds: ["node-linux-gpu", "node-win-peer"],
    })
  )

  assert.deepEqual(fromBackend.workspaceRoots, [
    "D:\\local-work",
    "machine://node-linux-gpu/srv/datasets",
    "machine://node-win-peer/E:\\build-cache",
  ])
  assert.deepEqual(fromBackend.machineWorkspaceMeta, {
    "machine://node-linux-gpu/srv/datasets": { label: "GPU Datasets", readOnly: true },
  })

  // 2. Saving an unrelated template field (e.g. toggling modelsSet) preserves machineWorkspaceRoots + label/readOnly!
  const wireSaved = templateToWire({
    ...fromBackend,
    modelsSet: true,
    allowedModelIds: ["gw::gpt-5"],
  })
  assert.deepEqual(wireSaved.workspaceRoots, ["D:\\local-work"])
  assert.equal(wireSaved.machineWorkspaceRoots.length, 2)
  assert.equal(wireSaved.machineWorkspaceRoots[0]!.nodeId, "node-linux-gpu")
  assert.equal(wireSaved.machineWorkspaceRoots[0]!.path, "/srv/datasets")
  assert.equal(wireSaved.machineWorkspaceRoots[0]!.label, "GPU Datasets")
  assert.equal(wireSaved.machineWorkspaceRoots[0]!.readOnly, true)
  assert.equal(wireSaved.machineWorkspaceRoots[1]!.nodeId, "node-win-peer")
  assert.equal(wireSaved.machineWorkspaceRoots[1]!.path, "E:\\build-cache")

  // 3. Round-tripping back through templateFromWire restores identical ProjectTemplate!
  const roundTripped = templateFromWire(wireSaved)
  assert.deepEqual(roundTripped, {
    ...fromBackend,
    modelsSet: true,
    allowedModelIds: ["gw::gpt-5"],
  })

  // 4. Removing a remote folder in FoldersPage removes it from machineWorkspaceRoots on save
  const afterRemove = templateToWire({
    ...roundTripped,
    workspaceRoots: roundTripped.workspaceRoots.filter((r) => !r.includes("node-linux-gpu")),
  })
  assert.deepEqual(afterRemove.workspaceRoots, ["D:\\local-work"])
  assert.equal(afterRemove.machineWorkspaceRoots.length, 1)
  assert.equal(afterRemove.machineWorkspaceRoots[0]!.nodeId, "node-win-peer")
})

test("MEDIUM-3: projectFromWire, templateFromWire, and templateToWire normalize canonical local IDs and partition remote-hosted projects symmetrically", () => {
  const LOCAL_CANONICAL = "node-self-112233445566"
  const normalizeNodeId = (id?: string) => {
    const clean = id?.trim() || "local"
    return clean === "local" || clean === LOCAL_CANONICAL ? "local" : clean
  }

  // 1. Remote-hosted project on "node-b" arrives over wire:
  //    - plain "/srv/app" on node-b -> "machine://node-b/srv/app"
  //    - MachinePath for canonical local node -> plain "D:\\repo" (with preserved metadata!)
  //    - MachinePath for third machine "node-c" -> "machine://node-c/opt/data"
  const wireProj = create(ProjectSchema, {
    id: "proj-remote",
    title: "Remote Cluster",
    ownerNodeId: "local", // reported as "local" by node-b's own store
    template: create(ProjectTemplateSchema, {
      workspaceRoots: ["/srv/app"],
      machineWorkspaceRoots: [
        create(MachinePathSchema, {
          nodeId: LOCAL_CANONICAL,
          path: "D:\\repo",
          label: "Laptop Source",
          readOnly: true,
        }),
        create(MachinePathSchema, {
          nodeId: "node-c",
          path: "/opt/data",
        }),
      ],
      machineId: "local",
      accessibleMachineIds: [LOCAL_CANONICAL, "node-c"],
    }),
  })

  const decoded = projectFromWire(wireProj, "node-b", normalizeNodeId)
  assert.equal(decoded.ownerNodeId, "node-b")
  assert.equal(decoded.template.machineId, "node-b")
  assert.deepEqual(decoded.template.workspaceRoots, [
    "machine://node-b/srv/app",
    "D:\\repo",
    "machine://node-c/opt/data",
  ])
  assert.deepEqual(decoded.template.accessibleMachineIds, ["local", "node-c"])
  assert.deepEqual(decoded.template.machineWorkspaceMeta, {
    "D:\\repo": { label: "Laptop Source", readOnly: true },
  })

  // 2. Saving back to "node-b" partitions node-b's roots into workspaceRoots and local/node-c into machineWorkspaceRoots
  const savedToRemote = templateToWire(decoded.template, "node-b", {
    normalizeNodeId,
    localCanonicalNodeId: LOCAL_CANONICAL,
  })
  assert.deepEqual(savedToRemote.workspaceRoots, ["/srv/app"])
  assert.equal(savedToRemote.machineWorkspaceRoots.length, 2)
  assert.equal(savedToRemote.machineWorkspaceRoots[0]!.nodeId, LOCAL_CANONICAL)
  assert.equal(savedToRemote.machineWorkspaceRoots[0]!.path, "D:\\repo")
  assert.equal(savedToRemote.machineWorkspaceRoots[0]!.label, "Laptop Source")
  assert.equal(savedToRemote.machineWorkspaceRoots[0]!.readOnly, true)
  assert.equal(savedToRemote.machineWorkspaceRoots[1]!.nodeId, "node-c")
  assert.equal(savedToRemote.machineWorkspaceRoots[1]!.path, "/opt/data")
  assert.deepEqual(savedToRemote.accessibleMachineIds, [LOCAL_CANONICAL, "node-c"])

  // 3. Round-tripping savedToRemote back through templateFromWire(..., "node-b", normalizeNodeId) is lossless
  const roundTripped = templateFromWire(savedToRemote, "node-b", normalizeNodeId)
  assert.deepEqual(roundTripped, decoded.template)

  // 4. Unpaired remote save without localCanonicalNodeId omits unroutable "local" path rather than corrupting node-b
  const unpairedWire = templateToWire(decoded.template, "node-b", { normalizeNodeId })
  assert.deepEqual(unpairedWire.workspaceRoots, ["/srv/app"])
  assert.equal(unpairedWire.machineWorkspaceRoots.length, 1)
  assert.equal(unpairedWire.machineWorkspaceRoots[0]!.nodeId, "node-c")

  // 5. [MEDIUM-1] Remote project on "node-b" with wire machineId: "" maps to frontend machineId: "node-b"
  //    and round-trips back to wire machineId: "" on "node-b"; whereas frontend machineId: "" ("本机" Machine A)
  //    on a "node-b" project maps to wire machineId: LOCAL_CANONICAL (and round-trips back to "")!
  const defaultHostWire = create(ProjectSchema, {
    id: "proj-default-host",
    title: "Node B Default Host",
    template: create(ProjectTemplateSchema, {
      workspaceRoots: ["/srv/app"],
      machineId: "", // empty on node-b's disk means node-b itself!
    }),
  })
  const decodedDefaultHost = projectFromWire(defaultHostWire, "node-b", normalizeNodeId)
  assert.equal(decodedDefaultHost.ownerNodeId, "node-b")
  assert.equal(decodedDefaultHost.template.machineId, "node-b")

  const savedDefaultHost = templateToWire(decodedDefaultHost.template, "node-b", {
    normalizeNodeId,
    localCanonicalNodeId: LOCAL_CANONICAL,
  })
  assert.equal(savedDefaultHost.machineId, "")
  assert.equal(templateFromWire(savedDefaultHost, "node-b", normalizeNodeId).machineId, "node-b")

  const targetingLocalMachineA = { ...decodedDefaultHost.template, machineId: "" }
  const savedTargetingMachineA = templateToWire(targetingLocalMachineA, "node-b", {
    normalizeNodeId,
    localCanonicalNodeId: LOCAL_CANONICAL,
  })
  assert.equal(savedTargetingMachineA.machineId, LOCAL_CANONICAL)
  assert.equal(templateFromWire(savedTargetingMachineA, "node-b", normalizeNodeId).machineId, "")

  // 6. [HIGH-2] Host-local roots with readOnly: true (both on "local" and on remote "node-b")
  //    preserve readOnly: true + label in machineWorkspaceRoots (nodeId: "") without dropping to plain writable workspaceRoots!
  const localWithRoTemplate = {
    ...decodedDefaultHost.template,
    workspaceRoots: ["D:\\writable", "D:\\readonly-docs"],
    machineWorkspaceMeta: {
      "D:\\readonly-docs": { label: "Read-Only Docs", readOnly: true },
    },
  }
  const wireLocalWithRo = templateToWire(localWithRoTemplate, "local", { normalizeNodeId })
  assert.deepEqual(wireLocalWithRo.workspaceRoots, ["D:\\writable"])
  assert.equal(wireLocalWithRo.machineWorkspaceRoots.length, 1)
  assert.equal(wireLocalWithRo.machineWorkspaceRoots[0]!.nodeId, "")
  assert.equal(wireLocalWithRo.machineWorkspaceRoots[0]!.path, "D:\\readonly-docs")
  assert.equal(wireLocalWithRo.machineWorkspaceRoots[0]!.label, "Read-Only Docs")
  assert.equal(wireLocalWithRo.machineWorkspaceRoots[0]!.readOnly, true)
  assert.deepEqual(templateFromWire(wireLocalWithRo, "local", normalizeNodeId), localWithRoTemplate)

  const remoteWithHostRoTemplate = {
    ...decodedDefaultHost.template,
    workspaceRoots: ["machine://node-b/srv/app", "machine://node-b/mnt/ro-models"],
    machineWorkspaceMeta: {
      "machine://node-b/mnt/ro-models": { label: "RO Models", readOnly: true },
    },
  }
  const wireRemoteWithHostRo = templateToWire(remoteWithHostRoTemplate, "node-b", {
    normalizeNodeId,
    localCanonicalNodeId: LOCAL_CANONICAL,
  })
  assert.deepEqual(wireRemoteWithHostRo.workspaceRoots, ["/srv/app"])
  assert.equal(wireRemoteWithHostRo.machineWorkspaceRoots.length, 1)
  assert.equal(wireRemoteWithHostRo.machineWorkspaceRoots[0]!.nodeId, "")
  assert.equal(wireRemoteWithHostRo.machineWorkspaceRoots[0]!.path, "/mnt/ro-models")
  assert.equal(wireRemoteWithHostRo.machineWorkspaceRoots[0]!.readOnly, true)
  assert.deepEqual(templateFromWire(wireRemoteWithHostRo, "node-b", normalizeNodeId), remoteWithHostRoTemplate)
})
