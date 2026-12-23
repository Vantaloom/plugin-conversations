// 汇报卡图表编译器 —— 直角坐标系渲染器（柱/条/折线/面积/散点）。决策逐条
// 对齐原 sys-report goja 实现：柱状零基线、类目≥9 或标签过长自动切横条、
// 标签旋转与抽稀、横条弹性行高（pressure^0.5）、折线 null 断点分段。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"
import {
  CHART_W,
  chartCategories,
  chColor,
  clamp,
  esc,
  finishChart,
  fmtVal,
  gridAndAxis,
  isNum,
  niceScale,
  normSeries,
  seriesExtent,
  svgOpen,
  textW,
  truncLabel,
  yGutter,
  type ChartSeries,
  type ChartSpec,
  type NiceScale,
  // 相对导入（本目录内唯一的例外）：包的 exports 把 `./components/*` 映射成
  // [".tsx", ".ts"] 数组，而 Node 的解析器对**文件不存在**并不回退到下一项，
  // 于是走别名就无法用裸 `node --test` 加载这些纯函数模块。图表编译器是纯
  // 字符串 in/out 的叶子模块，正是最该被直接测的那类——它此前一条测试都没有，
  // 结果有一回送错一个键名（data vs values）导致每张图都画不出来，全链路
  // 没有一层喊。
} from "./chart-support"

// ───────────────────────── 柱状图（纵/横） ─────────────────────────

export function renderBar(spec: ChartSpec): string {
  let cats = chartCategories(spec)
  const series = normSeries(spec)
  if (!cats.length || !series.length) throw new Error("bar 需要 categories 与 series[].values")
  let n = cats.length
  // 溢出裁剪（flint computeOverflow）：横向逐条有高度预算，纵向有最小步宽。
  let note = ""
  if (n > 40) {
    cats = cats.slice(0, 40)
    const omitted = n - 40
    n = 40
    for (let si = 0; si < series.length; si += 1) {
      series[si] = { name: series[si]!.name, values: series[si]!.values.slice(0, 40) }
    }
    note = t(NS, "chart.truncated", { count: omitted })
  }
  let maxLabW = 0
  for (const cat of cats) {
    const lw = textW(cat, 10)
    if (lw > maxLabW) maxLabW = lw
  }
  // 自动横条（flint 推荐语义：类目多或标签长 → 横向，标签横排永远可读）。
  let horizontal = spec.horizontal
  if (horizontal !== true && horizontal !== false) {
    horizontal = n >= 9 || maxLabW > 84
  }
  const stacked = spec.stacked === true && series.length > 1
  const ext = seriesExtent(series, stacked)
  // 柱状图零基线（flint zero 决策：bar 必含零）。
  const ySc = niceScale(
    isNum(spec.yMin) ? spec.yMin : Math.min(0, ext.min),
    isNum(spec.yMax) ? spec.yMax : Math.max(0, ext.max),
    5
  )
  const unit = spec.unit ? String(spec.unit) : ""
  const showVals = spec.showValues !== false && n * (stacked ? 1 : series.length) <= 14
  return horizontal
    ? renderBarH(spec, cats, series, ySc, unit, stacked, showVals, note)
    : renderBarV(spec, cats, series, ySc, unit, stacked, showVals, note, maxLabW)
}

type BarGeomV = {
  ml: number
  mt: number
  step: number
  inner: number
  laneW: number
  laneGap: number
  yOf: (v: number) => number
  zeroY: number
}

// 纵向柱身 + 数值标签（renderBarV 的单类目内循环，拆出保函数体量）。
function barColumnV(
  geom: BarGeomV,
  cats: string[],
  series: ChartSeries[],
  i: number,
  stacked: boolean,
  showVals: boolean,
  unit: string,
  ySc: NiceScale,
  idxStart: number
): { out: string; idx: number } {
  const { step, inner, laneW, laneGap, yOf, zeroY, ml } = geom
  const x0 = ml + i * step + step * 0.1
  let posAcc = 0
  let negAcc = 0
  let idx = idxStart
  let out = ""
  for (let si = 0; si < series.length; si += 1) {
    const v = series[si]!.values[i]
    if (!isNum(v) || v === 0) continue
    const bx = stacked ? x0 : x0 + si * (laneW + laneGap)
    let y: number
    let h: number
    if (stacked) {
      if (v >= 0) {
        y = yOf(posAcc + v)
        h = yOf(posAcc) - y
        posAcc += v
      } else {
        y = yOf(negAcc)
        h = yOf(negAcc + v) - y
        negAcc += v
      }
    } else if (v >= 0) {
      y = yOf(Math.min(v, ySc.max))
      h = zeroY - y
    } else {
      y = zeroY
      h = yOf(Math.max(v, ySc.min)) - y
    }
    if (h < 0.75) h = 0.75
    out +=
      `<rect class="vt-bar${v < 0 ? " dn" : ""}" style="--i:${idx}" x="${Math.round(bx * 10) / 10}"` +
      ` y="${y}" width="${Math.round(laneW * 10) / 10}" height="${Math.round(h * 10) / 10}" rx="2"` +
      ` fill="${chColor(si)}"><title>${esc(
        cats[i] + (series[si]!.name ? ` · ${series[si]!.name}` : "") + `: ${fmtVal(v, unit)}`
      )}</title></rect>`
    idx += 1
  }
  // 数值标签（非堆叠 ≤14 根时；堆叠标总和）。
  if (showVals) {
    if (stacked) {
      const labelV = posAcc !== 0 || negAcc === 0 ? posAcc : negAcc
      const lx = x0 + inner / 2
      out +=
        `<text class="vlab vt-fade" style="--i:${i}" x="${Math.round(lx * 10) / 10}"` +
        ` y="${yOf(Math.max(0, labelV)) - 4}" text-anchor="middle">${esc(fmtVal(labelV, unit))}</text>`
    } else {
      for (let si = 0; si < series.length; si += 1) {
        const v = series[si]!.values[i]
        if (!isNum(v)) continue
        const lx = x0 + si * (laneW + laneGap) + laneW / 2
        out +=
          `<text class="vlab vt-fade" style="--i:${i * series.length + si}"` +
          ` x="${Math.round(lx * 10) / 10}" y="${v >= 0 ? yOf(v) - 4 : yOf(v) + 11}"` +
          ` text-anchor="middle">${esc(fmtVal(v, unit))}</text>`
      }
    }
  }
  return { out, idx }
}

function renderBarV(
  spec: ChartSpec,
  cats: string[],
  series: ChartSeries[],
  ySc: NiceScale,
  unit: string,
  stacked: boolean,
  showVals: boolean,
  note: string,
  maxLabW: number
): string {
  const n = cats.length
  const ml = yGutter(ySc.ticks, unit)
  const mr = 8
  const mt = showVals ? 16 : 8
  const plotW = CHART_W - ml - mr
  const step = plotW / n
  // 标签旋转决策（flint compute-layout：最宽标签超过带宽 → -45°）。
  const rotate = maxLabW > step - 6
  const mb = rotate ? Math.ceil(clamp(maxLabW * 0.71 + 16, 24, 74)) : 20
  const plotH = clamp(isNum(spec.height) ? spec.height : 190, 110, 300)
  const H = mt + plotH + mb
  const range = ySc.max - ySc.min
  const yOf = (v: number) =>
    Math.round((mt + plotH - ((v - ySc.min) / range) * plotH) * 10) / 10
  const geom: BarGeomV = {
    ml,
    mt,
    step,
    inner: step * 0.8,
    laneGap: stacked || series.length <= 1 ? 0 : 3,
    laneW: 0,
    yOf,
    zeroY: yOf(clamp(0, ySc.min, ySc.max)),
  }
  const lanes = stacked ? 1 : series.length
  geom.laneW = (geom.inner - (lanes - 1) * geom.laneGap) / lanes
  let out = svgOpen(CHART_W, H)
  out += gridAndAxis(ySc, ml, plotW, mt, plotH, unit)
  let idx = 0
  for (let i = 0; i < n; i += 1) {
    const col = barColumnV(geom, cats, series, i, stacked, showVals, unit, ySc, idx)
    out += col.out
    idx = col.idx
  }
  // X 类目标签：旋转时按 14px/标签抽稀（flint 子集抽稀思路）。
  const every = rotate ? Math.max(1, Math.ceil(14 / step)) : 1
  for (let i = 0; i < n; i += 1) {
    if (i % every !== 0) continue
    const cx = Math.round((ml + i * step + step / 2) * 10) / 10
    const label = truncLabel(cats[i], rotate ? 96 : Math.max(step + 8, 24), 10)
    out += rotate
      ? `<text class="axis" x="${cx}" y="${mt + plotH + 12}" text-anchor="end"` +
        ` transform="rotate(-45 ${cx} ${mt + plotH + 12})">${esc(label)}</text>`
      : `<text class="axis" x="${cx}" y="${mt + plotH + 14}" text-anchor="middle">${esc(label)}</text>`
  }
  out += "</svg>"
  return finishChart(spec, out, series, note)
}

function renderBarH(
  spec: ChartSpec,
  cats: string[],
  series: ChartSeries[],
  ySc: NiceScale,
  unit: string,
  stacked: boolean,
  showVals: boolean,
  note: string
): string {
  const n = cats.length
  // 弹性行高（flint spring model：pressure^0.5 收缩，min 16）。
  let step = 26
  const pressure = (n * step * (stacked ? 1 : series.length)) / 480
  if (pressure > 1) step = Math.max(16, step / Math.pow(pressure, 0.5))
  const laneH = stacked ? step * 0.62 : (step * 0.72) / series.length
  let labelW = 0
  for (const cat of cats) {
    const lw = textW(cat, 10)
    if (lw > labelW) labelW = lw
  }
  const ml = Math.ceil(clamp(labelW + 10, 40, CHART_W * 0.34))
  const mr = 54 // 行尾数值标签留白
  const mt = 6
  const plotW = CHART_W - ml - mr
  const plotH = n * step
  const H = mt + plotH + 22
  const range = ySc.max - ySc.min
  const xOf = (v: number) => Math.round((ml + ((v - ySc.min) / range) * plotW) * 10) / 10
  const zeroX = xOf(clamp(0, ySc.min, ySc.max))
  let out = svgOpen(CHART_W, H)
  // 纵向网格（值轴在 X）。
  for (const t of ySc.ticks) {
    const gx = xOf(t)
    out +=
      `<line class="grid" x1="${gx}" y1="${mt}" x2="${gx}" y2="${mt + plotH}"` +
      ` stroke-width="1" opacity="${t === 0 ? "0.9" : "0.45"}"/>` +
      `<text class="axis" x="${gx}" y="${mt + plotH + 13}" text-anchor="middle">${esc(fmtVal(t, unit))}</text>`
  }
  let idx = 0
  for (let i = 0; i < n; i += 1) {
    const rowY = mt + i * step
    // 类目标签（横排永远可读——这正是自动切横条的意义）。
    out +=
      `<text class="axis" x="${ml - 8}" y="${Math.round((rowY + step / 2 + 3.5) * 10) / 10}"` +
      ` text-anchor="end">${esc(truncLabel(cats[i], ml - 12, 10))}</text>`
    let posAcc = 0
    let negAcc = 0
    for (let si = 0; si < series.length; si += 1) {
      const v = series[si]!.values[i]
      if (!isNum(v) || v === 0) continue
      const by = stacked ? rowY + (step - laneH) / 2 : rowY + step * 0.14 + si * laneH
      let x: number
      let w: number
      if (stacked) {
        if (v >= 0) {
          x = xOf(posAcc)
          w = xOf(posAcc + v) - x
          posAcc += v
        } else {
          x = xOf(negAcc + v)
          w = xOf(negAcc) - x
          negAcc += v
        }
      } else if (v >= 0) {
        x = zeroX
        w = xOf(Math.min(v, ySc.max)) - zeroX
      } else {
        x = xOf(Math.max(v, ySc.min))
        w = zeroX - x
      }
      if (w < 0.75) w = 0.75
      out +=
        `<rect class="vt-barx" style="--i:${idx}" x="${x}" y="${Math.round(by * 10) / 10}"` +
        ` width="${Math.round(w * 10) / 10}" height="${Math.round(laneH * 10) / 10}" rx="2"` +
        ` fill="${chColor(si)}"><title>${esc(
          cats[i] + (series[si]!.name ? ` · ${series[si]!.name}` : "") + `: ${fmtVal(v, unit)}`
        )}</title></rect>`
      idx += 1
    }
    if (showVals && !stacked) {
      for (let si = 0; si < series.length; si += 1) {
        const v = series[si]!.values[i]
        if (!isNum(v)) continue
        const vy = Math.round((rowY + step * 0.14 + si * laneH + laneH / 2 + 3.5) * 10) / 10
        out += v >= 0
          ? `<text class="vlab vt-fade" style="--i:${i}" x="${xOf(Math.min(v, ySc.max)) + 5}" y="${vy}">${esc(fmtVal(v, unit))}</text>`
          : `<text class="vlab vt-fade" style="--i:${i}" x="${xOf(Math.max(v, ySc.min)) - 5}" y="${vy}" text-anchor="end">${esc(fmtVal(v, unit))}</text>`
      }
    } else if (showVals && stacked) {
      const total = posAcc !== 0 || negAcc === 0 ? posAcc : negAcc
      out +=
        `<text class="vlab vt-fade" style="--i:${i}" x="${xOf(Math.max(0, total)) + 5}"` +
        ` y="${Math.round((rowY + step / 2 + 3.5) * 10) / 10}">${esc(fmtVal(total, unit))}</text>`
    }
  }
  out += "</svg>"
  return finishChart(spec, out, series, note)
}

// ───────────────────────── 折线 / 面积 ─────────────────────────

type Pt = [number, number]

// Catmull-Rom → cubic bezier（平滑曲线，张力 1/6 经典系数）。
function smoothPath(pts: Pt[]): string {
  if (pts.length < 3) return linePath(pts)
  let d = `M${pts[0]![0]} ${pts[0]![1]}`
  for (let i = 0; i < pts.length - 1; i += 1) {
    const p0 = pts[i === 0 ? 0 : i - 1]!
    const p1 = pts[i]!
    const p2 = pts[i + 1]!
    const p3 = pts[i + 2 < pts.length ? i + 2 : i + 1]!
    const c1x = Math.round((p1[0] + (p2[0] - p0[0]) / 6) * 10) / 10
    const c1y = Math.round((p1[1] + (p2[1] - p0[1]) / 6) * 10) / 10
    const c2x = Math.round((p2[0] - (p3[0] - p1[0]) / 6) * 10) / 10
    const c2y = Math.round((p2[1] - (p3[1] - p1[1]) / 6) * 10) / 10
    d += `C${c1x} ${c1y} ${c2x} ${c2y} ${p2[0]} ${p2[1]}`
  }
  return d
}

function linePath(pts: Pt[]): string {
  let d = ""
  for (let i = 0; i < pts.length; i += 1) {
    d += `${i === 0 ? "M" : "L"}${pts[i]![0]} ${pts[i]![1]}`
  }
  return d
}

export function renderLine(spec: ChartSpec, isArea: boolean): string {
  const cats = chartCategories(spec)
  const series = normSeries(spec)
  if (!cats.length || !series.length) throw new Error("line/area 需要 categories 与 series[].values")
  const n = cats.length
  const ext = seriesExtent(series, false)
  // 折线不强制零基线（flint zero 决策）；面积图有填充语义 → 含零。
  const ySc = niceScale(
    isNum(spec.yMin) ? spec.yMin : isArea ? Math.min(0, ext.min) : ext.min,
    isNum(spec.yMax) ? spec.yMax : isArea ? Math.max(0, ext.max) : ext.max,
    5
  )
  const unit = spec.unit ? String(spec.unit) : ""
  const ml = yGutter(ySc.ticks, unit)
  const mt = 10
  const plotW = CHART_W - ml - 12
  const plotH = clamp(isNum(spec.height) ? spec.height : 190, 110, 300)
  const H = mt + plotH + 22
  const range = ySc.max - ySc.min
  const stepX = n > 1 ? plotW / (n - 1) : 0
  const ptOf = (i: number, v: number): Pt => [
    Math.round((n > 1 ? ml + i * stepX : ml + plotW / 2) * 10) / 10,
    Math.round((mt + plotH - ((v - ySc.min) / range) * plotH) * 10) / 10,
  ]
  const smooth = spec.smooth !== false
  let out = svgOpen(CHART_W, H)
  out += gridAndAxis(ySc, ml, plotW, mt, plotH, unit)
  const baseY = mt + plotH - ((clamp(0, ySc.min, ySc.max) - ySc.min) / range) * plotH
  let dotCount = 0
  for (let si = 0; si < series.length; si += 1) {
    // null 断点 → 逐段绘制（诚实的缺口，不跨 null 连线）。
    const segs: Pt[][] = []
    let cur: Pt[] = []
    for (let i = 0; i < n; i += 1) {
      const v = series[si]!.values[i]
      if (isNum(v)) cur.push(ptOf(i, v))
      else if (cur.length) {
        segs.push(cur)
        cur = []
      }
    }
    if (cur.length) segs.push(cur)
    for (const pts of segs) {
      if (pts.length < 2) continue
      const d = smooth ? smoothPath(pts) : linePath(pts)
      if (isArea) {
        out +=
          `<path class="vt-fade" style="--i:${si}" d="${d} L${pts[pts.length - 1]![0]} ` +
          `${Math.round(baseY * 10) / 10} L${pts[0]![0]} ${Math.round(baseY * 10) / 10} Z"` +
          ` fill="${chColor(si)}" opacity="0.13" stroke="none"/>`
      }
      out +=
        `<path class="vt-draw" style="--i:${si}" pathLength="1000" d="${d}" fill="none"` +
        ` stroke="${chColor(si)}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>`
    }
    // 数据点（总点数适中才画，flint 密度思路的低配版）。
    if (n * series.length <= 48) {
      for (let i = 0; i < n; i += 1) {
        const v = series[si]!.values[i]
        if (!isNum(v)) continue
        const p = ptOf(i, v)
        out +=
          `<circle class="vt-dot" style="--i:${dotCount}" cx="${p[0]}" cy="${p[1]}" r="2.6"` +
          ` fill="${chColor(si)}"><title>${esc(
            cats[i] + (series[si]!.name ? ` · ${series[si]!.name}` : "") + `: ${fmtVal(v, unit)}`
          )}</title></circle>`
        dotCount += 1
      }
    }
  }
  // 单序列少点时标数值。
  if (series.length === 1 && n <= 12 && spec.showValues !== false) {
    for (let i = 0; i < n; i += 1) {
      const v = series[0]!.values[i]
      if (!isNum(v)) continue
      const pp = ptOf(i, v)
      out +=
        `<text class="vlab vt-fade" style="--i:${i}" x="${pp[0]}" y="${pp[1] - 7}"` +
        ` text-anchor="middle">${esc(fmtVal(v, unit))}</text>`
    }
  }
  // X 标签抽稀：每 k 个显示一个（k 由最宽标签 + 14px 间隙决定）。
  let maxLabW = 0
  for (const cat of cats) {
    const lw = textW(cat, 10)
    if (lw > maxLabW) maxLabW = lw
  }
  const every = n > 1 ? Math.max(1, Math.ceil((maxLabW + 14) / stepX)) : 1
  for (let i = 0; i < n; i += 1) {
    if (i % every !== 0) continue
    const px = Math.round((n > 1 ? ml + i * stepX : ml + plotW / 2) * 10) / 10
    const anchor = i === 0 ? "start" : i >= n - every ? "end" : "middle"
    out +=
      `<text class="axis" x="${px}" y="${mt + plotH + 14}" text-anchor="${anchor}">` +
      `${esc(truncLabel(cats[i], 110, 10))}</text>`
  }
  out += "</svg>"
  return finishChart(spec, out, series, "")
}

// ───────────────────────── 散点 ─────────────────────────

export function renderScatter(spec: ChartSpec): string {
  const raw = Array.isArray(spec.points) ? spec.points : []
  const groups: Record<string, Pt[]> = {}
  const order: string[] = []
  for (let i = 0; i < raw.length && i < 400; i += 1) {
    const p = raw[i]
    let x: unknown
    let y: unknown
    let key = ""
    if (Array.isArray(p)) {
      x = p[0]
      y = p[1]
    } else if (p && typeof p === "object") {
      const obj = p as { x?: unknown; y?: unknown; series?: unknown }
      x = obj.x
      y = obj.y
      key = obj.series ? String(obj.series) : ""
    } else continue
    if (!isNum(x) || !isNum(y)) continue
    if (!Object.prototype.hasOwnProperty.call(groups, key)) {
      groups[key] = []
      order.push(key)
    }
    groups[key]!.push([x, y])
  }
  if (!order.length) throw new Error("scatter 需要 points:[[x,y]] 或 [{x,y,series?}]")
  let xMin = Infinity
  let xMax = -Infinity
  let yMin = Infinity
  let yMax = -Infinity
  for (const key of order) {
    for (const [x, y] of groups[key]!) {
      if (x < xMin) xMin = x
      if (x > xMax) xMax = x
      if (y < yMin) yMin = y
      if (y > yMax) yMax = y
    }
  }
  const xSc = niceScale(xMin, xMax, 6)
  const ySc = niceScale(
    isNum(spec.yMin) ? spec.yMin : yMin,
    isNum(spec.yMax) ? spec.yMax : yMax,
    5
  )
  const unit = spec.unit ? String(spec.unit) : ""
  const ml = yGutter(ySc.ticks, unit)
  const mt = 10
  const plotW = CHART_W - ml - 12
  const plotH = clamp(isNum(spec.height) ? spec.height : 210, 130, 300)
  const H = mt + plotH + 24
  let out = svgOpen(CHART_W, H)
  out += gridAndAxis(ySc, ml, plotW, mt, plotH, unit)
  const xRange = xSc.max - xSc.min
  for (const t of xSc.ticks) {
    const tx = Math.round((ml + ((t - xSc.min) / xRange) * plotW) * 10) / 10
    out +=
      `<text class="axis" x="${tx}" y="${mt + plotH + 14}" text-anchor="middle">` +
      `${esc(fmtNumWithUnit(t, spec))}</text>`
  }
  let idx = 0
  for (let k = 0; k < order.length; k += 1) {
    for (const [x, y] of groups[order[k]!]!) {
      const px = Math.round((ml + ((x - xSc.min) / xRange) * plotW) * 10) / 10
      const py = Math.round((mt + plotH - ((y - ySc.min) / (ySc.max - ySc.min)) * plotH) * 10) / 10
      out +=
        `<circle class="vt-dot" style="--i:${Math.min(idx, 60)}" cx="${px}" cy="${py}" r="3"` +
        ` fill="${chColor(k)}" fill-opacity="0.85"><title>${esc(
          (order[k] ? `${order[k]} · ` : "") + `(${fmtVal(x, "")}, ${fmtVal(y, unit)})`
        )}</title></circle>`
      idx += 1
    }
  }
  out += "</svg>"
  const series: ChartSeries[] = []
  if (order.length > 1 || (order.length === 1 && order[0])) {
    for (let k = 0; k < order.length; k += 1) {
      series.push({ name: order[k] || t(NS, "chart.series", { n: k + 1 }), values: [] })
    }
  }
  return finishChart(spec, out, series, "")
}

function fmtNumWithUnit(v: number, spec: ChartSpec): string {
  return fmtVal(v, "") + (spec.xUnit ? String(spec.xUnit) : "")
}
