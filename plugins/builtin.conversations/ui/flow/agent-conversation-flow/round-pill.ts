// 「工作了 Xm Ys · N token」折叠条文案与 token 归集的纯逻辑（#172）。
//
// 铁律（token-budget §2026-09-01）：token 数字只来自后端回报的**真实**用量——宿主传进来
// 的 runId → token 表（已结束 run = 后端 FinishRun 记下的 RunUsage.TotalTokens，正在跑的
// run = 实时 runUsage）。前端绝不按字符数折算；一轮里一个 run 都查不到时只显示时间。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// 每个 run 的事件 id 都带 "<runId>-" 前缀（后端 conversations.newRunID 的两种形态：
// 常规 "run-<14位时间戳>-<8位hex>"，随机源失败的降级 "run-<14位时间戳>.<纳秒>"）。
// 不带这个前缀的事件（来信插话 "mail-<id>"、插件事件等）不属于任何 run，不计。
const RUN_ID_PREFIX = /^(run-\d{14}(?:-[0-9a-f]{8}|\.\d+))-/

/** 事件 id 所属的 runId；不是 run 产的事件返回 ""。 */
export function runIdOfEventId(eventId: string): string {
  return RUN_ID_PREFIX.exec(eventId)?.[1] ?? ""
}

/**
 * 一个视觉轮的真实用量：轮里出现过的**每个** run 各计一次再相加（一轮可以跨好几个
 * run——来信唤醒的续跑、压缩续跑、插话之后的那一段）。一个都查不到返回 undefined
 * （⇒ 只显示时间）。
 */
export function roundTokenTotal(
  eventIds: Iterable<string>,
  table: ReadonlyMap<string, number>
): number | undefined {
  const seen = new Set<string>()
  let total = 0
  let matched = false
  for (const id of eventIds) {
    const runId = runIdOfEventId(id)
    if (!runId || seen.has(runId)) continue
    seen.add(runId)
    const tokens = table.get(runId)
    if (typeof tokens === "number" && tokens > 0) {
      total += tokens
      matched = true
    }
  }
  return matched ? total : undefined
}

/** 紧凑 token 文案（1.2k / 34k / 1.5M）；<=0 返回 ""。轮折叠条与子代理卡共用这一份。 */
export function formatTokenCount(n?: number): string {
  if (!n || n <= 0) return ""
  if (n < 1000) return String(n)
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`
  return `${(n / 1_000_000).toFixed(1)}M`
}

/**
 * 组装折叠条标题。
 * - 有真实用量（realTokens > 0）：`工作了 {duration} · {N} token`（真实值，**不带 ≈**）。
 * - 无真实用量：`工作了 {duration}`（不显示 token，绝不编）。
 * - duration 为空（mock/无时间戳且算不出）：退化成 `工作了`（+ 可能的 token 段）。
 */
export function roundPillTitle(
  duration: string,
  realTokens: number | undefined
): string {
  const tokenLabel =
    typeof realTokens === "number" && realTokens > 0
      ? ` · ${formatTokenCount(realTokens)} token`
      : ""
  return duration ? t(NS, "round.workedWithDur", { duration, tokenLabel }) : t(NS, "round.worked", { tokenLabel })
}
