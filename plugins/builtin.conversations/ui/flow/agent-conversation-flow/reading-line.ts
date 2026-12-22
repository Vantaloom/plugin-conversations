// 「正在读哪一轮」的判据（时间轴高亮它、点时间轴落到它）。
//
// 一轮 = 一条用户消息 + 它后面直到下一条用户消息之前的所有内容；轮与轮的分界 = 用户消息那一行的顶边。
//
// 阅读线：视口里的一条水平线，落在哪一轮里，就是在读哪一轮。平时在视口顶下 READING_FOCUS（四分之一）处——眼睛
// 读的地方；但如果一直钉在那儿，最开头那几轮（阅读线到不了视口顶以上）和最后一屏里的几轮（阅读线到不了视口底）
// 永远轮不到。所以在滚动范围的两头各留一段（一屏高）缓冲：从最顶往下滚的第一屏里，阅读线从视口顶边平滑移到
// 四分之一处；往最底滚的最后一屏里，再从四分之一处平滑移到视口底边。这样：
//   · 阅读线在内容里的位置随 scrollTop 单调递增，从内容顶一路扫到内容底——往上滚它只会往上、往下滚只会往下，
//     每一轮（再短也）都会被它扫过，按顺序一个一个过；
//   · 滚到最顶 = 第一轮，滚到最底 = 最后一轮。
// 内容不够一屏（滚不动）时一眼全看见了，算最后一轮。

/** 阅读线平时在视口顶下多少（占视口高的比例）。 */
export const READING_FOCUS = 0.25

/**
 * 阅读线在内容坐标里的位置。scrollTop / maxScroll 是滚动位置与最大滚动距离（内容高 − 视口高），viewport 是视口高。
 * maxScroll ≤ 0（滚不动）返回 +∞（= 最后一轮）。
 */
export function readingLine(scrollTop: number, viewport: number, maxScroll: number, focus = READING_FOCUS): number {
  if (!(maxScroll > 0)) return Number.POSITIVE_INFINITY
  const s = Math.min(maxScroll, Math.max(0, scrollTop))
  // 两头的缓冲段：各一屏；滚动范围不到两屏时两段对半分，正好接上。
  const ramp = Math.min(viewport, maxScroll / 2)
  const head = ramp > 0 ? Math.min(1, s / ramp) : 1
  const tail = ramp > 0 ? Math.max(0, Math.min(1, (s - (maxScroll - ramp)) / ramp)) : 1
  return s + viewport * (focus * head + (1 - focus) * tail)
}

/**
 * 反过来：要让阅读线落在内容的 y 处，scrollTop 该是多少（点时间轴跳到某一轮：让那一轮的顶边正好在阅读线上）。
 * readingLine 单调递增，二分。落不到的（y 在内容顶之上 / 底之下）夹到 0 / maxScroll。
 */
export function scrollTopForReadingLine(y: number, viewport: number, maxScroll: number, focus = READING_FOCUS): number {
  if (!(maxScroll > 0)) return 0
  if (readingLine(0, viewport, maxScroll, focus) >= y) return 0
  if (readingLine(maxScroll, viewport, maxScroll, focus) <= y) return maxScroll
  let lo = 0
  let hi = maxScroll
  for (let i = 0; i < 40 && hi - lo > 0.25; i++) {
    const mid = (lo + hi) / 2
    if (readingLine(mid, viewport, maxScroll, focus) < y) lo = mid
    else hi = mid
  }
  return hi
}

/**
 * 阅读线落在第几轮：轮的起点（各轮顶边，升序）里最后一个 ≤ 阅读线的；阅读线在第一轮之上也算第一轮。没有轮返回 -1。
 */
export function roundAtLine(starts: readonly number[], line: number): number {
  if (starts.length === 0) return -1
  let lo = 0
  let hi = starts.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    if (starts[mid]! <= line) lo = mid + 1
    else hi = mid
  }
  return Math.max(0, lo - 1)
}

/**
 * 方向护栏：用户往下滚时当前轮只能往后、往上滚时只能往前（内容在视口外量高、补偿写 scrollTop 这类挪动不该让
 * 高亮倒着跳一下）。scrollDelta = 这次与上次判定之间 scrollTop 的变化；没滚（内容自己变了）不拦。
 */
export function guardRoundDirection(previous: number, next: number, scrollDelta: number): number {
  if (previous < 0 || next < 0) return next
  if (scrollDelta > 0.5 && next < previous) return previous
  if (scrollDelta < -0.5 && next > previous) return previous
  return next
}
