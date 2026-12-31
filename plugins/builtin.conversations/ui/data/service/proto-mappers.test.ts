import assert from "node:assert/strict"
import test from "node:test"
import { create } from "@bufbuild/protobuf"
import {
  BlobRefSchema,
  ConversationEventItemSchema,
  ConversationFolderItemSchema,
  ConversationItemSchema,
  RoundSummarySchema,
} from "@vantaloom/contracts"

import { ArtifactBlobClient } from "./artifact-blob-client"
import { ConversationMutations } from "./conversation-mutations"
import { DirectoryStore } from "./directory-store"
import { ForkRecoveryClient } from "./fork-recovery-client"
import { formatRpcError,
  type ConversationServiceEnv,
  type LiveConvState,
  mapFolder,
  mapProtoEvent,
  mapRecord,
} from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

test("proto-mappers preserve numeric 0, automation flag, boolean isStreaming, and empty subscribers", () => {
  const item = create(ConversationItemSchema, {
    id: "c-1",
    title: "Test",
    preset: "nightly-sync",
    automation: true,
    sortOrder: 0n,
    forkStatus: "running",
    forkProgressPct: 0,
    subscribers: [],
    tags: [],
  })
  const rec = mapRecord(item)
  assert.equal(rec.sortOrder, 0)
  assert.equal(rec.forkProgressPct, 0)
  assert.equal(rec.automation, "nightly-sync")
  assert.deepEqual(rec.subscribers, [])
  assert.deepEqual(rec.tags, [])

  const folder = mapFolder(
    create(ConversationFolderItemSchema, {
      id: "f-1",
      name: "Zero Sort",
      sortOrder: 0,
    })
  )
  assert.equal(folder.sortOrder, 0)

  const ev = mapProtoEvent(
    create(ConversationEventItemSchema, {
      id: "ev-1",
      kind: "assistant",
      title: "Done",
      isStreaming: false,
      durationMs: 0n,
      payloadJson: JSON.stringify({ isStreaming: true }),
    })
  )
  assert.equal(ev.isStreaming, false)
  assert.equal(ev.durationMs, 0)
})

test("DirectoryStore clears tags when last tag is deleted and never lies ready when disconnected", () => {
  let live = false
  let phase: "connecting" | "error" = "connecting"
  const convStates = new Map<string, LiveConvState>()
  const env = {
    isLiveV3: () => live,
    connectionLoadPhase: () => phase,
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
    notifyWarning: () => {},
  } as unknown as ConversationServiceEnv

  const store = new DirectoryStore(env, convStates, () => {})
  assert.equal(store.listStatus(), "connecting")
  phase = "error"
  assert.equal(store.listStatus(), "error")

  live = true
  assert.deepEqual(store.tags(), [])
  store.applyFoldersAndTags([], ["alpha"])
  assert.deepEqual(store.tags(), ["alpha"])
  store.applyFoldersAndTags([], [])
  assert.deepEqual(store.tags(), [])
})

test("RoundWindowStore preserves 0 durationMs/realTokens, prunes eventPool, and does not cache [] on requestRoundEvents error", async () => {
  const errors: string[] = []
  const convStates = new Map<string, LiveConvState>()
  const env = {
    isLiveV3: () => true,
    connectionLoadPhase: () => "loading" as const,
    rpc: () => ({
      getConversation: async () => ({ conversation: undefined, queued: [] }),
      listRounds: async () => ({ rounds: [], running: false, runStartedAtUnixMs: 0n }),
      getRoundEvents: async () => {
        throw new Error("boom round events")
      },
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: (m: string) => errors.push(m),
    notifyWarning: (m: string) => errors.push(m),
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)

  const st = roundStore.ensureState("c-prune")
  const slice1 = roundStore.materializeRoundSlice(
    st,
    create(RoundSummarySchema, {
      roundId: "r-1",
      roundIndex: 0,
      leadEvent: create(ConversationEventItemSchema, { id: "r-1", kind: "user", title: "Q1", rev: 1n }),
      midEventCount: 3,
      durationMs: 0n,
      totalTokens: 0n,
    })
  )
  const skel = slice1.events[1]!
  assert.equal(skel.kind, "roundgroup")
  assert.equal(skel.durationMs, 0)
  assert.equal(skel.realTokens, 0)

  st.roundSlices = [slice1]
  roundStore.requestRoundEvents("c-prune", "r-1")
  await new Promise((r) => setTimeout(r, 15))
  assert.equal(st.expandedRounds.has("r-1"), false)
  assert.equal(errors.includes("boom round events"), true)

  const slice2 = roundStore.materializeRoundSlice(
    st,
    create(RoundSummarySchema, {
      roundId: "r-2",
      roundIndex: 1,
      leadEvent: create(ConversationEventItemSchema, { id: "r-2", kind: "user", title: "Q2", rev: 1n }),
    })
  )
  st.roundSlices = [slice2]
  st.expandedRounds.set("r-1", [{ id: "inner-1", kind: "tool", title: "t" }])
  roundStore.pruneEventPool(st)
  assert.equal(st.eventPool.has("r-1"), false)
  assert.equal(st.expandedRounds.has("r-1"), false)
  assert.equal(st.eventPool.has("r-2"), true)
})

test("TurnController restores nudged queued prompt on RPC failure and Fork/Artifact clients fail fast", async () => {
  const errors: string[] = []
  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => ({
      nudgeQueuedMessage: async () => {
        throw new Error("nudge failed")
      },
      forkConversation: async () => {
        throw new Error("connect fork failure")
      },
      listArtifacts: async () => {
        throw new Error("list artifacts transient error")
      },
      getArtifact: async () => {
        throw new Error("get artifact error")
      },
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: (m: string) => errors.push(m),
    notifyWarning: (m: string) => errors.push(m),
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  const forkClient = new ForkRecoveryClient(env, convStates, dirStore, roundStore)
  const artifactClient = new ArtifactBlobClient(env, convStates)

  dirStore.upsertDirRecord({ id: "c-live", title: "Live", machine: "node-7", runtime: "claude-code" })
  const st = roundStore.ensureState("c-live")
  st.queued = [
    { id: "q-1", content: "first", kind: "scheduled" },
    { id: "q-2", content: "second", kind: "scheduled" },
  ]

  turnCtrl.nudge("c-live", "q-1")
  assert.equal(st.queued.length, 1)
  await new Promise((r) => setTimeout(r, 20))
  assert.deepEqual(st.queued, [
    { id: "q-1", content: "first", kind: "scheduled" },
    { id: "q-2", content: "second", kind: "scheduled" },
  ])
  assert.equal(errors.includes("nudge failed"), true)

  await assert.rejects(() => forkClient.forkConversation("c-live"), /connect fork failure/)
  await assert.rejects(() => artifactClient.readShellOutput("unknown-cmd", {}), /unknown-cmd/)

  const contentPending = artifactClient.artifactContent("art-1", "c-live")
  assert.equal(contentPending.loading, true)
  await new Promise((r) => setTimeout(r, 20))
  const contentAfterErr = artifactClient.artifactContent("art-1", "c-live")
  assert.equal(contentAfterErr.text, undefined)
  assert.equal(contentAfterErr.error, "get artifact error")
})

test("TurnController stop() aborts in-flight send(), preserves monotonic roundIndex when hasEarlier is true, and ConversationMutations clears undefined optional fields", async () => {
  let resolveSend!: (val: unknown) => void
  let startTurnCalls = 0
  let stopRunCalls = 0
  let lastUpdateReq: Record<string, unknown> | undefined
  const artifactHeaders: Array<Record<string, string> | undefined> = []

  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => ({
      getConversation: async () => ({ conversation: undefined, queued: [] }),
      listRounds: async () => ({ rounds: [], running: false, runStartedAtUnixMs: 0n }),
      sendMessage: () =>
        new Promise((resolve) => {
          resolveSend = resolve
        }),
      stopConversationRun: async () => {
        stopRunCalls += 1
        return {}
      },
      updateConversation: async (req: Record<string, unknown>) => {
        lastUpdateReq = req
        return {}
      },
      listArtifacts: async (_req: unknown, opts?: { headers?: Record<string, string> }) => {
        artifactHeaders.push(opts?.headers)
        return { items: [] }
      },
      getArtifact: async (_req: unknown, opts?: { headers?: Record<string, string> }) => {
        artifactHeaders.push(opts?.headers)
        return { text: "remote-art" }
      },
    }),
    acpRpc: () => ({
      startTurn: async () => {
        startTurnCalls += 1
        return {}
      },
      cancelTurn: async () => ({}),
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
    notifyWarning: () => {},
  } as unknown as ConversationServiceEnv

  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  const mutations = new ConversationMutations(env, convStates, dirStore, roundStore, turnCtrl)
  const artifactClient = new ArtifactBlobClient(env, convStates, dirStore)

  dirStore.upsertDirRecord({
    id: "c-race",
    title: "Race",
    machine: "node-9",
    runtime: "claude-code",
    branch: "feat/old",
    activeEffort: "xhigh",
  })
  const st = roundStore.ensureState("c-race")
  st.hasEarlier = true
  st.roundSlices = [
    {
      roundId: "r-200",
      roundIndex: 200,
      events: [{ id: "r-200", kind: "user", title: "Old" }],
    },
  ]

  // 1) roundIndex monotonic calculation when hasEarlier === true
  roundStore.mergeLiveEventIntoState(st, { id: "r-201", kind: "user", title: "Live user" }, false)
  assert.equal(st.roundSlices[st.roundSlices.length - 1]?.roundIndex, 201)

  // 2) send() followed by stop() while sendMessage is in flight
  turnCtrl.send("c-race", "Hello world")
  assert.equal(st.roundSlices[st.roundSlices.length - 1]?.roundIndex, 202)
  await new Promise((r) => setTimeout(r, 5))
  turnCtrl.stop("c-race")
  assert.equal(st.running, false)

  resolveSend({
    conversation: create(ConversationItemSchema, {
      id: "c-race",
      title: "Race",
      nodeId: "old-creator-alias",
      running: true,
    }),
  })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(startTurnCalls, 0)
  assert.equal(st.running, false)
  assert.equal(stopRunCalls >= 2, true)

  // 3) ConversationMutations.update clears optional fields when undefined is passed in patch
  mutations.update("c-race", { branch: undefined, activeEffort: undefined })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(lastUpdateReq?.branch, "")
  assert.equal(lastUpdateReq?.activeEffort, "")

  // 4) ArtifactBlobClient forwards X-Vantaloom-Node-Id for remote conversation
  artifactClient.artifacts("c-race")
  artifactClient.artifactContent("art-9", "c-race")
  await new Promise((r) => setTimeout(r, 20))
  assert.deepEqual(artifactHeaders, [
    { "X-Vantaloom-Node-Id": "node-9" },
    { "X-Vantaloom-Node-Id": "node-9" },
  ])
})

test("formatRpcError keeps only the innermost reason", () => {
  assert.equal(
    formatRpcError(new Error("[internal] acp rpc error -32603: pi compact: Nothing to compact (session too small)")),
    "pi compact: Nothing to compact (session too small)"
  )
  assert.equal(
    formatRpcError(new Error("[failed_precondition] internal: 这个会话没有可用的网关模型：先在会话的「可用模型」里选上")),
    "这个会话没有可用的网关模型：先在会话的「可用模型」里选上"
  )
  assert.equal(formatRpcError(new Error("上游模型服务响应异常")), "上游模型服务响应异常")
  // A reason that merely starts with a status-like word is not a prefix (no ": ").
  assert.equal(formatRpcError(new Error("internal error in the agent")), "internal error in the agent")
  assert.equal(formatRpcError("[unavailable] "), "[unavailable]")
})

test("L65: temporary fields map through and are absent on ordinary conversations", () => {
  const temp = mapRecord(
    create(ConversationItemSchema, {
      id: "t",
      title: "T",
      temporary: true,
      createdAtUnixMs: 1000n,
      lastUserPromptAtUnixMs: 5000n,
      temporarySinceUnixMs: 1000n,
      temporaryCleanupError: "terminals: pwsh",
    })
  )
  assert.equal(temp.temporary, true)
  assert.equal(temp.lastUserPromptAt, 5000)
  assert.equal(temp.temporarySince, 1000)
  assert.equal(temp.temporaryCleanupError, "terminals: pwsh")

  const plain = mapRecord(create(ConversationItemSchema, { id: "p", title: "P", createdAtUnixMs: 1000n }))
  assert.equal(plain.temporary, undefined)
  assert.equal(plain.lastUserPromptAt, undefined)
  assert.equal(plain.temporarySince, undefined)
  assert.equal(plain.temporaryCleanupError, undefined)
})

test("L90: mapProtoEvent suppresses duplicate detail on legacy imported assistant events", () => {
  const inlineDup = mapProtoEvent(
    create(ConversationEventItemSchema, {
      id: "imp-a1",
      kind: "assistant",
      title: "回复全文只显示一次",
      detail: "回复全文只显示一次",
    })
  )
  assert.equal(inlineDup.title, "回复全文只显示一次")
  assert.equal(inlineDup.detail, undefined)

  const longTitle = "长段智能体回复\n".repeat(350)
  const blobDup = mapProtoEvent(
    create(ConversationEventItemSchema, {
      id: "imp-a2",
      kind: "assistant",
      title: longTitle,
      detailBlob: create(BlobRefSchema, {
        blobId: "p0000:1",
        byteLength: BigInt(new TextEncoder().encode(longTitle).length),
        inlinePreview: longTitle.slice(0, 120),
        truncated: true,
      }),
    })
  )
  assert.equal(blobDup.title, longTitle)
  assert.equal(blobDup.detail, undefined)

  const distinct = mapProtoEvent(
    create(ConversationEventItemSchema, {
      id: "live-a3",
      kind: "assistant",
      title: "主回复",
      detail: "额外说明",
    })
  )
  assert.equal(distinct.detail, "额外说明")
})
