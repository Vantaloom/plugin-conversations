// 汇报卡图表编译器（0.15.29 由 sys-report 插件的 goja 侧编译器原生化到前端）
// —— 共享底座：转义/数值格式化/nice 刻度/文本宽度估计/系列归一/坐标网格/
// figure 组装。决策层技术内化自 microsoft/flint-chart（niceBounds 刻度、
// 0.62×fontSize 文本宽度估计、标签旋转与抽稀、柱状零基线等），与原插件实现
// 逐决策对齐。图表配色/动画类名与 report-kit-css.ts 的 .flint/.vt-* 锁步。

import { getLocale, type Locale, t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

/**
 * 图表编译器的输入。
 *
 * **字段必须逐个列出来，不能退回 `Record<string, unknown>`。** 它原本就是后者，
 * 于是「送进来的系列用 `data` 当键，而 normSeries 读的是 `values`」这种错误编译器
 * 一个字都不会说：系列被整个跳过 → 渲染函数抛错 → 调用方的 catch 吞掉 → 页面上
 * 落一句「图表数据不完整」。曾经就是这么把**六种图型全部**做成画不出来的
 * （bar/line/area 键名错，scatter 少 points，pie/donut 少 slices），而解析器测试、
 * 标签对账测试全绿。列出字段之后，这一整类错误变成编译期错误。
 *
 * 值仍是 `unknown`：编译器本身对每个字段都做运行时校验（isNum / Array.isArray），
 * 输入来自模型与插件，不可信。这里要的是**键名**的约束，不是值类型的约束。
 */
export interface ChartSpec {
  type?: unknown
  title?: unknown
  unit?: unknown
  xUnit?: unknown
  height?: unknown
  /** 类目轴。`labels` 是同义别名（两者都被读）。 */
  categories?: unknown
  labels?: unknown
  /** 多系列。元素形状见 ChartSeries——键是 `values`，不是 `data`。 */
  series?: unknown
  /** 单系列的简写；仅在 `series` 缺席时被读。 */
  values?: unknown
  /** 饼/环专用。缺席则 `data` 作为别名被读。 */
  slices?: unknown
  data?: unknown
  /** 散点专用。柱/折线/饼都不看它。 */
  points?: unknown
  yMin?: unknown
  yMax?: unknown
  horizontal?: unknown
  stacked?: unknown
  smooth?: unknown
  showValues?: unknown
}

export type ChartSeries = { name: string; values: unknown[] }

export function esc(s: unknown): string {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
}

export function decodeEntities(s: string): string {
  return s.replace(/&(lt|gt|amp|quot|nbsp|#39|#34);/g, (_m, k: string) => {
    if (k === "lt") return "<"
    if (k === "gt") return ">"
    if (k === "amp") return "&"
    if (k === "quot" || k === "#34") return '"'
    if (k === "#39") return "'"
    return " "
  })
}

// 文本宽度估计（px）：flint APPROX_CHAR_WIDTH_RATIO=0.62；CJK/全角 ≈ 1.0。
export function textW(s: unknown, fontSize: number): number {
  let w = 0
  const str = String(s)
  for (let i = 0; i < str.length; i += 1) {
    w += str.charCodeAt(i) >= 0x2e80 ? 1 : 0.62
  }
  return w * fontSize
}

export function truncLabel(s: unknown, maxPx: number, fontSize: number): string {
  const str = String(s)
  if (textW(str, fontSize) <= maxPx) return str
  let out = ""
  let w = 0
  for (let i = 0; i < str.length; i += 1) {
    const per = (str.charCodeAt(i) >= 0x2e80 ? 1 : 0.62) * fontSize
    if (w + per + fontSize > maxPx) break
    out += str.charAt(i)
    w += per
  }
  return `${out}…`
}

export function clamp(v: number, lo: number, hi: number): number {
  return v < lo ? lo : v > hi ? hi : v
}

export function isNum(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v)
}

export function asNum(v: unknown): number | undefined {
  return isNum(v) ? v : undefined
}

// 数值格式化：≥1e8 → 亿、≥1e4 → 万，小数按量级收敛并去尾零。
export function roundSmart(x: number): string {
  const a = Math.abs(x)
  let d: number
  if (a >= 100 || a === 0) d = 0
  else if (a >= 10) d = 1
  else if (a >= 0.01) d = 2
  else d = clamp(2 - Math.floor(Math.log(a) / Math.LN10), 3, 6)
  let s = x.toFixed(d)
  if (s.indexOf(".") >= 0) s = s.replace(/\.?0+$/, "")
  if (s === "-0") s = "0"
  return s
}

/** 大数的单位，从大到小。 */
const LARGE_UNITS: Record<Locale, readonly (readonly [string, number])[]> = {
  zh: [["亿", 1e8], ["万", 1e4]],
  en: [["B", 1e9], ["M", 1e6], ["K", 1e3]],
}

export function fmtNum(v: unknown): string {
  if (!isNum(v)) return ""
  const a = Math.abs(v)
  const [unit, size] = LARGE_UNITS[getLocale()].find(([, from]) => a >= from) ?? ["", 1]
  if (unit) return `${roundSmart(v / size)}${unit}`
  return roundSmart(v)
}

export function fmtVal(v: unknown, unit: string): string {
  const s = fmtNum(v)
  return unit ? s + unit : s
}

// ─────────────── flint niceBounds/niceNum 刻度（移植） ───────────────

function niceNum(range: number, round: boolean): number {
  const exp = Math.floor(Math.log(range) / Math.LN10)
  const frac = range / Math.pow(10, exp)
  let nf: number
  if (round) nf = frac < 1.5 ? 1 : frac < 3 ? 2 : frac < 7 ? 5 : 10
  else nf = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10
  return nf * Math.pow(10, exp)
}

export type NiceScale = { min: number; max: number; step: number; ticks: number[] }

export function niceScale(
  rawMin: number,
  rawMax: number,
  targetTicks: number
): NiceScale {
  let min = isNum(rawMin) ? rawMin : 0
  let max = isNum(rawMax) ? rawMax : 1
  if (max <= min) {
    // 退化区间（全等值/单点）：向外撑开一个有意义的窗口。
    const pad = Math.abs(min) || 1
    max = min + pad
    if (min > 0) min = 0
    else if (max < 0) max = Math.min(0, max + pad)
  }
  const step = niceNum(niceNum(max - min, false) / Math.max(1, (targetTicks || 5) - 1), true)
  const lo = Math.floor(min / step) * step
  const hi = Math.ceil(max / step) * step
  const ticks: number[] = []
  const n = Math.round((hi - lo) / step)
  for (let i = 0; i <= n; i += 1) {
    // 用整数步数回乘，避免浮点累加漂移（0.1+0.2 问题）。
    ticks.push(Math.round((lo + step * i) * 1e9) / 1e9)
  }
  return { min: lo, max: hi, step, ticks }
}

// ───────────────────────── 系列/坐标共用 ─────────────────────────

export const CHART_W = 640 // viewBox 逻辑宽（渲染时 width:100% 响应式缩放）
const PALETTE_N = 8

export function chColor(i: number): string {
  return `var(--ch${(i % PALETTE_N) + 1})`
}

export function normSeries(spec: ChartSpec): ChartSeries[] {
  const out: ChartSeries[] = []
  const rawSeries = spec.series
  if (Array.isArray(rawSeries) && rawSeries.length) {
    for (let i = 0; i < rawSeries.length && i < 6; i += 1) {
      const s = rawSeries[i] as { name?: unknown; values?: unknown } | undefined
      if (!s || !Array.isArray(s.values) || !s.values.length) continue
      out.push({ name: String(s.name || t(NS, "chart.series", { n: i + 1 })), values: s.values })
    }
  } else if (Array.isArray(spec.values) && spec.values.length) {
    out.push({ name: "", values: spec.values })
  }
  return out
}

export function chartCategories(spec: ChartSpec): string[] {
  const raw = Array.isArray(spec.categories)
    ? spec.categories
    : Array.isArray(spec.labels)
      ? spec.labels
      : []
  return raw.map(String)
}

export function seriesExtent(
  series: ChartSeries[],
  stacked: boolean
): { min: number; max: number } {
  let min = Infinity
  let max = -Infinity
  if (stacked) {
    let len = 0
    for (const s of series) len = Math.max(len, s.values.length)
    for (let j = 0; j < len; j += 1) {
      let pos = 0
      let neg = 0
      for (const s of series) {
        const v = s.values[j]
        if (!isNum(v)) continue
        if (v >= 0) pos += v
        else neg += v
      }
      if (pos > max) max = pos
      if (neg < min) min = neg
      if (pos < min) min = pos
      if (neg > max) max = neg
    }
  } else {
    for (const s of series) {
      for (const v of s.values) {
        if (!isNum(v)) continue
        if (v < min) min = v
        if (v > max) max = v
      }
    }
  }
  if (min === Infinity) {
    min = 0
    max = 1
  }
  return { min, max }
}

// Y 轴 gutter：最宽刻度标签 + 刻度留白（flint estimateYAxisGutter 思路）。
export function yGutter(ticks: number[], unit: string): number {
  let w = 0
  for (const t of ticks) {
    const lw = textW(fmtVal(t, unit), 10)
    if (lw > w) w = lw
  }
  return Math.ceil(w) + 10
}

// svgOpen 带上 `font-size="10"`：yGutter 是**按 10px 估算**左侧留白宽度的
// （见上）。汇报卡的 iframe 里 report-kit-css 把 .axis/.vlab 钉成 10px；SVG 若直接进主文档，`<text>`
// 会继承正文的 14px，标签宽出四成、向左溢出 viewBox 被硬裁（「800万」变成「00万」）。展示属性
// 优先级低于任何 CSS 规则，所以有 CSS 的那一侧行为不变，没有 CSS 的那一侧也对得上编译期的假设。
export function svgOpen(w: number, h: number): string {
  return (
    `<svg viewBox="0 0 ${w} ${h}" xmlns="http://www.w3.org/2000/svg"` +
    ` font-size="10" role="img">`
  )
}

export function gridAndAxis(
  ySc: NiceScale,
  ml: number,
  plotW: number,
  mt: number,
  plotH: number,
  unit: string
): string {
  let out = ""
  const range = ySc.max - ySc.min
  for (const t of ySc.ticks) {
    let y = mt + plotH - ((t - ySc.min) / range) * plotH
    y = Math.round(y * 10) / 10
    out +=
      `<line class="grid" x1="${ml}" y1="${y}" x2="${ml + plotW}" y2="${y}"` +
      ` stroke-width="1" opacity="${t === 0 ? "0.9" : "0.5"}"/>`
    out +=
      `<text class="axis" x="${ml - 6}" y="${y + 3.5}" text-anchor="end">` +
      `${esc(fmtVal(t, unit))}</text>`
  }
  return out
}

// ───────────────────────── figure 组装 ─────────────────────────

export function wrapFigure(spec: ChartSpec, bodyHtml: string, note: string): string {
  let out = '<figure class="flint">'
  if (spec.title) {
    out += `<figcaption class="flint-title">${esc(String(spec.title))}</figcaption>`
  }
  out += bodyHtml
  if (note) out += `<div class="flint-note">${esc(note)}</div>`
  out += "</figure>"
  return out
}

export function finishChart(
  spec: ChartSpec,
  svg: string,
  series: ChartSeries[],
  note: string
): string {
  let body = svg
  const named: number[] = []
  for (let i = 0; i < series.length; i += 1) {
    if (series[i]!.name) named.push(i)
  }
  if (named.length > 1 || (series.length > 1 && named.length === series.length)) {
    let legend = '<div class="flint-legend">'
    for (let j = 0; j < series.length; j += 1) {
      legend +=
        `<span class="it"><i style="background:${chColor(j)}"></i>` +
        `${esc(truncLabel(series[j]!.name || t(NS, "chart.series", { n: j + 1 }), 160, 11))}</span>`
    }
    legend += "</div>"
    body += legend
  }
  return wrapFigure(spec, body, note)
}
