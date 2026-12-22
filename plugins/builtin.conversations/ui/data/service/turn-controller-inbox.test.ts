// 收件箱的撤回与「立即发送」：只动那一条、附件跟着它自己走。

import assert from "node:assert/strict"
import test from "node:test"
import { create } from "@bufbuild/protobuf"
import {
  ConversationAttachmentSchema,
  ConversationEventItemSchema,
  ImageDimensionsSchema,
  QueuedPromptItemSchema,
} from "@vantaloom/contracts"

import { DirectoryStore } from "./directory-store"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

function attachment(name: string, label: string) {
  return create(ConversationAttachmentSchema, {
    id: `att-${label}`,
    name,
    mimeType: "image/png",
    byteLength: 2048n,
    localPath: `C:/sessions/c-1/scratchpad/downloads/${name}`,
    label,
    imageDimensions: create(ImageDimensionsSchema, { width: 640, height: 480 }),
  })
}

function setup(rpc: Record<string, unknown>, acp: Record<string, unknown> = {}) {
  const errors: string[] = []
  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => rpc,
    acpRpc: () => ({ refreshInbox: async () => ({}), ...acp }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: (m: string) => errors.push(m),
    notifyWarning: (m: string) => errors.push(m),
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  dirStore.upsertDirRecord({ id: "c-1", title: "Inbox", machine: "local", runtime: "vantaloom" })
  return { turnCtrl, st: roundStore.ensureState("c-1"), errors }
}

test("retract takes only that item (the others keep their attachments) and says whether it got it", async () => {
  const takes: Array<{ ids: string[]; recordEvents: boolean }> = []
  let queueRewrites = 0
  const kept = create(QueuedPromptItemSchema, { id: "q-2", content: "later [pic_1]", kind: "scheduled", attachments: [attachment("b.png", "pic_1")] })
  let delivered = false
  const { turnCtrl, st, errors } = setup({
    takeQueuedPrompts: async (req: { ids: string[]; recordEvents: boolean }) => {
      takes.push({ ids: [...req.ids], recordEvents: req.recordEvents })
      const taken = delivered ? [] : [create(QueuedPromptItemSchema, { id: req.ids[0], content: "x", kind: "interjection" })]
      return { taken, queued: [kept], queueRevision: 7n }
    },
    setPromptQueue: async () => {
      queueRewrites += 1
      return { queued: [], queueRevision: 8n }
    },
  })
  st.queued = [
    { id: "q-1", content: "nevermind", kind: "interjection" },
    { id: "q-2", content: "later [pic_1]", kind: "scheduled", attachments: [{ kind: "image", name: "b.png", mimeType: "image/png", label: "pic_1", path: "C:/x/b.png" }] },
  ]

  assert.equal(await turnCtrl.retractQueued("c-1", "q-1"), true)
  assert.deepEqual(takes, [{ ids: ["q-1"], recordEvents: false }])
  assert.equal(queueRewrites, 0, "retract must not rewrite the whole queue (that dropped the other items' attachments)")
  assert.equal(st.queued.length, 1)
  assert.equal(st.queued[0]?.attachments?.[0]?.label, "pic_1")

  // The agent read it a moment earlier: nothing taken, so the caller keeps its attachments.
  delivered = true
  st.queued = [{ id: "q-3", content: "too late", kind: "interjection" }, ...st.queued]
  assert.equal(await turnCtrl.retractQueued("c-1", "q-3"), false)
  assert.deepEqual(errors, [])
})

// UX 7（agy-fixes-should.md §3）：交出去的插话不能还挂在流底当「未读」。
test("a queue update pushed while the interjection's write is out is applied once the write ends", async () => {
  const q1 = create(QueuedPromptItemSchema, { id: "q-1", content: "also check X", kind: "interjection" })
  let ctrl: TurnController | undefined
  const { turnCtrl, st } = setup(
    { appendQueuedPrompt: async () => ({ queued: [q1], queueRevision: 5n }) },
    {
      // The turn was just ending: the host hands the item over inside RefreshInbox, its empty-queue push lands
      // while this write is still out.
      refreshInbox: async () => {
        ctrl!.acceptQueueSnapshot("c-1", 6n, [])
        assert.equal(st.queued.length, 1, "held while the write is out (the optimistic state is not settled yet)")
        return {}
      },
    }
  )
  ctrl = turnCtrl
  st.running = true
  turnCtrl.send("c-1", "also check X")
  assert.equal(st.queued[0]?.id.startsWith("pending-"), true)
  await new Promise((r) => setTimeout(r, 30))
  assert.deepEqual(st.queued, [], "the handed-over interjection must not stay as an unread row")
  assert.equal(st.queueRevision, 6n)
})

test("queue snapshots never go back: an older push neither overwrites nor brings back a retracted item", async () => {
  const kept = create(QueuedPromptItemSchema, { id: "q-2", content: "later", kind: "scheduled" })
  let ctrl: TurnController | undefined
  const { turnCtrl, st } = setup({
    takeQueuedPrompts: async () => {
      // The push of an earlier change (still listing q-1) arrives while the retract is out.
      ctrl!.acceptQueueSnapshot("c-1", 7n, [create(QueuedPromptItemSchema, { id: "q-1", content: "nevermind", kind: "interjection" }), kept])
      return { taken: [create(QueuedPromptItemSchema, { id: "q-1", content: "nevermind", kind: "interjection" })], queued: [kept], queueRevision: 8n }
    },
  })
  ctrl = turnCtrl
  st.queueRevision = 6n
  st.queued = [
    { id: "q-1", content: "nevermind", kind: "interjection" },
    { id: "q-2", content: "later", kind: "scheduled" },
  ]
  assert.equal(await turnCtrl.retractQueued("c-1", "q-1"), true)
  await new Promise((r) => setTimeout(r, 0))
  assert.deepEqual(st.queued.map((q) => q.id), ["q-2"])
  assert.equal(st.queueRevision, 8n)

  // Nothing out: a push applies at once, an older one is ignored.
  turnCtrl.acceptQueueSnapshot("c-1", 9n, [])
  assert.deepEqual(st.queued, [])
  turnCtrl.acceptQueueSnapshot("c-1", 8n, [kept])
  assert.deepEqual(st.queued, [])
  assert.equal(st.queueRevision, 9n)
})

test("send-now while the agent works turns that one item into an interjection with its own attachments", async () => {
  const appended: Array<{ kind: string; content: string; labels: string[] }> = []
  const { turnCtrl, st } = setup({
    takeQueuedPrompts: async (req: { ids: string[] }) => ({
      taken: [create(QueuedPromptItemSchema, { id: req.ids[0], content: "see [pic_1]", kind: "scheduled", attachments: [attachment("a.png", "pic_1")] })],
      queued: [],
      queueRevision: 3n,
    }),
    appendQueuedPrompt: async (req: { item: { kind: string; content: string; attachments: Array<{ label: string }> } }) => {
      appended.push({ kind: req.item.kind, content: req.item.content, labels: req.item.attachments.map((a) => a.label) })
      return { queued: [], queueRevision: 4n }
    },
  })
  st.running = true
  st.queued = [{ id: "q-1", content: "see [pic_1]", kind: "scheduled" }]
  turnCtrl.nudge("c-1", "q-1")
  await new Promise((r) => setTimeout(r, 30))
  assert.deepEqual(appended, [{ kind: "interjection", content: "see [pic_1]", labels: ["pic_1"] }])
})

test("send-now while idle gives the agent this message's attachments, not the ones of the last send", async () => {
  const started: Array<{ promptText: string; attachments: Array<{ label: string; path: string; width: number }> }> = []
  const { turnCtrl, st } = setup(
    {
      nudgeQueuedMessage: async () => ({
        queued: [],
        queueRevision: 2n,
        userEvent: create(ConversationEventItemSchema, {
          id: "u-9",
          roundId: "u-9",
          kind: "user",
          title: "look at [pic_1]",
          attachments: [attachment("own.png", "pic_1")],
        }),
      }),
    },
    {
      startTurn: async (req: { promptText: string; attachments: Array<{ label: string; path: string; width: number }> }) => {
        started.push({ promptText: req.promptText, attachments: req.attachments })
        return { stopReason: "running" }
      },
    }
  )
  st.queued = [{ id: "q-1", content: "look at [pic_1]", kind: "scheduled" }]
  const stale = { id: "old", name: "old.png", mimeType: "image/png", size: 1, label: "pic_1", path: "C:/old.png" }
  turnCtrl.nudge("c-1", "q-1", { attachments: [stale] })
  await new Promise((r) => setTimeout(r, 30))
  assert.equal(started.length, 1)
  assert.equal(started[0]?.promptText, "look at [pic_1]")
  assert.deepEqual(
    started[0]?.attachments.map((a) => [a.label, a.path, a.width]),
    [["pic_1", "C:/sessions/c-1/scratchpad/downloads/own.png", 640]]
  )
})
