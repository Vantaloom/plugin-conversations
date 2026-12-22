import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { localCommandOf } from "./local-command"

// 「/compact」「/model」在本地执行：按 Tab 存成待发送时要拦下（到点时没人在本地执行它，会被当正文发给智能体）。
describe("localCommandOf", () => {
  it("recognises /compact with or without a focus", () => {
    assert.equal(localCommandOf("/compact"), "/compact")
    assert.equal(localCommandOf("  /compact keep the API notes "), "/compact")
  })

  it("recognises every /model form, valid or not", () => {
    assert.equal(localCommandOf('/model:"渠道 1:deepseek-v4.1-flash-1017"'), "/model")
    assert.equal(localCommandOf("/model flash"), "/model")
    assert.equal(localCommandOf("/model"), "/model")
    assert.equal(localCommandOf('/model:"x" and then go on'), "/model")
  })

  it("leaves everything else to be scheduled", () => {
    assert.equal(localCommandOf("/compactor is broken"), null)
    assert.equal(localCommandOf("/plan design the login page"), null)
    assert.equal(localCommandOf("please /compact later"), null)
    assert.equal(localCommandOf("run the tests"), null)
  })
})
