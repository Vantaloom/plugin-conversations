// 轮折叠条「工作了 Xm Ys · N token」的回归（#172）。
//
// 两条产品承诺：
//   · 一轮的 token = 轮里每个 run 的真实用量之和（每个 run 只计一次），真实值不带 ≈；
//   · 一个 run 都查不到时只显示时间、绝不显示 token 段——不编一个数（token-budget 铁律）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  formatTokenCount,
  roundPillTitle,
  roundTokenTotal,
  runIdOfEventId,
} from "./round-pill"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"

registerMessages(NS, MESSAGES, "builtin.conversations")

const RUN_A = "run-20260101120000-aabbccdd"
const RUN_B = "run-20260101120500-00112233"

test("runIdOfEventId 只认 run 前缀（含降级形态），别的事件不属于任何 run", () => {
  assert.equal(runIdOfEventId(`${RUN_A}-user`), RUN_A)
  assert.equal(runIdOfEventId(`${RUN_A}-assistant-0`), RUN_A)
  assert.equal(
    runIdOfEventId("run-20260101120000.123456789-tool-1"),
    "run-20260101120000.123456789"
  )
  assert.equal(runIdOfEventId("mail-letter-42"), "")
  assert.equal(runIdOfEventId("roundgroup-x"), "")
})

test("roundTokenTotal：跨 run 的一轮把每个 run 各计一次", () => {
  const table = new Map([
    [RUN_A, 12_000],
    [RUN_B, 3_000],
  ])
  const ids = [
    "mail-letter-42", // 来信插话做锚点：自己不属于 run，后面的事件属于
    `${RUN_A}-assistant-0`,
    `${RUN_A}-tool-1`,
    `${RUN_B}-assistant-0`,
  ]
  assert.equal(roundTokenTotal(ids, table), 15_000)
  // 表里查不到（太老被淘汰 / 上游没回 usage）⇒ undefined，不是 0。
  assert.equal(roundTokenTotal(["mail-1", "run-20990101000000-ffffffff-user"], table), undefined)
})

test("formatTokenCount 紧凑且 <=0 返回空", () => {
  assert.equal(formatTokenCount(0), "")
  assert.equal(formatTokenCount(undefined), "")
  assert.equal(formatTokenCount(240), "240")
  assert.equal(formatTokenCount(1234), "1.2k")
  assert.equal(formatTokenCount(12240), "12k")
  assert.equal(formatTokenCount(1_500_000), "1.5M")
})

test("roundPillTitle：有真实用量才带 token 段，且不带 ≈", () => {
  assert.equal(roundPillTitle("45s", 12240), "工作了 45s · 12k token")
  assert.equal(roundPillTitle("45s", undefined), "工作了 45s")
  assert.equal(roundPillTitle("", 12240), "工作了 · 12k token")
  assert.equal(roundPillTitle("", undefined), "工作了")
})
