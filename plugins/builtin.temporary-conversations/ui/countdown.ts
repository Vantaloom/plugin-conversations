// 临时会话的计时（L65，纯函数，单测直接加载）。规则与后端同一条（sdk/go/convlife/temporary.go）：
//   · 计时起点 = max(用户最后一次发提示词（没发过用创建时刻）, 成为临时会话的时刻)；
//   · 到期 = 现在 ≥ 起点 + 阈值；
//   · 名字后面显示剩余：≥ 1 天按天，不到 1 天按小时，都向上取整。

export const HOUR_MS = 3_600_000
export const DAY_MS = 24 * HOUR_MS
export const MINUTE_MS = 60_000

/** 界面上能填的清理天数（后端按分钟存，范围更宽：1 分钟 – 3650 天）。 */
export const THRESHOLD_DAYS_MIN = 1
export const THRESHOLD_DAYS_MAX = 3650

export interface TemporaryClockFields {
  createdAt?: number
  lastUserPromptAt?: number
  temporarySince?: number
  temporaryCleanupError?: string
}

/** 计时起点；连创建时刻都没有时为 undefined。 */
export function clockStart(r: TemporaryClockFields): number | undefined {
  const base = r.lastUserPromptAt ?? r.createdAt
  if (base === undefined && r.temporarySince === undefined) return undefined
  return Math.max(base ?? 0, r.temporarySince ?? 0)
}

export type Remaining = { kind: "days" | "hours"; value: number } | { kind: "expired" }

/** 离到期还有 ms 毫秒时显示什么。 */
export function remaining(ms: number): Remaining {
  if (ms <= 0) return { kind: "expired" }
  if (ms >= DAY_MS) return { kind: "days", value: Math.ceil(ms / DAY_MS) }
  return { kind: "hours", value: Math.ceil(ms / HOUR_MS) }
}

/** 后端写的没清理成功的原因："<原因码>" 或 "<原因码>: <细节>"。 */
export function parseCleanupError(raw: string): { code: string; detail: string } {
  const at = raw.indexOf(": ")
  return at < 0 ? { code: raw.trim(), detail: "" } : { code: raw.slice(0, at).trim(), detail: raw.slice(at + 2).trim() }
}

/** 这台机器的阈值：读到了是分钟数，读不到带原因。 */
export type ThresholdState = { minutes: number } | { error: string }

export type BadgeView =
  | { kind: "days" | "hours"; value: number }
  | { kind: "expired" }
  | { kind: "failed"; code: string; detail: string }
  | { kind: "unknown"; error: string }

/** 名字后面那个小标该显示什么。阈值读不到时不编一个默认值。 */
export function badgeView(r: TemporaryClockFields, threshold: ThresholdState | undefined, now: number): BadgeView {
  if (r.temporaryCleanupError) return { kind: "failed", ...parseCleanupError(r.temporaryCleanupError) }
  if (!threshold) return { kind: "unknown", error: "" }
  if ("error" in threshold) return { kind: "unknown", error: threshold.error }
  const start = clockStart(r)
  if (start === undefined) return { kind: "unknown", error: "" }
  return remaining(start + threshold.minutes * MINUTE_MS - now)
}

/** 同一个样子给同一串字（useSyncExternalStore 比较用）。 */
export function badgeKey(v: BadgeView): string {
  switch (v.kind) {
    case "days":
    case "hours":
      return `${v.kind}:${v.value}`
    case "expired":
      return "expired"
    case "failed":
      return `failed:${v.code}:${v.detail}`
    case "unknown":
      return `unknown:${v.error}`
  }
}

/** 分钟数 → 天数输入框里的字（不是整天时带小数，只有测试会设成那样）。 */
export function daysText(minutes: number): string {
  return String(Math.round((minutes / (DAY_MS / MINUTE_MS)) * 10_000) / 10_000)
}

/** 天数输入框 → 分钟数；不是 1–3650 的整数时为 null。 */
export function parseDays(raw: string): number | null {
  const text = raw.trim()
  if (!/^\d+$/.test(text)) return null
  const days = Number(text)
  if (days < THRESHOLD_DAYS_MIN || days > THRESHOLD_DAYS_MAX) return null
  return days * (DAY_MS / MINUTE_MS)
}
