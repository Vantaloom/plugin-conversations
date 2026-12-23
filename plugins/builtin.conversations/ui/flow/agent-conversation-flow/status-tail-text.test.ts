// 对话状态行文案（#120）。

import assert from "node:assert/strict"
import { test } from "node:test"

import {
  ERROR_TOOLTIP_MAX_CHARS,
  errorTooltipText,
  failedLineLabel,
  formatOutputStall,
  metaStatusCode,
  redactErrorDetail,
  retryHTTPStatus,
} from "./status-tail-text"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"

test("重试行保留故障信息，悬停和复制前隐藏凭据", () => {
  const detail = redactErrorDetail('HTTP 429 https://someone:secret@example.test/api?token=lost\nAuthorization: Bearer hidden\n{"api_key":"private"}')
  assert.match(detail, /HTTP 429/)
  assert.doesNotMatch(detail, /someone|secret|lost|hidden|private/)
})

registerMessages(NS, MESSAGES)

test("结构化状态码优先，文案兜底", () => {
  assert.equal(retryHTTPStatus(403, "chat stream failed: HTTP 502: x"), 403)
  assert.equal(retryHTTPStatus(undefined, "chat stream failed: HTTP 429: rate limited"), 429)
  assert.equal(retryHTTPStatus(undefined, "WebSocket 握手失败（HTTP 502）"), 502)
  assert.equal(retryHTTPStatus(undefined, "unexpected HTTP/1.1 504 Gateway Timeout"), 504)
  // 结构化字段不像状态码时不信它，照样看文案。
  assert.equal(retryHTTPStatus(9999, "HTTP 401 unauthorized"), 401)
  assert.equal(retryHTTPStatus("403", "no code here"), undefined)
})

test("认不出就不显示——不把别的数字当状态码", () => {
  assert.equal(retryHTTPStatus(undefined, "context deadline exceeded"), undefined)
  assert.equal(retryHTTPStatus(undefined, "HTTPS 证书错误"), undefined)
  assert.equal(retryHTTPStatus(undefined, "HTTP 4031 not a status"), undefined)
  assert.equal(retryHTTPStatus(undefined, "read tcp 1.2.3.4:443: reset"), undefined)
  assert.equal(retryHTTPStatus(undefined, undefined), undefined)
})

test("未输出：门限以下不打扰，之后按秒 / 分秒", () => {
  assert.equal(formatOutputStall(0), "")
  assert.equal(formatOutputStall(4999), "")
  assert.equal(formatOutputStall(5000), "，已经 5 秒未输出")
  assert.equal(formatOutputStall(59_999), "，已经 59 秒未输出")
  assert.equal(formatOutputStall(60_000), "，已经 1 分钟未输出")
  assert.equal(formatOutputStall(312_400), "，已经 5 分 12 秒未输出")
  assert.equal(formatOutputStall(Number.NaN), "")
})

test("tooltip 里的报错过长截断并说明", () => {
  assert.equal(errorTooltipText("  HTTP 403  "), "HTTP 403")
  const long = "x".repeat(ERROR_TOOLTIP_MAX_CHARS + 120)
  const out = errorTooltipText(long)
  assert.ok(out.startsWith("x".repeat(ERROR_TOOLTIP_MAX_CHARS)))
  assert.match(out, /还有 120 字，点击复制可得全文/)
})

test("错误行标签：真用完才说耗尽", () => {
  assert.equal(failedLineLabel({ title: "请求失败", retryAttempt: 3, retryMax: 3 }), "重试次数耗尽（3/3）")
  // 关了自动重试 / 旧事件没有计数：原标题。
  assert.equal(failedLineLabel({ title: "请求失败" }), "请求失败")
  assert.equal(failedLineLabel({ title: "请求失败", retryAttempt: 0, retryMax: 0 }), "请求失败")
  // 没重试就停了（上下文超限不重试）。
  assert.equal(failedLineLabel({ title: "请求失败", retryAttempt: 0, retryMax: 3 }), "请求失败")
  // 重试过、没用完就停了。
  assert.equal(failedLineLabel({ title: "请求失败", retryAttempt: 2, retryMax: 3 }), "请求失败（已重试 2 次）")
  assert.equal(failedLineLabel({ title: "  " }), "请求失败")
})

test("旧事件的 meta 状态码", () => {
  assert.equal(metaStatusCode("403"), 403)
  assert.equal(metaStatusCode(" 502 "), 502)
  assert.equal(metaStatusCode("压缩交接"), undefined)
  assert.equal(metaStatusCode("4031"), undefined)
  assert.equal(metaStatusCode(undefined), undefined)
})
