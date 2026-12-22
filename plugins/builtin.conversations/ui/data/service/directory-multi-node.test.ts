import assert from "node:assert/strict"
import test from "node:test"
import { create } from "@bufbuild/protobuf"
import {
  ConversationDeltaKind,
  ConversationFolderItemSchema,
  ConversationItemSchema,
  MachinePathSchema,
} from "@vantaloom/contracts"

import { ArtifactBlobClient } from "./artifact-blob-client"
import { ConversationWatcher } from "./conversation-watcher"
import { DirectoryStore } from "./directory-store"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

function deferred<T>() {
  let resolve!: (val: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

test("DirectoryStore fans out across online nodes, marks local ready without waiting on slow peers, retains offline records, and reconciles on reconnect", async () => {
  const canonicalSelf = "node-self-01"
  let onlineRemotes = ["node-peer-a", "node-peer-b"]
  const goneMachines = new Set<string>()
  const convStates = new Map<string, LiveConvState>()
  const slowPeerB = deferred<{ items: ReturnType<typeof create<typeof ConversationItemSchema>>[]; folders: never[]; tags: never[] }>()
  let peerAFail = false
  let peerAItems = [
    create(ConversationItemSchema, {
      id: "c-peer-a1",
      title: "Peer A Session 1",
      nodeId: "local", // Stored as "local" on peer A's own DB -> must stamp machine: "node-peer-a"!
      unread: true,
      updatedAtUnixMs: 200n,
      accessibleMachineIds: ["node-peer-b"],
      remoteWorkspaces: [
        create(MachinePathSchema, { nodeId: "node-peer-b", path: "/srv/data", readOnly: true }),
      ],
      parentNodeId: canonicalSelf,
    }),
    create(ConversationItemSchema, {
      id: "c-peer-a2",
      title: "Peer A Session 2",
      nodeId: "",
      updatedAtUnixMs: 150n,
    }),
  ]

  const markReadHeaders: Array<string | undefined> = []
  const getConvHeaders: Array<string | undefined> = []

  const normalizeNodeId = (id?: string): string => {
    const clean = id?.trim() || ""
    if (!clean || clean === "local" || clean === canonicalSelf) return "local"
    return clean
  }

  const env = {
    isLiveV3: () => true,
    connectionLoadPhase: () => "loading" as const,
    normalizeNodeId,
    onlineRemoteNodeIds: () => onlineRemotes,
    machineGone: (nodeId: string) => goneMachines.has(nodeId),
    rpc: () => ({
      listConversations: async (_req: unknown, opts?: { headers?: Record<string, string> }) => {
        const target = opts?.headers?.["X-Vantaloom-Node-Id"] ?? "local"
        if (target === "local") {
          return {
            items: [
              create(ConversationItemSchema, {
                id: "c-local-1",
                title: "Local Session",
                nodeId: canonicalSelf, // Stamped with local canonical ID -> machine must normalize to undefined!
                unread: true,
                updatedAtUnixMs: 300n,
              }),
            ],
            folders: [create(ConversationFolderItemSchema, { id: "f-local", name: "Local Folder", sortOrder: 1 })],
            tags: ["local-tag"],
          }
        }
        if (target === "node-peer-a") {
          if (peerAFail) throw new Error("peer A unreachable")
          return { items: peerAItems, folders: [], tags: [] }
        }
        if (target === "node-peer-b") {
          return slowPeerB.promise
        }
        return { items: [], folders: [], tags: [] }
      },
      getConversation: async (req: { conversationId: string }, opts?: { headers?: Record<string, string> }) => {
        getConvHeaders.push(opts?.headers?.["X-Vantaloom-Node-Id"])
        if (req.conversationId === "c-deep-remote") {
          return {
            conversation: create(ConversationItemSchema, {
              id: "c-deep-remote",
              title: "Lazy Deep Linked Remote",
              nodeId: "local",
              updatedAtUnixMs: 500n,
            }),
            queued: [],
          }
        }
        return { conversation: undefined, queued: [] }
      },
      markAllConversationsRead: async (_req: unknown, opts?: { headers?: Record<string, string> }) => {
        markReadHeaders.push(opts?.headers?.["X-Vantaloom-Node-Id"] ?? "local")
        return {}
      },
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
    notifyWarning: () => {},
  } as unknown as ConversationServiceEnv

  const dirStore = new DirectoryStore(env, convStates, () => {})

  let onReadyCalledWhilePeerBPending = false
  const bootPromise = dirStore.bootstrapDirectory(() => {
    onReadyCalledWhilePeerBPending = true
  })

  // Flush microtasks: local & peer A settle while peer B is still hanging!
  for (let i = 0; i < 10; i++) await Promise.resolve()

  assert.equal(dirStore.listStatus(), "ready")
  assert.equal(onReadyCalledWhilePeerBPending, true)

  const initialIds = dirStore.list().map((r) => r.id)
  assert.deepEqual(initialIds, ["c-local-1", "c-peer-a1", "c-peer-a2"])

  const localRec = dirStore.getById("c-local-1")!
  assert.equal(localRec.machine, undefined, "canonical local nodeId normalizes to undefined machine")

  const peerARec = dirStore.getById("c-peer-a1")!
  assert.equal(peerARec.machine, "node-peer-a", "remote item with local/empty nodeId is stamped with sourceNodeId")
  assert.deepEqual(peerARec.accessibleMachineIds, ["node-peer-b"])
  assert.deepEqual(peerARec.remoteWorkspaces, [{ nodeId: "node-peer-b", path: "/srv/data", readOnly: true }])
  assert.equal(peerARec.parentNodeId, canonicalSelf)

  // Unblock slow peer B and finish bootstrap
  slowPeerB.resolve({
    items: [
      create(ConversationItemSchema, {
        id: "c-peer-b1",
        title: "Peer B Session",
        nodeId: "node-peer-b",
        updatedAtUnixMs: 250n,
      }),
    ],
    folders: [],
    tags: [],
  })
  await bootPromise
  assert.deepEqual(
    dirStore.list().map((r) => r.id),
    ["c-local-1", "c-peer-b1", "c-peer-a1", "c-peer-a2"]
  )

  // Peer A goes temporarily offline and local refreshes (or peer A refresh fails):
  // Peer A's last-known records MUST be retained so InboxState.pruneMuted never wipes muted IDs!
  onlineRemotes = ["node-peer-b"]
  peerAFail = true
  await dirStore.bootstrapDirectory()
  assert.ok(dirStore.getById("c-peer-a1"), "offline remote record c-peer-a1 retained")
  assert.ok(dirStore.getById("c-peer-a2"), "offline remote record c-peer-a2 retained")

  // Peer A reconnects after c-peer-a2 was deleted while offline -> refresh reconciles stale record!
  onlineRemotes = ["node-peer-a", "node-peer-b"]
  peerAFail = false
  peerAItems = [peerAItems[0]!]
  await dirStore.refreshNodeDirectory("node-peer-a", { applyFoldersAndTags: false })
  assert.ok(dirStore.getById("c-peer-a1"))
  assert.equal(dirStore.getById("c-peer-a2"), undefined, "deleted record pruned upon reconnect reconciliation")

  // ensureRemoteConversationSummary lazy-fetches and stamps remote machine
  const lazyRec = await dirStore.ensureRemoteConversationSummary("node-peer-c", "c-deep-remote")
  assert.equal(lazyRec?.title, "Lazy Deep Linked Remote")
  assert.equal(lazyRec?.machine, "node-peer-c")
  assert.deepEqual(getConvHeaders, ["node-peer-c"])

  // markAllRead fans out across every node with unread records
  dirStore.markAllRead()
  for (let i = 0; i < 6; i++) await Promise.resolve()
  assert.deepEqual(markReadHeaders.sort(), ["local", "node-peer-a"])

  // Remote FOLDERS_UPDATED delta must NEVER overwrite local folders/tags, and side:<parentId> inherits parent machine
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  const artifactClient = new ArtifactBlobClient(env, convStates, dirStore)
  const watcher = new ConversationWatcher(env, convStates, dirStore, roundStore, turnCtrl, artifactClient)

  watcher.handleWatchDelta(
    {
      kind: ConversationDeltaKind.FOLDERS_UPDATED,
      conversationId: "",
      queueRevision: 0n,
      queued: [],
      folders: [create(ConversationFolderItemSchema, { id: "f-remote-clobber", name: "Clobber", sortOrder: 1 })],
      tags: ["remote-clobber"],
    },
    "node-peer-a"
  )
  assert.deepEqual(
    dirStore.folders().map((f) => f.id),
    ["f-local"]
  )
  assert.deepEqual(dirStore.tags(), ["local-tag"])

  const sideState = roundStore.ensureState("side:c-peer-a1")
  assert.equal(sideState.record.machine, "node-peer-a", "side:<parentId> inherits parent conversation machine")

  // 解除配对：那台机器的会话去掉，别的留着；重新配对后再列出来
  goneMachines.add("node-peer-a")
  dirStore.forgetGoneMachines()
  assert.deepEqual(dirStore.list().map((r) => r.id).sort(), ["c-deep-remote", "c-local-1", "c-peer-b1"])
  assert.equal(convStates.has("c-peer-a1"), false)
  goneMachines.clear()
  await dirStore.refreshNodeDirectory("node-peer-a", { applyFoldersAndTags: false })
  assert.ok(dirStore.getById("c-peer-a1"))
})

test("H-07: DirectoryStore preserves live watchConversations upserts and removals that arrive while listConversations is in flight", async () => {
  const convStates = new Map<string, LiveConvState>()
  const inflightList = deferred<{
    items: ReturnType<typeof create<typeof ConversationItemSchema>>[]
    folders: ReturnType<typeof create<typeof ConversationFolderItemSchema>>[]
    tags: string[]
  }>()

  const env = {
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    normalizeNodeId: (id?: string) => (!id || id.trim() === "" || id === "local" ? "local" : id.trim()),
    rpc: () => ({
      listConversations: () => inflightList.promise,
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
    notifyWarning: () => {},
  } as unknown as ConversationServiceEnv

  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  const artifactClient = new ArtifactBlobClient(env, convStates, dirStore)
  const watcher = new ConversationWatcher(env, convStates, dirStore, roundStore, turnCtrl, artifactClient)

  // Seed initial known record prior to refresh
  dirStore.upsertDirRecord({
    id: "c-doomed",
    title: "To Be Deleted",
    updatedAt: 100,
  })

  // Start refreshNodeDirectory("local") — listConversations is now in flight!
  const refreshPromise = dirStore.refreshNodeDirectory("local", { applyFoldersAndTags: true })

  // While listConversations is in flight, watchConversations delivers:
  // 1) A brand-new conversation "c-live-new" not in the server's earlier list snapshot
  watcher.handleWatchDelta(
    {
      kind: ConversationDeltaKind.CONVERSATION_UPSERT,
      conversationId: "c-live-new",
      conversation: create(ConversationItemSchema, {
        id: "c-live-new",
        title: "Created During List",
        updatedAtUnixMs: 500n,
      }),
      queueRevision: 0n,
      queued: [],
      folders: [],
      tags: [],
    },
    "local"
  )
  // 2) A newer title/timestamp update on "c-existing"
  watcher.handleWatchDelta(
    {
      kind: ConversationDeltaKind.CONVERSATION_UPSERT,
      conversationId: "c-existing",
      conversation: create(ConversationItemSchema, {
        id: "c-existing",
        title: "Fresh Watch Title",
        running: true,
        updatedAtUnixMs: 400n,
      }),
      queueRevision: 0n,
      queued: [],
      folders: [],
      tags: [],
    },
    "local"
  )
  // 3) A removal of "c-doomed"
  watcher.handleWatchDelta(
    {
      kind: ConversationDeltaKind.CONVERSATION_REMOVE,
      conversationId: "c-doomed",
      queueRevision: 0n,
      queued: [],
      folders: [],
      tags: [],
    },
    "local"
  )

  // Now the older stale listConversations snapshot arrives from the wire
  inflightList.resolve({
    items: [
      create(ConversationItemSchema, {
        id: "c-existing",
        title: "Stale List Title",
        running: false,
        updatedAtUnixMs: 200n,
      }),
      create(ConversationItemSchema, {
        id: "c-doomed",
        title: "Zombie Resurrected?",
        updatedAtUnixMs: 100n,
      }),
      create(ConversationItemSchema, {
        id: "c-older",
        title: "Older Unchanged Session",
        updatedAtUnixMs: 50n,
      }),
    ],
    folders: [],
    tags: [],
  })

  await refreshPromise

  assert.ok(dirStore.getById("c-live-new"), "brand-new watch upsert during listConversations is preserved")
  assert.equal(dirStore.getById("c-live-new")?.title, "Created During List")
  assert.equal(dirStore.getById("c-existing")?.title, "Fresh Watch Title", "newer watch upsert is not overwritten by stale list")
  assert.equal(dirStore.getById("c-existing")?.running, true)
  assert.equal(dirStore.getById("c-doomed"), undefined, "watch removal during listConversations is not resurrected")
  assert.equal(dirStore.getById("c-older")?.title, "Older Unchanged Session")
})
