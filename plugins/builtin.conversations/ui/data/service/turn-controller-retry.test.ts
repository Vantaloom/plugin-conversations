// 失败轮重试：同一轮再来一次；没存下的消息重新发出。

import assert from "node:assert/strict"
import test from "node:test"

import { DirectoryStore } from "./directory-store"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

function setup(rpc: Record<string, unknown>, acp: Record<string, unknown>) {
  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => ({ getConversation: async () => ({}), ...rpc }),
    acpRpc: () => acp,
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
    notifyWarning: () => {},
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const ctrl = new TurnController(env, convStates, dirStore, roundStore)
  dirStore.upsertDirRecord({ id: "c-1", title: "t", machine: "local", runtime: "vantaloom" })
  const st = roundStore.ensureState("c-1")
  st.recordLoaded = true
  return { ctrl, st }
}

const settle = () => new Promise((r) => setTimeout(r, 30))

test("重试还是那一轮：不回退、不另存一条消息，错误行收起，做过的留着", async () => {
  const turns: { roundId: string; promptText: string }[] = []
  let stored = 0
  const { ctrl, st } = setup(
    { sendMessage: async () => ((stored += 1), {}) },
    { startTurn: async (req: { roundId: string; promptText: string }) => (turns.push(req), {}) }
  )
  st.roundSlices = [
    { roundId: "u-1", roundIndex: 0, events: [{ id: "u-1", kind: "user", title: "任务" }] },
  ]
  st.liveTailEvents = [
    { id: "t-1", kind: "read", title: "a.txt", roundId: "u-1" },
    { id: "e-1", kind: "error", title: "HTTP 503", roundId: "u-1" },
  ]
  ctrl.retryRound("c-1", "u-1", "任务", { modelId: "m", modeId: "auto" })
  assert.equal(st.running, true)
  assert.deepEqual(st.liveTailEvents.map((e) => e.id), ["t-1"])
  await settle()
  assert.equal(stored, 0)
  assert.deepEqual(turns.map((t) => [t.roundId, t.promptText]), [["u-1", "任务"]])
})

test("提醒开出的轮只剩那条提醒时，重试不把它一起收掉", () => {
  const { ctrl, st } = setup({}, { startTurn: async () => ({}) })
  st.roundSlices = [
    {
      roundId: "n-1",
      roundIndex: 0,
      events: [
        { id: "n-1", kind: "system-note", title: "后台命令", wakeAnchor: true },
        { id: "e-1", kind: "error", title: "HTTP 503" },
      ],
    },
  ]
  ctrl.retryRound("c-1", "n-1", "后台命令", { modelId: "m", modeId: "auto" })
  assert.deepEqual(st.roundSlices[0]?.events.map((e) => e.id), ["n-1"])
})

test("消息没存下：重试重新发出它，不碰上一轮", async () => {
  const sent: string[] = []
  const turns: string[] = []
  let failing = true
  const { ctrl, st } = setup(
    {
      sendMessage: async (req: { text: string }) => {
        if (failing) throw new Error("disk full")
        sent.push(req.text)
        return {}
      },
    },
    { startTurn: async (req: { roundId: string }) => (turns.push(req.roundId), {}) }
  )
  st.roundSlices = [
    {
      roundId: "u-1",
      roundIndex: 0,
      events: [
        { id: "u-1", kind: "user", title: "上一轮" },
        { id: "a-1", kind: "assistant", title: "做完了" },
      ],
    },
  ]
  ctrl.send("c-1", "新消息", { modelId: "m", modeId: "auto" })
  await settle()
  assert.equal(st.running, false)
  failing = false
  ctrl.retryRound("c-1", "u-1", "上一轮", { modelId: "m2", modeId: "auto" })
  await settle()
  assert.deepEqual(sent, ["新消息"])
  assert.equal(turns.includes("u-1"), false)
  assert.equal(st.liveTailEvents.some((e) => e.kind === "error"), false)
})
