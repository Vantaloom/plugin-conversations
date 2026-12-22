// 视口之上的行量高后的滚动补偿（#193）。
//
// 往上滚时新挂进窗口的行先按估算高度排版，量到真实高度后它下面的所有行都要平移；
// 这些行整行都在视口之上时，scrollTop 必须补上同样的量，用户正在读的那一屏才不动。
//
// **补偿只能落在「模型已经带上这个新高度」的那一次提交里。** 量高发生在行自己的
// layout effect / ResizeObserver 里，新高度要等 setMeasuredHeights 那次重渲染才进
// 虚拟模型、才撑高内容容器。旧做法每次提交都把攒下的总增量写进 scrollTop——行挂载
// 的那一次提交（父组件的 layout effect 紧跟在子行之后跑）内容容器还是旧高度，写入被
// 浏览器夹到旧的底部；而增量基线每次提交都清空，同一行再报一次（StrictMode 重跑
// effect、ResizeObserver 首次回调）就再记一遍。合起来 = 用户往上滚一格，视口先被
// 夹回底部、再按重复的增量平移——实测正好落回新的底部（#193「往上滚老是被拉回」），
// 生产构建没有重跑，表现为整屏跳到几千像素之外。
//
// 所以按行记「从哪个高度变到哪个高度」：同一行多次回报只更新终点，不重复累计；
// 每次提交只结算模型里高度已经等于终点的那些行。

/** 一行还没结算的高度变化：模型里的旧高度 → 最近一次量到的高度。 */
export type PendingRowResize = {
  from: number
  to: number
  at: number
  /**
   * 记账那一刻行在虚拟模型里的顶边（可选）。结算复查「行是否仍整行在视口之上」
   * 必须用它而不是当时的模型偏移：同批量高里它上面那行的增量先把偏移推大，
   * 用新偏移会把「本就没进过视口」的行误判成已滚入，从而把应做的补偿丢掉
   * （pr-review 复核）。
   */
  offset?: number
  /**
   * 第一次量到高度的行、记账时顶边在视口之上但底边在视口里（跨着视口顶边）：它的估算高度不准，换成实高时增长
   * 也要补到视口上方去，否则视口里它下面的内容整体被推走（甩动停下、占位换成真行的那一帧最常见）。结算时按
   * 「顶边仍在视口之上」复查。用户点开 / 收起引起的变化不走这里（展开锚管）。
   */
  straddle?: boolean
}

/** 结算不掉的记录活多久（行被换键 / 拆组时它永远等不到模型追上，不能一直挂着）。 */
export const PENDING_ROW_RESIZE_TTL_MS = 1000

/**
 * 记一次量高。modelHeight 是此刻虚拟模型里这一行的高度；已经有记录时只挪终点
 * （起点仍是第一次回报时模型里的高度——模型没追上之前它一直是那个值）。
 */
export function notePendingRowResize(
  pending: Map<string, PendingRowResize>,
  rowKey: string,
  modelHeight: number,
  measured: number,
  now: number,
  offset?: number,
  straddle?: boolean
): void {
  const entry = pending.get(rowKey)
  if (entry) {
    entry.to = measured
    entry.at = now
    if (Math.abs(entry.to - entry.from) < 1) pending.delete(rowKey)
    return
  }
  if (Math.abs(measured - modelHeight) < 1) return
  pending.set(rowKey, { from: modelHeight, to: measured, at: now, offset, ...(straddle ? { straddle } : {}) })
}

/**
 * 结算：模型里高度已经等于终点的行，把它们的增量加起来返回并移除；模型还没追上的
 * 留到下一次提交。行不在模型里了、或者等太久的，直接丢掉（不补偿总比补错强）。
 *
 * `stillAboveViewport`（可选）在结算那一刻复查「行是否仍整行在视口之上」——记账时
 * 在视口之上、快滚一帧就进了视口：这种行的高度增长已经画在用户正看着的地方，再把
 * 增量加进 scrollTop 会把整屏内容甩走（往上滚却瞬移向下几千像素）。复查不通过的行
 * 同样丢掉不补。
 *
 * 谓词拿到整条记账（含 `from` 旧高度与 `offset` 记账时顶边）：判据是行的
 * **旧底边**（`offset + from`）是否还在视口之上。必须用记账时的 offset 与 from：
 * 行整行在上、长大到刚抵视口时增长全在折叠线以上，用新高度算会误丢必须的补偿；
 * 同批量高里前行增量已把本行偏移推大，用新偏移会把没进过视口的行误判成已滚入。
 */
export function settlePendingRowResizes(
  pending: Map<string, PendingRowResize>,
  modelHeightOf: (rowKey: string) => number | undefined,
  now: number,
  stillAboveViewport?: (rowKey: string, entry: PendingRowResize) => boolean
): number {
  let delta = 0
  for (const [rowKey, entry] of pending) {
    const height = modelHeightOf(rowKey)
    if (
      height === undefined ||
      now - entry.at > PENDING_ROW_RESIZE_TTL_MS ||
      (stillAboveViewport !== undefined && !stillAboveViewport(rowKey, entry))
    ) {
      pending.delete(rowKey)
      continue
    }
    if (Math.abs(height - entry.to) < 1) {
      delta += entry.to - entry.from
      pending.delete(rowKey)
    }
  }
  return delta
}

/**
 * 一帧滚动位移里「我们自己写 scrollTop」占掉的那一份（#283 线：速度 / 方向记账）。
 *
 * writeScrollTop 的程序化赋值同样派发原生 scroll 事件：delta 里混着补偿量（补页
 * 动辄上万像素）。直接拿它更新滚动速度 / 方向，补偿写把方向打成反方向、速度打爆，
 * 下一帧运动方向的提前量塌回静态值 → 视口滚出已渲染区，空白一帧。
 *
 * `ownDelta` 是写入方入账的滚动债（各次写入的 `value − 写入前 scrollTop` 累加）。
 * 返回其中可归入本帧位移的量：符号必须与 delta 一致、且封顶为 delta——浏览器会裁
 * 剪越界写入，原样照扣会凭空造出反向位移。调用方在一个 scroll 事件里扣完就清零
 * （首个事件交付多少算多少），不让残债跨帧重复扣。
 */
export function ownScrollDelta(input: {
  delta: number
  ownDelta: number
}): number {
  const { delta, ownDelta } = input
  if (delta === 0 || Math.sign(delta) !== Math.sign(ownDelta)) return 0
  return Math.abs(ownDelta) > Math.abs(delta) ? delta : ownDelta
}
