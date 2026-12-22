import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { agentVersionStanding, compareAgentVersions } from "./agent-version"

describe("agent program versions (L42)", () => {
  it("compares dotted versions numerically, pre-releases first", () => {
    assert.equal(compareAgentVersions("0.174.0", "0.178.0"), -1)
    assert.equal(compareAgentVersions("2.1.348", "2.1.337"), 1)
    assert.equal(compareAgentVersions("1.10.0", "1.9.9"), 1)
    assert.equal(compareAgentVersions("1.10.0-beta", "1.10.0"), -1)
    assert.equal(compareAgentVersions("codex-cli 0.174.0", "0.174.0"), 0)
  })

  it("places the installed version against the tested range", () => {
    assert.equal(agentVersionStanding(undefined, "1.0.0", "2.0.0"), "unknown")
    assert.equal(agentVersionStanding("0.9.0", "1.0.0", "2.0.0"), "too_old")
    assert.equal(agentVersionStanding("2.1.0", "1.0.0", "2.0.0"), "untested_newer")
    assert.equal(agentVersionStanding("1.5.0", "1.0.0", "2.0.0"), "ok")
    assert.equal(agentVersionStanding("9.0.0", "1.0.0", undefined), "ok")
  })
})
