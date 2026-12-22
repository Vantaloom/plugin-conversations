import assert from "node:assert/strict"
import { describe, it } from "node:test"

import type { ModelIconComponent } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import { pickAgentDefaultModelIcon } from "./default-model-icon"

const claude = (() => null) as unknown as ModelIconComponent
const codex = (() => null) as unknown as ModelIconComponent
const agy = (() => null) as unknown as ModelIconComponent

const ENTRIES = [
  { runtimeId: "vantaloom" },
  { runtimeId: "claude-code", defaultModelIcon: claude },
  { runtimeId: "codex", defaultModelIcon: codex },
  { runtimeId: "antigravity", defaultModelIcon: agy },
]

describe("pickAgentDefaultModelIcon", () => {
  it("gives each registered agent its own icon", () => {
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "claude-code"), claude)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "codex"), codex)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "antigravity"), agy)
  })

  it("derived agents follow their base agent without false prefix collisions", () => {
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "claude-code--mxfmqumv"), claude)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "codex--work"), codex)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "claude-code-other"), undefined)
  })

  it("no icon for agents without defaultModelIcon (Vantaloom, custom clients, disabled adapter plugins)", () => {
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "vantaloom"), undefined)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, "custom-acp"), undefined)
    assert.equal(pickAgentDefaultModelIcon(ENTRIES, undefined), undefined)
    assert.equal(pickAgentDefaultModelIcon([], "claude-code"), undefined)
  })
})
