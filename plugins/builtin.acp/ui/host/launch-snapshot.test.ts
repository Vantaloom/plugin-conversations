import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  computeConnectionPoolKey,
  conversationRuntimeId,
  parseConversationLaunchSnapshot,
  resolveRuntimeDefaultTrackMode,
} from "./launch-snapshot"

// 池键的唯一一份规则（新建会话、Fork 对话框、会话设置的核查都用它；conversations 只存、不推）。
describe("computeConnectionPoolKey", () => {
  it("official and direct tracks get a pool of their own per agent", () => {
    assert.equal(computeConnectionPoolKey("claude-code", "official"), "official:claude-code")
    assert.equal(computeConnectionPoolKey("codex", "direct"), "direct:codex")
    assert.equal(computeConnectionPoolKey("claude-code--mxfmqumv", "official"), "official:claude-code--mxfmqumv")
  })

  it("every agent on the gateway track shares the gateway pool", () => {
    assert.equal(computeConnectionPoolKey("antigravity", "custom"), "gateway")
    assert.equal(computeConnectionPoolKey("vantaloom", "custom"), "gateway")
  })
})

// 是不是内置引擎由智能体插件声明，这里不认名字。
describe("resolveRuntimeDefaultTrackMode · built-in engine", () => {
  const engine = { id: "demo", name: "Demo", kind: "builtin", installed: true, supportsOfficialSubscription: false, supportsDirectEndpoint: true } as const
  it("runs on the gateway, whatever its name", () => {
    assert.equal(resolveRuntimeDefaultTrackMode("demo", engine), "custom")
    assert.equal(resolveRuntimeDefaultTrackMode("demo", { ...engine, defaultTrackMode: "direct" }), "custom")
    assert.equal(resolveRuntimeDefaultTrackMode("demo", { ...engine, kind: "acp" }), "direct")
  })
  it("an agent made from it may connect directly, never by subscription", () => {
    const derived = { ...engine, id: "demo--1", baseRuntimeId: "demo", isDerivedProfile: true }
    assert.equal(resolveRuntimeDefaultTrackMode("demo--1", derived, undefined, engine), "custom")
    assert.equal(resolveRuntimeDefaultTrackMode("demo--1", { ...derived, defaultTrackMode: "direct" }, undefined, engine), "direct")
    assert.equal(resolveRuntimeDefaultTrackMode("demo--1", { ...derived, defaultTrackMode: "official" }, undefined, engine), "custom")
  })
})

describe("conversationRuntimeId", () => {
  it("only a conversation from before agents were recorded belongs to Vantaloom Agent", () => {
    assert.equal(conversationRuntimeId({ runtime: "codex" }), "codex")
    assert.equal(conversationRuntimeId({}), "vantaloom")
  })
})

// L75：新建时定下的权限档存在快照里；老会话的快照没有这一项（解析出 undefined，输入框照旧用全局默认）。
describe("parseConversationLaunchSnapshot · permissionModeId", () => {
  const base = { version: 1, runtimeId: "claude-code", trackMode: "custom" }
  it("keeps the mode a new conversation was created with", () => {
    const snap = parseConversationLaunchSnapshot(JSON.stringify({ ...base, permissionModeId: "auto" }))
    assert.equal(snap?.permissionModeId, "auto")
  })
  it("an older snapshot has none", () => {
    assert.equal(parseConversationLaunchSnapshot(JSON.stringify(base))?.permissionModeId, undefined)
    assert.equal(parseConversationLaunchSnapshot(JSON.stringify({ ...base, permissionModeId: "  " }))?.permissionModeId, undefined)
  })
})
