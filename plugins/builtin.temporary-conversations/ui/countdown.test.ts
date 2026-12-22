import assert from "node:assert/strict"
import test from "node:test"

import {
  badgeKey,
  badgeView,
  clockStart,
  DAY_MS,
  daysText,
  HOUR_MS,
  parseCleanupError,
  parseDays,
  remaining,
} from "./countdown"

const WEEK_MINUTES = 7 * 24 * 60

test("remaining shows whole days from one day up and hours below, rounded up", () => {
  assert.deepEqual(remaining(7 * DAY_MS), { kind: "days", value: 7 })
  assert.deepEqual(remaining(6.5 * DAY_MS), { kind: "days", value: 7 })
  assert.deepEqual(remaining(DAY_MS + 1), { kind: "days", value: 2 })
  assert.deepEqual(remaining(DAY_MS), { kind: "days", value: 1 })
  assert.deepEqual(remaining(DAY_MS - 1), { kind: "hours", value: 24 })
  assert.deepEqual(remaining(5 * HOUR_MS), { kind: "hours", value: 5 })
  assert.deepEqual(remaining(HOUR_MS), { kind: "hours", value: 1 })
  assert.deepEqual(remaining(1), { kind: "hours", value: 1 })
  assert.deepEqual(remaining(0), { kind: "expired" })
  assert.deepEqual(remaining(-HOUR_MS), { kind: "expired" })
})

test("the clock starts at the last user prompt, else creation, never before it became temporary", () => {
  assert.equal(clockStart({ createdAt: 100, temporarySince: 100 }), 100)
  assert.equal(clockStart({ createdAt: 100, lastUserPromptAt: 500, temporarySince: 100 }), 500)
  assert.equal(clockStart({ createdAt: 100, lastUserPromptAt: 500, temporarySince: 900 }), 900)
  assert.equal(clockStart({ createdAt: 100 }), 100)
  assert.equal(clockStart({}), undefined)
})

test("badge: days / hours left by the threshold, re-read when the threshold changes", () => {
  const created = 1_000_000
  const rec = { createdAt: created, temporarySince: created }
  assert.deepEqual(badgeView(rec, { minutes: WEEK_MINUTES }, created), { kind: "days", value: 7 })
  assert.deepEqual(badgeView(rec, { minutes: WEEK_MINUTES }, created + 6 * DAY_MS + HOUR_MS), { kind: "hours", value: 23 })
  assert.deepEqual(badgeView(rec, { minutes: WEEK_MINUTES }, created + 7 * DAY_MS), { kind: "expired" })
  // A lowered threshold applies to the same conversation at once.
  assert.deepEqual(badgeView(rec, { minutes: 24 * 60 }, created + 2 * HOUR_MS), { kind: "hours", value: 22 })
  // A prompt restarts it.
  assert.deepEqual(
    badgeView({ ...rec, lastUserPromptAt: created + 6 * DAY_MS }, { minutes: WEEK_MINUTES }, created + 7 * DAY_MS),
    { kind: "days", value: 6 }
  )
})

test("badge: a noted cleanup failure wins; an unknown threshold shows no number", () => {
  const rec = { createdAt: 1, temporaryCleanupError: "terminals: pwsh, bash" }
  assert.deepEqual(badgeView(rec, { minutes: 1 }, 10 * DAY_MS), { kind: "failed", code: "terminals", detail: "pwsh, bash" })
  assert.deepEqual(badgeView({ createdAt: 1, temporaryCleanupError: "running" }, undefined, 0), {
    kind: "failed",
    code: "running",
    detail: "",
  })
  assert.deepEqual(badgeView({ createdAt: 1 }, undefined, 0), { kind: "unknown", error: "" })
  assert.deepEqual(badgeView({ createdAt: 1 }, { error: "not running" }, 0), { kind: "unknown", error: "not running" })
  assert.equal(badgeKey({ kind: "days", value: 3 }), badgeKey({ kind: "days", value: 3 }))
  assert.notEqual(badgeKey({ kind: "days", value: 3 }), badgeKey({ kind: "hours", value: 3 }))
})

test("cleanup reasons split code and detail at the first ': '", () => {
  assert.deepEqual(parseCleanupError("close-failed: close conversation c: 1 command(s) still running"), {
    code: "close-failed",
    detail: "close conversation c: 1 command(s) still running",
  })
  assert.deepEqual(parseCleanupError("running"), { code: "running", detail: "" })
})

test("threshold days: whole days 1–3650 in, minutes out; minutes back to days", () => {
  assert.equal(parseDays("7"), WEEK_MINUTES)
  assert.equal(parseDays(" 1 "), 1440)
  assert.equal(parseDays("3650"), 3650 * 1440)
  assert.equal(parseDays("0"), null)
  assert.equal(parseDays("3651"), null)
  assert.equal(parseDays("1.5"), null)
  assert.equal(parseDays(""), null)
  assert.equal(daysText(WEEK_MINUTES), "7")
  assert.equal(daysText(1440), "1")
  assert.equal(daysText(1), "0.0007")
})
