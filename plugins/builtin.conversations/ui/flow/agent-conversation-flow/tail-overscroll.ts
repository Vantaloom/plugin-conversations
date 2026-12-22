// 对话流的「尾部可滚空白」（#85）。纯函数。
//
// 子代理画中画的顶边跟着主对话里那条子代理调用卡、底边贴输入框：往下滑 = 调用
// 卡上移 = 画中画变高。但流的可滚高度就是内容高度——子代理是在对话末尾派出去的
// 时候，滑到底调用卡还在很靠下，画中画根本拉不高。画中画开着时给流的尾部垫一段
// 空白（不算内容：在不在底部、跟随、回到底部都按真实内容的底算），够把调用卡
// 滚到目标位置；关掉时缓动滚回内容底再撤掉。

/** 内容真实底部对应的 scrollTop（不含尾部空白）。 */
export function contentBottomScrollTop(
  scrollHeight: number,
  clientHeight: number,
  overscroll: number
): number {
  return Math.max(0, scrollHeight - Math.max(0, overscroll) - clientHeight)
}

/** 解析 CSS 的 cubic-bezier(x1, y1, x2, y2)；不是这个形状返回 null。 */
export function parseCubicBezier(
  value: string
): [number, number, number, number] | null {
  const match = /^\s*cubic-bezier\(\s*([^)]*)\)\s*$/i.exec(value)
  if (!match) return null
  const parts = match[1]!.split(",").map((part) => Number(part.trim()))
  if (parts.length !== 4 || parts.some((part) => !Number.isFinite(part))) {
    return null
  }
  return parts as [number, number, number, number]
}

/**
 * 与 CSS cubic-bezier 同一条曲线的缓动函数：给进度 x∈[0,1]，回 y。滚动位置只能
 * 用 JS 逐帧写，缓动取自动效令牌（--motion-ease-standard），与 CSS 过渡同曲线。
 */
export function cubicBezierEase(
  points: readonly [number, number, number, number]
): (x: number) => number {
  const [x1, y1, x2, y2] = points
  const bezier = (t: number, p1: number, p2: number) =>
    3 * (1 - t) * (1 - t) * t * p1 + 3 * (1 - t) * t * t * p2 + t * t * t
  const slope = (t: number, p1: number, p2: number) =>
    3 * (1 - t) * (1 - t) * p1 + 6 * (1 - t) * t * (p2 - p1) + 3 * t * t * (1 - p2)
  return (x: number) => {
    if (x <= 0) return 0
    if (x >= 1) return 1
    // 牛顿迭代求 t，斜率太平时退回二分。
    let t = x
    for (let i = 0; i < 8; i += 1) {
      const error = bezier(t, x1, x2) - x
      if (Math.abs(error) < 1e-6) return bezier(t, y1, y2)
      const d = slope(t, x1, x2)
      if (Math.abs(d) < 1e-6) break
      t -= error / d
    }
    let lo = 0
    let hi = 1
    t = x
    for (let i = 0; i < 30; i += 1) {
      const value = bezier(t, x1, x2)
      if (Math.abs(value - x) < 1e-6) break
      if (value < x) lo = t
      else hi = t
      t = (lo + hi) / 2
    }
    return bezier(t, y1, y2)
  }
}
