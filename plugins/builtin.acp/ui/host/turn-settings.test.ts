import assert from "node:assert/strict"
import test from "node:test"

import {
  effectiveAppliedTurnEffort,
  normalizeTurnEffort,
  pendingTurnSettings,
  sameTurnSettings,
  selectedModeForNextTurn,
  turnSettingsOf,
} from "./turn-settings"

const A = { modelId: "ch::m-a", modeId: "acceptEdits", effort: "high" }

test("refreshing a running unrestricted turn never creates a pending automatic mode", () => {
  for (const saved of [undefined, "auto"]) {
    const selected = selectedModeForNextTurn(saved, false, "unrestricted", "unrestricted")
    assert.equal(selected, "unrestricted")
    assert.equal(pendingTurnSettings(true, { ...A, modeId: selected }, { ...A, modeId: "unrestricted" }), undefined)
  }
  assert.equal(selectedModeForNextTurn("auto", true, "unrestricted", "auto"), "auto")
  assert.equal(selectedModeForNextTurn("acceptEdits", undefined, "unrestricted", "acceptEdits"), "acceptEdits")
})

test("brand-new conversation before first turn (no baseline, idle): picking initial effort is not pending", () => {
  assert.equal(pendingTurnSettings(false, { ...A, effort: "low" }, A), undefined)
  assert.equal(pendingTurnSettings(false, { ...A, effort: "low" }, A, { hasActiveBaseline: false }), undefined)
})

test("L92 idle with active baseline: effort switch enters pending-switch state until next message / wake; reverting clears it", () => {
  assert.deepEqual(pendingTurnSettings(false, { ...A, effort: "low" }, A, { hasActiveBaseline: true }), {
    model: false,
    permissionMode: false,
    effort: true,
  })
  // Model and permission mode while idle take effect directly on next message without running-turn badge, while effort stays pending.
  assert.deepEqual(
    pendingTurnSettings(false, { modelId: "ch::m-b", modeId: "unrestricted", effort: "low" }, A, { hasActiveBaseline: true }),
    { model: false, permissionMode: false, effort: true }
  )
  // Reverting back to active effort immediately clears pending state.
  assert.equal(pendingTurnSettings(false, { ...A }, A, { hasActiveBaseline: true }), undefined)
})

test("L92 models without a 'default' option align empty activeEffort to defaultEffortLevel without false pending", () => {
  const applied = { modelId: "ch::m-a", modeId: "acceptEdits", effort: "" }
  const opts = { hasActiveBaseline: true, hasDefaultOption: false, defaultEffortLevel: "high" }
  assert.equal(effectiveAppliedTurnEffort("", opts), "high")
  assert.equal(pendingTurnSettings(false, { ...applied, effort: "high" }, applied, opts), undefined)
  assert.deepEqual(pendingTurnSettings(false, { ...applied, effort: "low" }, applied, opts), {
    model: false,
    permissionMode: false,
    effort: true,
  })
})

test("running: only the items that differ from this turn's are pending; changing back clears it", () => {
  assert.deepEqual(pendingTurnSettings(true, { ...A, effort: "low" }, A), { model: false, permissionMode: false, effort: true })
  assert.deepEqual(pendingTurnSettings(true, { modelId: "ch::m-b", modeId: "unrestricted", effort: "high" }, A), {
    model: true,
    permissionMode: true,
    effort: false,
  })
  // A → B → A while running: back to what the turn uses.
  assert.equal(pendingTurnSettings(true, { ...A }, A), undefined)
})

test("the turn that starts with the picks makes them applied", () => {
  const picked = { modelId: "ch::m-b", modeId: "acceptEdits", effort: "" }
  const record = { activeModelId: "ch::m-b", activeModeId: "acceptEdits", activeEffort: "default" }
  assert.equal(sameTurnSettings(picked, turnSettingsOf(record)), true)
  assert.equal(pendingTurnSettings(true, picked, turnSettingsOf(record), { hasActiveBaseline: true }), undefined)
})

test("effort: empty and default both mean not specified", () => {
  assert.equal(normalizeTurnEffort(" DEFAULT "), "")
  assert.equal(normalizeTurnEffort(undefined), "")
  assert.equal(normalizeTurnEffort("XHigh"), "xhigh")
  // No model / mode picked (nothing selectable) never shows as pending.
  assert.equal(pendingTurnSettings(true, { modelId: "", modeId: "", effort: "high" }, A), undefined)
})
