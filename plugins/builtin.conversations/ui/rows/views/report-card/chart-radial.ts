// 汇报卡图表编译器 —— 饼 / 环。决策对齐原 sys-report 实现：降序 + 超 7 项
// 尾部合并「其他」（flint effectiveBarCount 思想，每个扇区保住可读弧长）、
// donut 中心显总计、右侧纵排图例带值与占比。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"
import {
  chColor,
  clamp,
  esc,
  fmtVal,
  isNum,
  roundSmart,
  truncLabel,
  wrapFigure,
  type ChartSpec,
  // 相对导入的理由同 chart-cartesian.ts：为了能被裸 `node --test` 直接加载。
} from "./chart-support"

type Slice = { label: string; value: number; other?: boolean }

function parseSlices(spec: ChartSpec): { slices: Slice[]; note: string } {
  const raw = Array.isArray(spec.slices)
    ? spec.slices
    : Array.isArray(spec.data)
      ? spec.data
      : []
  let slices: Slice[] = []
  for (let i = 0; i < raw.length; i += 1) {
    const s = raw[i] as { label?: unknown; name?: unknown; value?: unknown; v?: unknown } | undefined
    if (!s) continue
    const val = isNum(s.value) ? s.value : isNum(s.v) ? s.v : NaN
    if (!isNum(val) || val <= 0) continue
    slices.push({ label: String(s.label || s.name || t(NS, "chart.item", { n: i + 1 })), value: val })
  }
  if (!slices.length) throw new Error("pie/donut 需要 slices:[{label,value>0}]")
  slices.sort((a, b) => b.value - a.value)
  let note = ""
  if (slices.length > 7) {
    let rest = 0
    for (let i = 6; i < slices.length; i += 1) rest += slices[i]!.value
    note = t(NS, "chart.merged", { count: slices.length - 6 })
    slices = slices.slice(0, 6)
    slices.push({ label: t(NS, "chart.other"), value: rest, other: true })
  }
  return { slices, note }
}

const SWEEP_S = 0.9

function donutArcs(slices: Slice[], total: number, size: number, unit: string): string {
  const cx = size / 2
  const cy = size / 2
  const r1 = size / 2 - 4
  const ring = Math.max(18, Math.round(size * 0.15))
  const rm = r1 - ring / 2
  const startAngle = -Math.PI / 2
  let acc = 0
  let out = ""
  for (let i = 0; i < slices.length; i += 1) {
    const frac = slices[i]!.value / total
    const a0 = startAngle + acc * Math.PI * 2
    // 满圆弧 arc 命令退化 → 用 99.99% 收口。
    const a1 = frac >= 0.9999 ? a0 + Math.PI * 2 * 0.9999 : startAngle + (acc + frac) * Math.PI * 2
    const x0 = Math.round((cx + rm * Math.cos(a0)) * 100) / 100
    const y0 = Math.round((cy + rm * Math.sin(a0)) * 100) / 100
    const x1 = Math.round((cx + rm * Math.cos(a1)) * 100) / 100
    const y1 = Math.round((cy + rm * Math.sin(a1)) * 100) / 100
    const large = frac > 0.5 ? 1 : 0
    out +=
      `<path class="vt-sweep" pathLength="100" style="stroke-dasharray:100;stroke-dashoffset:100;` +
      `animation-delay:${Math.round(acc * SWEEP_S * 1000) / 1000}s;` +
      `animation-duration:${Math.max(0.15, Math.round(frac * SWEEP_S * 1000) / 1000)}s"` +
      ` d="M${x0} ${y0} A${rm} ${rm} 0 ${large} 1 ${x1} ${y1}" fill="none"` +
      ` stroke="${slices[i]!.other ? "var(--ch8)" : chColor(i)}" stroke-width="${ring}">` +
      `<title>${esc(`${slices[i]!.label}: ${fmtVal(slices[i]!.value, unit)}（${roundSmart(frac * 100)}%）`)}</title></path>`
    acc += frac
  }
  out +=
    `<text class="vt-fade" style="--i:2" x="${cx}" y="${cy - 2}" text-anchor="middle"` +
    ` font-size="17" font-weight="600" fill="var(--foreground)" font-variant-numeric="tabular-nums">` +
    `${esc(fmtVal(total, unit))}</text>` +
    `<text class="vt-fade" style="--i:4" x="${cx}" y="${cy + 14}" text-anchor="middle"` +
    ` font-size="10" fill="var(--muted-foreground)">${esc(t(NS, "chart.total"))}</text>`
  return out
}

function pieWedges(slices: Slice[], total: number, size: number, unit: string): string {
  const cx = size / 2
  const cy = size / 2
  const r = size / 2 - 4
  const startAngle = -Math.PI / 2
  let acc = 0
  let out = '<g class="vt-pie">'
  for (let i = 0; i < slices.length; i += 1) {
    const f = slices[i]!.value / total
    const b0 = startAngle + acc * Math.PI * 2
    const b1 = f >= 0.9999 ? b0 + Math.PI * 2 * 0.9999 : startAngle + (acc + f) * Math.PI * 2
    const px0 = Math.round((cx + r * Math.cos(b0)) * 100) / 100
    const py0 = Math.round((cy + r * Math.sin(b0)) * 100) / 100
    const px1 = Math.round((cx + r * Math.cos(b1)) * 100) / 100
    const py1 = Math.round((cy + r * Math.sin(b1)) * 100) / 100
    const lg = f > 0.5 ? 1 : 0
    out +=
      `<path class="vt-fade" style="--i:${i}" d="M${cx} ${cy} L${px0} ${py0}` +
      ` A${r} ${r} 0 ${lg} 1 ${px1} ${py1} Z" fill="${slices[i]!.other ? "var(--ch8)" : chColor(i)}"` +
      ` stroke="var(--background)" stroke-width="1.5">` +
      `<title>${esc(`${slices[i]!.label}: ${fmtVal(slices[i]!.value, unit)}（${roundSmart(f * 100)}%）`)}</title></path>`
    acc += f
  }
  return `${out}</g>`
}

export function renderPie(spec: ChartSpec, donut: boolean): string {
  const { slices, note } = parseSlices(spec)
  let total = 0
  for (const s of slices) total += s.value
  const size = clamp(isNum(spec.height) ? spec.height : 176, 140, 240)
  const unit = spec.unit ? String(spec.unit) : ""
  // 饼类不走 width:100% 响应式（.flint-pie svg{width:auto}），必须带显式
  // width/height 属性——无属性的 SVG 在 HTML 里退化为 300×150 默认尺寸。
  let out =
    `<svg viewBox="0 0 ${size} ${size}" width="${size}" height="${size}"` +
    ` xmlns="http://www.w3.org/2000/svg" role="img">`
  out += donut ? donutArcs(slices, total, size, unit) : pieWedges(slices, total, size, unit)
  out += "</svg>"
  // 饼类图例：右侧纵排，带值与占比。
  let legend = '<div class="flint-legend">'
  for (let i = 0; i < slices.length; i += 1) {
    legend +=
      `<span class="it"><i style="background:${slices[i]!.other ? "var(--ch8)" : chColor(i)}"></i>` +
      `${esc(truncLabel(slices[i]!.label, 150, 11))}<b>${esc(fmtVal(slices[i]!.value, unit))}` +
      ` · ${roundSmart((slices[i]!.value / total) * 100)}%</b></span>`
  }
  legend += "</div>"
  const body = `<div class="flint-pie">${out}${legend}</div>`
  return wrapFigure(spec, body, note)
}
