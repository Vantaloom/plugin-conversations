import type { AgentInputContextSegment, AgentInputQuota } from "../../../builtin.conversations/ui/modules/composer/api"
import type { FlatGatewayUsableModel } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"

import type { AcpQuotaWindow, AcpTrackMode } from "../modules/acp/api"

const SEGMENT_COLOR_BY_KEY: Record<string, string> = {
  system: "#6366f1",
  tools: "#8b5cf6",
  history: "#0ea5e9",
  files: "#10b981",
  attachment: "#f59e0b",
  summary: "#14b8a6",
  other: "#94a3b8",
}

export function normalizeContextWindowTokens(value: number | undefined): number {
  if (!value || !Number.isFinite(value) || value <= 0) return 0
  // Shorthand values like `128` or `200` in manual channel configs mean KiTokens (`* 1024`),
  // matching legacy Vantaloom `context-window.ts`.
  if (value > 0 && value < 1000) {
    return Math.round(value * 1024)
  }
  return Math.round(value)
}

export function resolveConversationContextWindow(params: {
  trackMode: AcpTrackMode
  isBuiltinEngine: boolean
  recordWindowTokens?: number
  modelId?: string
  gatewayModels?: readonly Pick<FlatGatewayUsableModel, "qualifiedId" | "modelId" | "contextWindow">[]
}): number {
  const fromAgent = normalizeContextWindowTokens(params.recordWindowTokens)
  const mid = (params.modelId ?? "").trim()
  const models = params.gatewayModels
  if (params.trackMode !== "custom" || !mid || !models?.length) return fromAgent

  // The saved window is a snapshot from the previous turn. Channel edits must
  // also reach idle conversations, without changing the measured token count.
  // Only external agents can independently measure a cleared channel window.
  const reported = params.isBuiltinEngine ? 0 : fromAgent
  const selected = models.find((m) => m.qualifiedId === mid)
  if (selected) return normalizeContextWindowTokens(selected.contextWindow) || reported

  // Old conversations may only carry the bare model ID. As in GatewayDriver,
  // don't pick a channel arbitrarily when the configured windows disagree.
  let window = 0
  let matched = false
  for (const model of models) {
    if (model.modelId !== mid) continue
    matched = true
    const size = normalizeContextWindowTokens(model.contextWindow)
    if (!size) continue
    if (window && window !== size) return reported
    window = size
  }
  return matched ? window || reported : fromAgent
}

export function parseMeasuredContextSegments(
  rawJson: string | undefined,
  labelForKey: (key: string) => string
): AgentInputContextSegment[] | undefined {
  const trimmed = (rawJson ?? "").trim()
  if (!trimmed || trimmed === "[]" || trimmed === "null") return undefined
  try {
    const parsed = JSON.parse(trimmed) as Array<{
      key?: string
      label?: string
      tokens?: number
    }>
    if (!Array.isArray(parsed)) return undefined
    const out: AgentInputContextSegment[] = []
    for (const item of parsed) {
      const key = (item?.key ?? "").trim() || "other"
      const tokens = typeof item?.tokens === "number" && item.tokens > 0 ? Math.round(item.tokens) : 0
      if (tokens <= 0) continue
      out.push({
        key,
        label: item?.label?.trim() || labelForKey(key),
        tokens,
        color: SEGMENT_COLOR_BY_KEY[key] ?? SEGMENT_COLOR_BY_KEY.other!,
      })
    }
    return out.length > 0 ? out : undefined
  } catch {
    return undefined
  }
}

const WEEKDAY_ZH = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"] as const
const WEEKDAY_EN = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"] as const

/**
 * Formats a quota reset timestamp (`resetsAtUnixMs`, UTC epoch milliseconds) into either a relative countdown
 * (`<24h`) or a local-timezone wall-clock time (`>=24h`), ensuring server timestamps from any timezone
 * (`Z`, `-05:00`, `+08:00`) are accurately displayed in the user's local clock.
 */
export function formatQuotaResetDetail(
  resetsAtUnixMs: number | undefined,
  nowUnixMs: number,
  locale: "zh" | "en" = "zh"
): string | undefined {
  if (!resetsAtUnixMs || !Number.isFinite(resetsAtUnixMs) || resetsAtUnixMs <= 0) {
    return undefined
  }
  const tsMs = resetsAtUnixMs < 1_000_000_000_000 ? resetsAtUnixMs * 1000 : resetsAtUnixMs
  const diffMs = tsMs - nowUnixMs
  if (diffMs <= 60_000) {
    return locale === "en" ? "Resets soon" : "即将刷新"
  }
  const totalMins = Math.ceil(diffMs / 60_000)
  if (totalMins < 60) {
    return locale === "en" ? `Resets in ${totalMins}m` : `${totalMins} 分钟后刷新`
  }
  const totalHours = Math.floor(totalMins / 60)
  const remMins = totalMins % 60
  if (totalHours < 24) {
    if (locale === "en") {
      return remMins > 0 ? `Resets in ${totalHours}h ${remMins}m` : `Resets in ${totalHours}h`
    }
    return remMins > 0 ? `${totalHours} 小时 ${remMins} 分后刷新` : `${totalHours} 小时后刷新`
  }

  const d = new Date(tsMs)
  const hh = String(d.getHours()).padStart(2, "0")
  const mm = String(d.getMinutes()).padStart(2, "0")
  if (diffMs < 7 * 24 * 3600_000) {
    const wd = locale === "en" ? WEEKDAY_EN[d.getDay()] : WEEKDAY_ZH[d.getDay()]
    return locale === "en" ? `Resets ${wd} ${hh}:${mm}` : `${wd} ${hh}:${mm} 刷新`
  }
  const mo = String(d.getMonth() + 1).padStart(2, "0")
  const day = String(d.getDate()).padStart(2, "0")
  return locale === "en" ? `Resets ${mo}-${day} ${hh}:${mm}` : `${mo}-${day} ${hh}:${mm} 刷新`
}

export function mapQuotaWindowsToComposerQuotas(
  windows: readonly AcpQuotaWindow[] | undefined,
  nowUnixMs: number,
  locale: "zh" | "en" = "zh"
): AgentInputQuota[] | undefined {
  if (!windows || windows.length === 0) return undefined
  return windows.map((w) => ({
    key: w.key,
    label: w.label,
    percent: Math.max(0, Math.min(100, w.usedPercent)),
    detail: formatQuotaResetDetail(w.resetsAtUnixMs, nowUnixMs, locale),
  }))
}
