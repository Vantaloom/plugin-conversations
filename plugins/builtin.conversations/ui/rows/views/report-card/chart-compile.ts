// 汇报卡图表编译器 —— 派发入口：把正文里的 <pre class="flint">{JSON}</pre>
// 数据块编译成主题化动画 SVG。历史 sys-report 事件的 html 在插件侧已展开
// （不含 flint 占位块），本函数对其天然幂等。单块解析失败降级为带原因的
// 错误块（原始 spec 收在 details 里可自查），绝不炸整卡。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"
import {
  renderBar,
  renderLine,
  renderScatter,
} from "./chart-cartesian"
import { renderPie } from "./chart-radial"
import {
  decodeEntities,
  esc,
  type ChartSpec,
} from "./chart-support"

const MAX_CHARTS = 8

function renderChart(spec: unknown): string {
  if (!spec || typeof spec !== "object" || Array.isArray(spec)) {
    throw new Error("spec 必须是 JSON 对象")
  }
  const chart = spec as ChartSpec
  const type = String(chart.type || "").toLowerCase()
  if (type === "bar") return renderBar(chart)
  if (type === "line") return renderLine(chart, false)
  if (type === "area") return renderLine(chart, true)
  if (type === "pie") return renderPie(chart, false)
  if (type === "donut") return renderPie(chart, true)
  if (type === "scatter") return renderScatter(chart)
  throw new Error(`未知图表 type "${type}"（支持 bar/line/area/pie/donut/scatter）`)
}

function chartErrorBlock(reason: string, rawSpec: string): string {
  return (
    `<div class="chart-error"><b>${esc(t(NS, "chart.failed"))}</b><div class="small muted">${esc(reason)}</div>` +
    (rawSpec
      ? `<details><summary class="small">${esc(t(NS, "chart.source"))}</summary><pre>${esc(rawSpec)}</pre></details>`
      : "") +
    "</div>"
  )
}

/** 把正文里的 flint 数据块编译成 SVG 图表；无数据块时原样返回。 */
export function transformReportCharts(html: string): string {
  let count = 0
  return html.replace(
    /<pre\s+class=(?:"flint"|'flint'|flint\b)[^>]*>([\s\S]*?)<\/pre>/gi,
    (_whole, body: string) => {
      count += 1
      if (count > MAX_CHARTS) {
        return chartErrorBlock(t(NS, "chart.tooMany", { max: MAX_CHARTS }), "")
      }
      const raw = decodeEntities(body).trim()
      try {
        return renderChart(JSON.parse(raw))
      } catch (error) {
        return chartErrorBlock(
          String(error instanceof Error ? error.message : error),
          raw
        )
      }
    }
  )
}
