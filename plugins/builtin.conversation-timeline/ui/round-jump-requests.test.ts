import assert from "node:assert/strict"
import test from "node:test"

import { requestRoundJump, ROUND_JUMP_WAIT_MS, subscribeRoundJumps, takeRoundJump } from "./round-jump-requests"

test("a round jump waits for that conversation's timeline, is taken once and only by it", () => {
  let heard = 0
  const stop = subscribeRoundJumps(() => (heard += 1))
  requestRoundJump("c-a", "r-3", 1000)
  assert.equal(heard, 1, "an open timeline hears the request at once")
  assert.equal(takeRoundJump("c-b", 1001), null, "another conversation's timeline does not take it")
  assert.equal(takeRoundJump("c-a", 1002), "r-3")
  assert.equal(takeRoundJump("c-a", 1003), null, "taken once")
  stop()
})

test("a newer request replaces an older one; an old one expires", () => {
  requestRoundJump("c-a", "r-1", 0)
  requestRoundJump("c-a", "r-2", 10)
  assert.equal(takeRoundJump("c-a", 20), "r-2")
  requestRoundJump("c-a", "r-9", 0)
  assert.equal(takeRoundJump("c-a", ROUND_JUMP_WAIT_MS + 1), null)
  assert.equal(takeRoundJump("c-a", 0), null, "the expired request was dropped")
})
