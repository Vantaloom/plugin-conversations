// 几种「一行字有多高」：大多是样式表里的行高（14px × 1.6 = 22.4……），但浏览器排版按 1/64 像素取整（22.4 实际是
// 22.390625，八十行就差出一像素），还有几种跟字体的上下伸部有关——表格里一行夹了行内代码（等宽字体字号小一号、
// 基线对齐）会比纯文字高出一点，「展开全文」那一行的按钮把行撑高一点。这些和字体文件有关，换台机器、换个字体就变，
// 所以不写死：字体就绪后在页面里摆几个看不见的样例量一次（calibrateLineMetrics），量不了（没有 DOM、单测）就用按
// 样式表算的值（CSS_LINE_METRICS）。

/** 一行字的高度们（px，带小数）。 */
export interface LineMetrics {
  /** 回复正文的一行（段落、列表项）：14px × 1.6。 */
  body: number
  /** 一到六级标题的一行：字号 × 1.4。 */
  heading: readonly [number, number, number, number, number, number]
  /** 用户消息气泡的一行：13px × 1.35。 */
  user: number
  /** 气泡里「展开全文」那一行（含上外边距 4）。 */
  userToggle: number
  /** 表格的一行：行高 20 + 上下内边距 7。 */
  tableRow: number
  /** 表格里一行夹着行内代码时多出来的高度。 */
  tableCodeExtra: number
}

/** 浏览器排版的取整：长度落到 1/64 像素（向下）。 */
export function layoutUnit(px: number): number {
  return Math.floor(px * 64 + 1e-6) / 64
}

/** 按样式表算的值（量不了的时候用）。 */
export const CSS_LINE_METRICS: LineMetrics = {
  body: layoutUnit(14 * 1.6),
  heading: [24, 20, 18, 16, 14, 13].map((size) => layoutUnit(size * 1.4)) as unknown as LineMetrics["heading"],
  user: layoutUnit(13 * 1.35),
  userToggle: 4 + layoutUnit(11 * 1.5),
  tableRow: 20 + 14,
  tableCodeExtra: 0,
}

let calibrated: { version: number; metrics: LineMetrics } | null = null

/**
 * 在页面里量一次（字体就绪以后调；version = 量宽版本，换了就重量）。只建几个看不见的元素、量完就删，一次强制排版。
 */
export function calibrateLineMetrics(version: number): LineMetrics {
  if (calibrated && calibrated.version === version) return calibrated.metrics
  if (typeof document === "undefined" || !document.body) return CSS_LINE_METRICS
  const host = document.createElement("div")
  host.setAttribute("aria-hidden", "true")
  host.style.cssText = "position:absolute;left:-10000px;top:0;width:600px;visibility:hidden;pointer-events:none;contain:layout style"
  // 每个样例：要量的那个元素用 data-m 标出来。行数用十行量（按 1/64 取整后的误差被摊薄，读得出精确的单行高）。
  const tenLines = (inner: string) => Array.from({ length: 10 }, () => inner).join("<br>")
  host.innerHTML = [
    `<div class="vtl-agent-markdown"><p data-m="body">${tenLines("字 a")}</p></div>`,
    ...[1, 2, 3, 4, 5, 6].map((depth) => `<div class="vtl-agent-markdown"><h${depth} data-m="h${depth}">${tenLines("字 a")}</h${depth}></div>`),
    `<div class="vtl-agent-user-message"><div class="vtl-agent-user-message-body" data-m="user">${Array.from({ length: 10 }, () => "字 a").join("\n")}</div></div>`,
    `<div class="vtl-agent-user-message" data-m="bubble"><div class="vtl-agent-user-message-body">字 a</div></div>`,
    `<div class="vtl-agent-user-message" data-m="bubble-toggle"><div class="vtl-agent-user-message-body">字 a</div><button type="button" class="vtl-agent-user-message-toggle">字 a<svg width="12" height="12"></svg></button></div>`,
    `<div class="vtl-agent-markdown"><div class="vtl-md-table"><div class="vtl-md-table-scroll"><table><tbody><tr data-m="tr"><td>字 a</td></tr><tr data-m="tr-code"><td>字 a <code>a()</code></td></tr></tbody></table></div></div></div>`,
  ].join("")
  document.body.appendChild(host)
  const height = (name: string) => host.querySelector(`[data-m="${name}"]`)?.getBoundingClientRect().height ?? NaN
  const ten = (name: string) => height(name) / 10
  const measured: LineMetrics = {
    body: ten("body"),
    heading: [1, 2, 3, 4, 5, 6].map((depth) => ten(`h${depth}`)) as unknown as LineMetrics["heading"],
    user: ten("user"),
    userToggle: height("bubble-toggle") - height("bubble"),
    tableRow: height("tr"),
    tableCodeExtra: height("tr-code") - height("tr"),
  }
  host.remove()
  // 任何一项量不出来（样式没加载、被别的样式改坏）就整套用算的值，别拿半套数去算。
  const values = [measured.body, ...measured.heading, measured.user, measured.userToggle, measured.tableRow, measured.tableCodeExtra]
  const metrics = values.every((value) => Number.isFinite(value) && value >= 0) && measured.body > 0 ? measured : CSS_LINE_METRICS
  calibrated = { version, metrics }
  return metrics
}
