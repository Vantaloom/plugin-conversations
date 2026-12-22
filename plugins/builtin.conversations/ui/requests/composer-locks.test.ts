import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { ComposerLockStore } from "./composer-locks"

describe("composer locks (H3)", () => {
  it("locks per conversation and notifies only on a change", () => {
    const store = new ComposerLockStore()
    let notified = 0
    const unsub = store.subscribe(() => notified++)
    store.set("c1", true)
    store.set("c1", true)
    assert.equal(store.isLocked("c1"), true)
    assert.equal(store.isLocked("c2"), false)
    store.set("c1", false)
    assert.equal(store.isLocked("c1"), false)
    assert.equal(notified, 2)
    unsub()
    store.set("c1", true)
    assert.equal(notified, 2)
  })
})
