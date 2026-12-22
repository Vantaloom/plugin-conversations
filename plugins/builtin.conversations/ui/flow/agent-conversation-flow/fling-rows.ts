// 甩动时哪些行画真内容、哪些先画占位。纯函数。
//
// 触控板一甩，一帧就是几千像素：按速度放大的提前量（flow-window.ts）要一次挂上几十上百行真内容（Markdown、代码高亮、
// 公式、图表），压测里这样的一帧 0.3～0.5 秒，越甩越卡。可那个速度下人什么也看不清——所以甩动中新进窗口的行先画
// 一块等高的占位（几条淡色横条），已经挂着的真行照旧；停下来（这一帧没有新的滚动、或者速度降到一屏以内）时，视口里的
// 占位立刻全换成真行，窗口里视口外的那些每帧换几行，离视口近的先换。行高不变，所以换的时候内容不跳。

/** 一次滚动位移超过视口高度的这么多倍算一次「快」的滚动；连着这么多次快的才算甩动。 */
export const FLING_SCREENS = 0.6
export const FLING_STREAK = 2
/** 最后一次滚动之后这么久没有新的滚动，就算停下了（甩动的惯性滚动每帧都有事件）。 */
export const FLING_SETTLE_MS = 140
/** 没在甩动时，视口外的占位每帧最多换成真行这么多行。 */
export const UPGRADE_BUDGET = 6
/** 视口外离视口超过这么多个视口高度的占位不换（拖滚动条一跳十几万像素时窗口很大，远处的留着占位就行）。 */
export const UPGRADE_REACH_SCREENS = 1.5

/**
 * 甩动 = 刚滚过、而且连着几次都是快的。单独一次大跳（拖滚动条、按 End、程序设 scrollTop、跳到某条消息）不算：
 * 落点要立刻画真内容，后面跟着的吸底 / 锚定按真实高度算。fastStreak = 连续几次快的滚动（调用方在滚动事件里数）。
 */
export function isFlinging(input: { fastStreak: number; sinceUserScrollMs: number }): boolean {
  return input.sinceUserScrollMs < FLING_SETTLE_MS && input.fastStreak >= FLING_STREAK
}

/** 这一次滚动位移算不算「快」的（数连续快滚动的次数用）。 */
export function isFastScroll(delta: number, viewportHeight: number): boolean {
  return Math.abs(delta) > Math.max(viewportHeight, 1) * FLING_SCREENS
}

type WindowRow = { rowKey: string; offset: number; height: number }

/**
 * 这一帧窗口里哪些行画真内容。rows = 窗口里的行（按 offset 递增）；realBefore = 上一帧画了真内容的行；
 * [viewTop, viewBottom] = 视口（内容坐标）。返回真行的集合，以及还剩几行是占位（> 0 时调用方下一帧再来一次）。
 *
 * - 甩动中：只有已经挂着的真行留着，新进来的一律占位。
 * - 停着 / 慢滚：已经挂着的、和视口有交集的都是真行；离视口 1.5 屏以内的其余行按离视口中心的距离，最多再换
 *   budget 行。更远的一直是占位，也不算「还剩」（不会为它们一帧接一帧地重渲染）。
 */
export function pickRealRows(input: {
  rows: readonly WindowRow[]
  realBefore: ReadonlySet<string>
  flinging: boolean
  viewTop: number
  viewBottom: number
  budget?: number
}): { real: Set<string>; pending: number } {
  const { rows, realBefore, flinging, viewTop, viewBottom } = input
  const real = new Set<string>()
  const waiting: WindowRow[] = []
  for (const row of rows) {
    if (realBefore.has(row.rowKey)) real.add(row.rowKey)
    else if (!flinging && row.offset < viewBottom && row.offset + row.height > viewTop) real.add(row.rowKey)
    else waiting.push(row)
  }
  if (flinging) return { real, pending: waiting.length }
  const reach = (viewBottom - viewTop) * UPGRADE_REACH_SCREENS
  const near = waiting.filter((row) => row.offset < viewBottom + reach && row.offset + row.height > viewTop - reach)
  const center = (viewTop + viewBottom) / 2
  const distance = (row: WindowRow) => Math.abs(row.offset + row.height / 2 - center)
  near.sort((a, b) => distance(a) - distance(b))
  const budget = Math.min(input.budget ?? UPGRADE_BUDGET, near.length)
  for (let i = 0; i < budget; i++) real.add(near[i]!.rowKey)
  return { real, pending: near.length - budget }
}
