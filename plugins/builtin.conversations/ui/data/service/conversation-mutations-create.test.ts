// 新建会话带上工程与工程模板（L58）：工程、工作文件夹、这个会话自己的一份可用模型与子代理设置都进 CreateConversation。

import assert from "node:assert/strict"
import test from "node:test"

import { ConversationMutations } from "./conversation-mutations"
import { DirectoryStore } from "./directory-store"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"
import { TurnController } from "./turn-controller"

function setup() {
  const requests: Record<string, unknown>[] = []
  const convStates = new Map<string, LiveConvState>()
  const env = {
    ctx: { get: () => undefined },
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () => ({
      createConversation: async (req: Record<string, unknown>) => {
        requests.push(req)
        return {}
      },
    }),
    emitAll: () => {},
    invalidateConv: () => {},
    notifyError: (m: string) => {
      throw new Error(m)
    },
  } as unknown as ConversationServiceEnv
  const dirStore = new DirectoryStore(env, convStates, () => {})
  const roundStore = new RoundWindowStore(env, convStates, dirStore)
  const turnCtrl = new TurnController(env, convStates, dirStore, roundStore)
  return { mutations: new ConversationMutations(env, convStates, dirStore, roundStore, turnCtrl), requests, turnCtrl }
}

async function settled(turnCtrl: TurnController, id: string): Promise<void> {
  for (let i = 0; i < 200 && turnCtrl.pendingWriteCount(id) > 0; i++) await new Promise((r) => setTimeout(r, 5))
}

test("a session created in a project carries the project and the template's folders and models", async () => {
  const { mutations, requests, turnCtrl } = setup()
  const record = mutations.create({
    runtime: "vantaloom",
    runtimeName: "Vantaloom",
    trackMode: "custom",
    connectionPoolKey: "vantaloom::custom",
    projectId: "proj-1",
    projectTitle: "重构",
    workspaceRoots: ["D:\\work"],
    allowedModelIds: ["ch::a", "ch::b"],
    subagentModelIds: ["ch::b"],
    subagentInheritDisabled: true,
  })
  assert.equal(record.projectId, "proj-1")
  assert.deepEqual(record.workspaceRoots, ["D:\\work"])
  assert.deepEqual(record.allowedModelIds, ["ch::a", "ch::b"])
  assert.equal(record.allowedModelsInitialized, true)
  await settled(turnCtrl, record.id)
  const req = requests[0]!
  assert.equal(req.projectId, "proj-1")
  assert.equal(req.projectTitle, "重构")
  assert.deepEqual(req.workspaceRoots, ["D:\\work"])
  assert.deepEqual(req.allowedModelIds, ["ch::a", "ch::b"])
  assert.deepEqual(req.subagentModelIds, ["ch::b"])
  assert.equal(req.subagentInheritDisabled, true)
  assert.equal(req.allowedModelsInitialized, true)
})

test("an ordinary session keeps the old rules: gateway starts with an empty list, others follow the agent", async () => {
  const { mutations, requests, turnCtrl } = setup()
  const gateway = mutations.create({ runtime: "vantaloom", trackMode: "custom" })
  const official = mutations.create({ runtime: "x", trackMode: "official" })
  await settled(turnCtrl, gateway.id)
  await settled(turnCtrl, official.id)
  const [g, o] = requests
  assert.equal(g!.projectId, "")
  assert.deepEqual(g!.workspaceRoots, [])
  assert.equal(g!.allowedModelsInitialized, true)
  assert.deepEqual(g!.allowedModelIds, [])
  assert.equal(o!.allowedModelsInitialized, false)
  assert.equal(official.allowedModelIds, undefined)
})
