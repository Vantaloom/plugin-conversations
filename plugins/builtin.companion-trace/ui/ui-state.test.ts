import assert from "node:assert/strict"
import test from "node:test"

import { decodeDetailHeight, DETAIL_DEFAULT_HEIGHT, DETAIL_HEIGHT_KEY, TRACE_UI_STATE } from "./ui-state"

test("the trace detail height migrates from localStorage once and decodes defensively", async () => {
  assert.deepEqual(await TRACE_UI_STATE.legacy!.read(() => "260"), { [DETAIL_HEIGHT_KEY]: 260 })
  assert.deepEqual(await TRACE_UI_STATE.legacy!.read(() => "40"), {})
  assert.deepEqual(await TRACE_UI_STATE.legacy!.read(() => null), {})
  assert.equal(decodeDetailHeight(410), 410)
  assert.equal(decodeDetailHeight("410"), DETAIL_DEFAULT_HEIGHT)
})
