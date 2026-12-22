import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  formatQuotaResetDetail,
  mapQuotaWindowsToComposerQuotas,
  parseMeasuredContextSegments,
  resolveConversationContextWindow,
} from "./context-and-quota"

describe("context-and-quota", () => {
  it("uses the current channel window for an existing conversation after a resize", () => {
    const modelId = "deepseek-v4.1-flash-1017"
    const qualifiedId = "ch1::" + modelId
    const record = { trackMode: "custom", isBuiltinEngine: true, modelId: qualifiedId, recordWindowTokens: 128_000 } as const
    const other = { qualifiedId: "ch2::" + modelId, modelId, contextWindow: 256_000 }
    for (const contextWindow of [1_000_000, 64_000]) {
      const gatewayModels = [other, { qualifiedId, modelId, contextWindow }]
      assert.equal(resolveConversationContextWindow({ ...record, gatewayModels }), contextWindow)
      assert.equal(resolveConversationContextWindow({ ...record, gatewayModels, modelId }), 0)
      assert.equal(resolveConversationContextWindow({ ...record, gatewayModels: [other], modelId }), 256_000)
      for (const trackMode of ["official", "direct"] as const) {
        assert.equal(resolveConversationContextWindow({ ...record, isBuiltinEngine: false, trackMode, gatewayModels }), 128_000)
        assert.equal(resolveConversationContextWindow({ trackMode, isBuiltinEngine: false, modelId, gatewayModels }), 0)
      }
    }
    const cleared = { ...record, gatewayModels: [{ qualifiedId, modelId, contextWindow: 0 }] }
    assert.equal(resolveConversationContextWindow(cleared), 0)
    assert.equal(resolveConversationContextWindow({ ...cleared, isBuiltinEngine: false }), 128_000)
  })

  it("preserves the reported window when the channel is unavailable and never guesses a size", () => {
    assert.equal(
      resolveConversationContextWindow({
        trackMode: "custom",
        isBuiltinEngine: true,
        recordWindowTokens: 200_000,
        modelId: "ch1::deepseek-v4.1-flash-1017",
      }),
      200_000
    )

    assert.equal(
      resolveConversationContextWindow({
        trackMode: "custom",
        isBuiltinEngine: true,
        recordWindowTokens: 0,
        modelId: "ch1::deepseek-v4.1-flash-1017",
        gatewayModels: [
          {
            qualifiedId: "ch1::deepseek-v4.1-flash-1017",
            modelId: "deepseek-v4.1-flash-1017",
            contextWindow: 128, // KiToken shorthand -> 131072
          },
        ],
      }),
      131_072
    )

    // F8: nothing reported, nothing on the channel → unknown (0), never a guess from the model's name.
    assert.equal(
      resolveConversationContextWindow({
        trackMode: "custom",
        isBuiltinEngine: true,
        recordWindowTokens: undefined,
        modelId: "fable",
      }),
      0
    )
  })

  it("formats quota reset countdowns (<24h) and local-timezone wall-clock times (>=24h)", () => {
    const now = Date.UTC(2026, 11, 9, 8, 0, 0) // 2026-12-09T08:00:00Z
    assert.equal(formatQuotaResetDetail(now + 25_000, now, "zh"), "即将刷新")
    assert.equal(formatQuotaResetDetail(now + 42 * 60_000, now, "zh"), "42 分钟后刷新")
    assert.equal(
      formatQuotaResetDetail(now + (3 * 60 + 15) * 60_000, now, "zh"),
      "3 小时 15 分后刷新"
    )

    // 3 days later -> formatted in user's local timezone via Date.getHours()/getMinutes()
    const threeDaysLater = now + 3 * 24 * 3600_000
    const localDate = new Date(threeDaysLater)
    const hh = String(localDate.getHours()).padStart(2, "0")
    const mm = String(localDate.getMinutes()).padStart(2, "0")
    const formatted = formatQuotaResetDetail(threeDaysLater, now, "zh") ?? ""
    assert.ok(formatted.includes(`${hh}:${mm} 刷新`), `unexpected formatted=${formatted}`)
  })

  it("preserves Fable dedicated quota and Ultra weekly-only quotas without fabricating a 5h bar", () => {
    const now = Date.UTC(2026, 11, 9, 8, 0, 0)
    const ultraQuotas = mapQuotaWindowsToComposerQuotas(
      [
        {
          key: "seven_day",
          label: "7 天额度",
          usedPercent: 18,
          resetsAtUnixMs: now + 4 * 24 * 3600_000,
          windowDurationMins: 10080,
        },
        {
          key: "model:fable",
          label: "Fable 专属额度",
          usedPercent: 62.5,
          resetsAtUnixMs: now + 4 * 24 * 3600_000,
          windowDurationMins: 10080,
        },
      ],
      now,
      "zh"
    )
    assert.equal(ultraQuotas?.length, 2)
    assert.equal(ultraQuotas?.[0]?.label, "7 天额度")
    assert.equal(ultraQuotas?.[1]?.label, "Fable 专属额度")
    assert.equal(ultraQuotas?.[1]?.percent, 62.5)
  })

  it("parses measured context segments cleanly", () => {
    const segs = parseMeasuredContextSegments(
      JSON.stringify([
        { key: "system", tokens: 3200 },
        { key: "tools", tokens: 5100 },
        { key: "history", tokens: 12400 },
      ]),
      (k) => k
    )
    assert.equal(segs?.length, 3)
    assert.equal(segs?.[0]?.tokens, 3200)
    assert.equal(segs?.[2]?.key, "history")
  })
})
