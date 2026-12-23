// 对话状态行（ConversationStatusTail）上的小文案：未输出时长、报错气泡、重试行的状态码、落进转录的错误行标签。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

/** 在等模型、却这么久没有 token 时，状态行后面加「，已经 x 秒未输出」。 */
export const OUTPUT_STALL_THRESHOLD_MS = 5000

// 「HTTP 403」「HTTP/1.1 502」「（HTTP 429）」「HTTP 500: …」。只认 1xx–5xx 的三位数，
// 前后是词边界——「HTTPS」「HTTP 4031」都不算。
const HTTP_STATUS_PATTERN = /\bHTTP(?:\/[\d.]+)?[ :]+([1-5]\d{2})\b/

/**
 * 重试行的状态码：后端的结构化字段（`httpStatus`，从上游错误链里取出来的）优先；
 * 旧运行时没有这个字段时，退回从报错原文里认「HTTP <三位数>」。认不出 = undefined。
 */
export function retryHTTPStatus(
  structured: unknown,
  detail: string | undefined
): number | undefined {
  if (
    typeof structured === "number" &&
    Number.isInteger(structured) &&
    structured >= 100 &&
    structured <= 599
  ) {
    return structured
  }
  const match = HTTP_STATUS_PATTERN.exec(detail ?? "")
  return match ? Number(match[1]) : undefined
}

/**
 * 「，已经 x 秒未输出」。不到门限返回空串（正在输出，不打扰）。一分钟以上换成
 * 「m 分 s 秒」——「已经 312 秒」得在脑子里除一下。
 */
export function formatOutputStall(idleMs: number): string {
  if (!Number.isFinite(idleMs) || idleMs < OUTPUT_STALL_THRESHOLD_MS) {
    return ""
  }
  const seconds = Math.floor(idleMs / 1000)
  if (seconds < 60) {
    return t(NS, "tail.silentSec", { seconds })
  }
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return rest === 0
    ? t(NS, "tail.silentMin", { minutes })
    : t(NS, "tail.silentMinSec", { minutes, rest })
}

/** tooltip 里放得下的报错原文上限；更长的截断并提示复制可得全文。 */
export const ERROR_TOOLTIP_MAX_CHARS = 4000

/** Keep useful server details while removing credentials and signed URL parameters. */
export function redactErrorDetail(raw: string): string {
  return raw.trim()
    .replace(/(https?:\/\/)[^/\s@]+@/gi, "$1***@")
    .replace(/(https?:\/\/[^\s?#]+)[?#][^\s]*/gi, "$1?***")
    .replace(/((?:authorization|cookie|x-api-key)["']?\s*[:=]\s*)[^\r\n]*/gi, "$1***")
    .replace(/((?:api[_-]?key|password|access[_-]?token|refresh[_-]?token|secret|token)["']?\s*[:=]\s*["']?|\bbearer\s+)[^\s'",}&]+/gi, "$1***")
    .replace(/\bsk-[\w-]{10,}/g, "***")
}

export function errorTooltipText(detail: string): string {
  const text = detail.trim()
  if (text.length <= ERROR_TOOLTIP_MAX_CHARS) {
    return text
  }
  return `${text.slice(0, ERROR_TOOLTIP_MAX_CHARS)}…\n${t(NS, "tail.errorMore", { count: text.length - ERROR_TOOLTIP_MAX_CHARS })}`
}

/**
 * 落进转录的错误行的标签（#121）。只有这一轮**真的重试过、并且用完了**才说
 * 「重试次数耗尽」：关了自动重试、上下文超限不重试、旧事件没有计数——都只说
 * 原标题（「请求失败」）。重试过几次但没用完就停了的（比如中途撞上上下文超限）
 * 如实带上次数。
 */
export function failedLineLabel(event: {
  title?: string
  retryAttempt?: number
  retryMax?: number
}): string {
  const title = (event.title ?? "").trim() || t(NS, "error.requestFailed")
  const max = typeof event.retryMax === "number" ? event.retryMax : 0
  const done = typeof event.retryAttempt === "number" ? event.retryAttempt : 0
  if (max > 0 && done >= max) {
    return t(NS, "tail.retriesExhausted", { max })
  }
  if (max > 0 && done > 0) {
    return t(NS, "tail.retried", { title, done })
  }
  return title
}

/** 旧事件只有 meta（"403"）没有 httpStatus：meta 是三位数就当状态码。 */
export function metaStatusCode(meta: string | undefined): number | undefined {
  const value = (meta ?? "").trim()
  return /^[1-5]\d{2}$/.test(value) ? Number(value) : undefined
}
