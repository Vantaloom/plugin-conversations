import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { conversationPermissionMode, isAutoModeAvailable, NEW_CONVERSATION_PERMISSION_MODE } from "./permission-mode-defaults"

// L75：「有的全用他们的，没有的全用我们的」——官方订阅档自带自动模式的用它的；其余（含官方订阅里没有自带的）用宿主的，
// 自动审批插件开着才有。
describe("isAutoModeAvailable", () => {
  const claude = { supportsNativeAutoPermission: true, supportsHostAutoMode: true }
  const agy = { supportsHostAutoMode: true }
  it("an agent's own auto mode on the official subscription needs no plugin", () => {
    assert.equal(isAutoModeAvailable("official", claude, false), true)
  })
  it("the host's auto mode needs the auto-approval plugin", () => {
    assert.equal(isAutoModeAvailable("custom", claude, true), true)
    assert.equal(isAutoModeAvailable("direct", claude, false), false)
    assert.equal(isAutoModeAvailable("official", agy, true), true)
    assert.equal(isAutoModeAvailable("official", agy, false), false)
  })
  it("an agent kind that declares neither has no auto mode", () => {
    assert.equal(isAutoModeAvailable("custom", {}, true), false)
    assert.equal(isAutoModeAvailable("custom", undefined, true), false)
  })
})

// 新建会话默认自动（启动快照里记着），用户在输入框里选过的优先；老会话（快照里没有）保持全局默认，不批量改。
describe("conversationPermissionMode", () => {
  it("new conversations start in auto mode", () => {
    assert.equal(NEW_CONVERSATION_PERMISSION_MODE, "auto")
    assert.equal(conversationPermissionMode(undefined, "auto", "acceptEdits"), "auto")
  })
  it("the user's own pick wins", () => {
    assert.equal(conversationPermissionMode("acceptEdits", "auto", "acceptEdits"), "acceptEdits")
    assert.equal(conversationPermissionMode("unrestricted", undefined, "acceptEdits"), "unrestricted")
  })
  it("existing conversations keep the global default", () => {
    assert.equal(conversationPermissionMode(undefined, undefined, "acceptEdits"), "acceptEdits")
    assert.equal(conversationPermissionMode("", "", "acceptEdits"), "acceptEdits")
  })
})
