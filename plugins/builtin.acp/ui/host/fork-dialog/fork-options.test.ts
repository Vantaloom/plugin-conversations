import assert from "node:assert/strict"
import test from "node:test"

import {
  effectiveHandoffDepth,
  parseForkCustomRounds,
  resolveForkKeepRange,
  usesCrossAgentDeepLinkHandoff,
} from "./fork-options"

test("L91: resolveForkKeepRange validates positive integers and clamps effective kept count", () => {
  assert.equal(parseForkCustomRounds("15"), 15)
  assert.equal(parseForkCustomRounds("0"), null)
  assert.equal(parseForkCustomRounds("-3"), null)
  assert.equal(parseForkCustomRounds("2.5"), null)
  assert.equal(parseForkCustomRounds(""), null)

  assert.deepEqual(resolveForkKeepRange("all", "", 40), {
    valid: true,
    keepLastNRounds: undefined,
    effectiveKeptRounds: 40,
  })
  assert.deepEqual(resolveForkKeepRange("15", "", 40), {
    valid: true,
    keepLastNRounds: 15,
    effectiveKeptRounds: 15,
  })
  assert.deepEqual(resolveForkKeepRange("30", "", 12), {
    valid: true,
    keepLastNRounds: 30,
    effectiveKeptRounds: 12,
  })
  assert.deepEqual(resolveForkKeepRange("custom", "8", 20), {
    valid: true,
    keepLastNRounds: 8,
    effectiveKeptRounds: 8,
  })
  assert.deepEqual(resolveForkKeepRange("custom", "0", 20), {
    valid: false,
    keepLastNRounds: undefined,
    effectiveKeptRounds: 0,
  })
})

test("L91: usesCrossAgentDeepLinkHandoff triggers on cross-agent, cross-track, or >24-round forks", () => {
  assert.equal(
    usesCrossAgentDeepLinkHandoff({
      retainContext: true,
      sourceRoundCount: 6,
      sourceRuntimeId: "claude-code--cc",
      targetRuntimeId: "vantaloom--vtl",
      sourceTrackMode: "custom",
      targetTrackMode: "custom",
    }),
    true
  )
  assert.equal(
    usesCrossAgentDeepLinkHandoff({
      retainContext: true,
      sourceRoundCount: 6,
      sourceRuntimeId: "vantaloom--vtl",
      targetRuntimeId: "vantaloom--vtl",
      sourceTrackMode: "custom",
      targetTrackMode: "custom",
    }),
    false
  )
  assert.equal(
    usesCrossAgentDeepLinkHandoff({
      retainContext: true,
      sourceRoundCount: 30,
      sourceRuntimeId: "vantaloom--vtl",
      targetRuntimeId: "vantaloom--vtl",
      sourceTrackMode: "custom",
      targetTrackMode: "custom",
    }),
    true
  )
  assert.equal(effectiveHandoffDepth(true, "standard"), "standard")
  assert.equal(effectiveHandoffDepth(false, "standard"), undefined)
})
