import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  evaluateComposerSubmitGate,
  resolveSelectedComposerModel,
} from "./model-submit-gate"

describe("Composer model selection & submit gate (zero index-0 fallback)", () => {
  const models = [
    { id: "ch_1::deepseek-v3", label: "DeepSeek V3", disabled: false },
    { id: "ch_2::gpt-5.4", label: "GPT-5.4", disabled: false },
    { id: "ch_3::disabled-model", label: "Disabled", disabled: true },
  ]

  it("never falls back to models[0] when modelId is undefined, empty, disabled, or deleted", () => {
    assert.equal(resolveSelectedComposerModel(models, undefined), undefined)
    assert.equal(resolveSelectedComposerModel(models, ""), undefined)
    assert.equal(resolveSelectedComposerModel(models, "ch_3::disabled-model"), undefined)
    assert.equal(resolveSelectedComposerModel(models, "ch_9::deleted"), undefined)
    assert.equal(resolveSelectedComposerModel(models, "ch_2::gpt-5.4")?.id, "ch_2::gpt-5.4")
  })

  it("blocks normal prompt submission when model is unselected, while permitting local /model switch commands", () => {
    const isLocalModelSwitch = (val: string) => /^\/model(?:\s|:|$)/.test(val.trim())

    const blocked = evaluateComposerSubmitGate({
      hasPromptOrAttachments: true,
      disabled: false,
      uploadsBlocking: false,
      hideComposerOptions: false,
      hasSelectedModel: false,
      allowWithoutModel: isLocalModelSwitch("你好，请帮我看看这段代码"),
    })
    assert.equal(blocked.modelMissing, true)
    assert.equal(blocked.canSubmit, false)

    const slashModelSwitch = evaluateComposerSubmitGate({
      hasPromptOrAttachments: true,
      disabled: false,
      uploadsBlocking: false,
      hideComposerOptions: false,
      hasSelectedModel: false,
      allowWithoutModel: isLocalModelSwitch('/model:"渠道A:GPT-5.4"'),
    })
    assert.equal(slashModelSwitch.modelMissing, true)
    assert.equal(slashModelSwitch.canSubmit, true)

    const selected = evaluateComposerSubmitGate({
      hasPromptOrAttachments: true,
      disabled: false,
      uploadsBlocking: false,
      hideComposerOptions: false,
      hasSelectedModel: true,
      allowWithoutModel: false,
    })
    assert.equal(selected.modelMissing, false)
    assert.equal(selected.canSubmit, true)
  })
})
