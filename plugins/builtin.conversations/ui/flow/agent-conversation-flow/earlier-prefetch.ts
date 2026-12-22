// 往上翻历史的无感补页（#70）。纯函数。
//
// 以前顶部有一个「↑ 加载更早的消息」按钮，点了才补页、等一下才出来。现在按滚动
// 方向和速度预判：离顶部还剩不到一屏半，或者按当前往上的速度不到 0.9 秒就会到顶，
// 就提前补。甩得越快提前量越大，正常阅读速度下数据总是在滚到之前就到了。
//
// 补页（往前插入一整页）之后，视口要钉在用户正看着的那一行上：以前按「内容总高
// 增加了多少」补 scrollTop，流式回复同时在底部长高时这个差值就不再等于顶部插入
// 的高度。现在按行锚定：插入前记下视口顶边上那一行和它离视口顶边的距离，插入后
// 找到同一行，把它放回同一个距离上。

import { firstRowEndingAfter, rowByKey } from "./row-index"

/** 一次滚动采样：scrollTop 与采样时刻（ms）。 */
export type ScrollSample = { top: number; at: number }

/** 速度采样超过这个间隔就视为停下来了（不拿一秒前的那次采样算速度）。 */
const SAMPLE_STALE_MS = 250
/** 预判的时间窗：按当前速度这么久之内会到顶，就现在开始补。 */
const LOOKAHEAD_MS = 900
/** 静态提前量：离顶部不到几屏就补。 */
const STATIC_SCREENS = 1.5

/**
 * 往上滚的速度（px/ms，往上为正，往下或停着为 0）。两次采样间隔太长视为停下。
 */
export function upwardVelocity(
  previous: ScrollSample | null,
  next: ScrollSample
): number {
  if (!previous) return 0
  const elapsed = next.at - previous.at
  if (elapsed <= 0 || elapsed > SAMPLE_STALE_MS) return 0
  const moved = previous.top - next.top
  return moved > 0 ? moved / elapsed : 0
}

/**
 * 该不该现在补更早的一页。scrollTop 是离内容顶部的距离（顶部那条占位也算在
 * 里面，差几十像素不影响判断）；viewportHeight ≤ 0（还没量到）时不补。
 */
export function shouldPrefetchEarlier(input: {
  scrollTop: number
  viewportHeight: number
  /** upwardVelocity 的结果。 */
  velocity: number
}): boolean {
  const { scrollTop, viewportHeight, velocity } = input
  if (!(viewportHeight > 0)) return false
  const lookahead = Math.max(
    viewportHeight * STATIC_SCREENS,
    velocity * LOOKAHEAD_MS
  )
  return scrollTop <= lookahead
}

/** 锚定用到的行字段（虚拟列表的行）。offset 相对内容容器顶边。 */
export type AnchorRow = { rowKey: string; offset: number; height: number }

/** 视口顶边上那一行 + 它的顶边离视口顶边多远（可为负：行的上半截在视口外）。 */
export type TopAnchor = { rowKey: string; delta: number }

/**
 * 找视口顶边上那一行：第一条下边缘越过视口顶边的行。contentTop 是内容容器顶边
 * 在滚动坐标里的位置（容器上面还有内边距与「更早的消息」占位）。
 */
export function findTopAnchor(
  rows: readonly AnchorRow[],
  scrollTop: number,
  contentTop: number
): TopAnchor | null {
  // 第一条下边缘越过 scrollTop - contentTop 的行（行按 offset 递增，二分；结果和从头扫相同）。
  const row = rows[firstRowEndingAfter(rows, scrollTop - contentTop)]
  return row ? { rowKey: row.rowKey, delta: contentTop + row.offset - scrollTop } : null
}

/**
 * 插入之后把锚定行放回原来的距离上：返回新的 scrollTop；锚定行已经不在了
 * （整体替换 / 折叠组重组换了键）时返回 null，调用方退回旧的补偿方式。
 */
export function scrollTopForAnchor(
  rows: readonly AnchorRow[],
  anchor: TopAnchor,
  contentTop: number
): number | null {
  const row = rowByKey(rows, anchor.rowKey)
  if (!row) return null
  return Math.max(0, contentTop + row.offset - anchor.delta)
}
