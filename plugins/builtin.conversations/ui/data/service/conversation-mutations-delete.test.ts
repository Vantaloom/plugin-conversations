// 删除会话：宿主先停掉会话的一切（closeSession），停不下来就不删；删文件夹失败的原因原样给用户看；子代理在调用方关掉之后再删。

import assert from "node:assert/strict"
import test from "node:test"

import type { ConversationDeleteGuard } from "../../modules/conversation-data/extension-points"
import { ConversationMutations, runDeleteGuards } from "./conversation-mutations"
import { DirectoryStore } from "./directory-store"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

type Call = { method: "closeSession" | "deleteConversation"; id: string; keepFilesInUse?: boolean }

function setup(opts: {
  closeSession?: (id: string) => Promise<unknown>
  deleteConversation?: (id: string) => Promise<unknown>
  guards?: readonly ConversationDeleteGuard[]
}) {
  const errors: string[] = []
  const warnings: string[] = []
  const calls: Call[] = []
  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => ({
      deleteConversation: async (req: { conversationId: string; keepFilesInUse: boolean }) => {
        calls.push({ method: "deleteConversation", id: req.conversationId, keepFilesInUse: req.keepFilesInUse })
        return (await opts.deleteConversation?.(req.conversationId)) ?? { deleted: true }
      },
    }),
    acpRpc: () => ({
      closeSession: async (req: { conversationId: string }) => {
        calls.push({ method: "closeSession", id: req.conversationId })
        return (await opts.closeSession?.(req.conversationId)) ?? { closed: true }
      },
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: (m: string) => errors.push(m),
    notifyWarning: (m: string) => warnings.push(m),
    deleteGuards: () => opts.guards ?? [],
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  const mutations = new ConversationMutations(env, convStates, dirStore, roundStore, turnCtrl)
  dirStore.upsertDirRecord({ id: "c-1", title: "主会话", machine: "local", runtime: "vantaloom" })
  return { mutations, dirStore, turnCtrl, calls, errors, warnings }
}

async function settled(turnCtrl: TurnController, ids: string[]): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (ids.every((id) => turnCtrl.pendingWriteCount(id) === 0)) return
    await new Promise((r) => setTimeout(r, 5))
  }
  throw new Error("the delete never settled")
}

test("a close that fails stops the delete: nothing is deleted, the conversation comes back, the reason is shown", async () => {
  const reason =
    "[failed_precondition] close conversation c-1: 1 command(s) still running 10s after they were stopped: sh-3 `npm run dev` (开发服务器)"
  const { mutations, dirStore, turnCtrl, calls, errors } = setup({
    closeSession: async () => {
      throw new Error(reason)
    },
  })

  mutations.deleteConversation("c-1")
  assert.equal(dirStore.getById("c-1"), undefined, "removed from the list right away")
  await settled(turnCtrl, ["c-1"])

  assert.deepEqual(calls, [{ method: "closeSession", id: "c-1" }], "DeleteConversation must not run after a failed close")
  assert.ok(dirStore.getById("c-1"), "the conversation is back in the list")
  assert.equal(errors.length, 1)
  // The reason as the backend wrote it, without the transport's "[code] " prefix (formatRpcError).
  assert.ok(
    errors[0]?.startsWith("删除会话失败：") && errors[0].includes(reason.replace(/^\[[a-z_]+\]\s*/, "")) && !errors[0].includes("]"),
    `the reason is shown as is: ${errors[0]}`
  )
})

test("a folder that cannot be removed fails the delete visibly with the backend's own error", async () => {
  const reason =
    "[internal] delete conversation files: internal: unlinkat C:/Users/u/.vantaloom-v3-dev/sessions/c-1/scratchpad: The process cannot access the file because it is being used by another process."
  const { mutations, dirStore, turnCtrl, calls, errors } = setup({
    deleteConversation: async () => {
      throw new Error(reason)
    },
  })

  mutations.deleteConversation("c-1")
  await settled(turnCtrl, ["c-1"])

  assert.deepEqual(calls, [
    { method: "closeSession", id: "c-1" },
    { method: "deleteConversation", id: "c-1", keepFilesInUse: false },
  ])
  assert.ok(dirStore.getById("c-1"), "the conversation is back in the list")
  assert.equal(errors.length, 1)
  // The reason as the backend wrote it, without the transport's "[code] " prefix (formatRpcError).
  assert.ok(
    errors[0]?.startsWith("删除会话失败：") && errors[0].includes(reason.replace(/^\[[a-z_]+\]\s*/, "")) && !errors[0].includes("]"),
    `the reason is shown as is: ${errors[0]}`
  )
})

test("a caller that fails to delete keeps its sub-agents", async () => {
  const { mutations, dirStore, turnCtrl, calls, errors } = setup({
    deleteConversation: async (id) => {
      if (id === "c-1") throw new Error("[internal] delete conversation files: being used by another process")
      return { deleted: true }
    },
  })
  dirStore.upsertDirRecord({ id: "c-2", title: "子代理", machine: "local", runtime: "vantaloom", parentConversationId: "c-1" })

  mutations.deleteConversation("c-1")
  await settled(turnCtrl, ["c-1", "c-2"])

  assert.equal(errors.length, 1)
  assert.ok(dirStore.getById("c-1"), "the caller is back in the list")
  assert.ok(dirStore.getById("c-2"), "its sub-agent was not deleted")
  assert.ok(!calls.some((c) => c.id === "c-2"), JSON.stringify(calls))
})

test("sub-agents are deleted after their caller was closed", async () => {
  const { mutations, dirStore, turnCtrl, calls, errors } = setup({})
  dirStore.upsertDirRecord({ id: "c-2", title: "子代理", machine: "local", runtime: "vantaloom", parentConversationId: "c-1" })

  mutations.deleteConversation("c-1")
  await settled(turnCtrl, ["c-1", "c-2"])

  assert.deepEqual(errors, [])
  const at = (method: Call["method"], id: string) => calls.findIndex((c) => c.method === method && c.id === id)
  assert.ok(at("closeSession", "c-1") >= 0 && at("closeSession", "c-1") < at("closeSession", "c-2"), JSON.stringify(calls))
  assert.ok(at("closeSession", "c-2") < at("deleteConversation", "c-2"), JSON.stringify(calls))
  assert.ok(at("deleteConversation", "c-1") >= 0, JSON.stringify(calls))
  assert.equal(dirStore.getById("c-1"), undefined)
  assert.equal(dirStore.getById("c-2"), undefined)
})

// L62: a conversation with terminals asks first. Cancel = nothing happens; the answer decides whether files its surviving
// terminals hold are kept (and the user is told what stayed).
test("a delete guard that asks: cancel keeps everything, an answer deletes with its plan", async () => {
  let answer: (plan: { keepFilesInUse?: boolean } | null) => void = () => {}
  const guard: ConversationDeleteGuard = {
    id: "terminals",
    beforeDelete: () => new Promise((resolve) => (answer = resolve)),
  }
  const { mutations, dirStore, turnCtrl, calls, errors } = setup({ guards: [guard] })

  mutations.deleteConversation("c-1")
  assert.ok(dirStore.getById("c-1"), "still listed while the user is asked")
  answer(null)
  await new Promise((r) => setTimeout(r, 5))
  await settled(turnCtrl, ["c-1"])
  assert.deepEqual(calls, [], "cancelled: nothing closed, nothing deleted")
  assert.ok(dirStore.getById("c-1"))

  mutations.deleteConversation("c-1")
  answer({ keepFilesInUse: true })
  await new Promise((r) => setTimeout(r, 5))
  await settled(turnCtrl, ["c-1"])
  assert.deepEqual(calls, [
    { method: "closeSession", id: "c-1" },
    { method: "deleteConversation", id: "c-1", keepFilesInUse: true },
  ])
  assert.equal(dirStore.getById("c-1"), undefined)
  assert.deepEqual(errors, [])
})

test("files a surviving terminal still holds are reported, not left silently", async () => {
  const held = "C:/Users/u/.vantaloom-v3-dev/session-files/sessions/ab/c-1/scratchpad"
  const { mutations, turnCtrl, warnings, errors } = setup({
    guards: [{ id: "terminals", beforeDelete: () => ({ keepFilesInUse: true }) }],
    deleteConversation: async () => ({ deleted: true, keptPaths: [held] }),
  })
  mutations.deleteConversation("c-1")
  await settled(turnCtrl, ["c-1"])
  assert.deepEqual(errors, [])
  assert.equal(warnings.length, 1)
  assert.ok(warnings[0]!.includes(held), warnings[0])
})

test("runDeleteGuards: synchronous when no guard asks, null when any says no, plans merged", async () => {
  assert.deepEqual(runDeleteGuards([], "c"), {})
  assert.deepEqual(runDeleteGuards([{ id: "a", beforeDelete: () => ({}) }], "c"), { keepFilesInUse: false })
  assert.equal(runDeleteGuards([{ id: "a", beforeDelete: () => null }], "c"), null)
  const merged = await runDeleteGuards(
    [
      { id: "b", order: 20, beforeDelete: () => ({ keepFilesInUse: false }) },
      { id: "a", order: 10, beforeDelete: async () => ({ keepFilesInUse: true }) },
    ],
    "c"
  )
  assert.deepEqual(merged, { keepFilesInUse: true })
  assert.equal(
    await runDeleteGuards([{ id: "a", beforeDelete: async () => ({}) }, { id: "b", beforeDelete: () => null }], "c"),
    null
  )
})

// L58: deleting a project's sessions one by one waits for each delete: the result says whether it was deleted.
test("deleteConversation resolves true when deleted, false when the close fails or a guard cancels", async () => {
  const ok = setup({})
  assert.equal(await ok.mutations.deleteConversation("c-1"), true)

  const failing = setup({
    closeSession: async () => {
      throw new Error("[failed_precondition] still running")
    },
  })
  assert.equal(await failing.mutations.deleteConversation("c-1"), false)
  assert.ok(failing.dirStore.getById("c-1"), "the conversation is back in the list")

  const cancelled = setup({ guards: [{ id: "ask", beforeDelete: () => Promise.resolve(null) }] })
  assert.equal(await cancelled.mutations.deleteConversation("c-1"), false)
  assert.deepEqual(cancelled.calls, [], "a cancelled guard deletes nothing")
})
