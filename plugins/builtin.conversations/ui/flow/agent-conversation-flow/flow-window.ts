// 渲染窗口的几何与「这一帧的滚动算谁的」（#102）。纯函数。
//
// 起因是逐帧取证（滚动中每帧记：视口里有没有行盖住、行有没有互相错位、谁改了
// scrollTop）：非匀速滚轮 / 甩动的长会话里，偶尔会有一帧**整个视口是空的**——行
// 都渲染了，但都在别处。三种成因：
//   ① 往前插入一整页：所有 offset 整体平移（实测一次 +13596px），而窗口是按
//      上一帧的 scrollTop 裁的 ⇒ 那一帧裁出来的一段正好在视口外；
//   ② 超快滑动：浏览器一帧就滚了 700+px，固定的 480px 提前量盖不住；
//   ③ 我们自己写 scrollTop（锚定 / 吸底 / 补高）触发的 scroll 事件被当成了用户
//      在滚，于是吸底继续抢、或者反过来把用户的拖动当成程序写入。

import { rowByKey } from "./row-index"

/** 静态提前量：窗口比视口每侧多留这么多。 */
export const OVERSCAN_ENTER = 480
/** 离场余量：已经在窗口里的行要退到这么远才卸载（重内容行不来回重挂）。 */
export const OVERSCAN_EXIT = 1280
/** 快速滑动时提前量的上限（盖住再快的那一帧）。 */
export const OVERSCAN_FAST_MAX = 36000
/** 速度按上一次的 0.6 衰减：一次大跳不该让窗口一直撑大。 */
const SPEED_DECAY = 0.6
/** 提前量 = 速度 × 这个系数（一帧多的余量）。 */
const SPEED_FACTOR = 1.8

/** 一次滚动采样之后的「速度」（px/次，带衰减）。 */
export function decayedSpeed(previous: number, delta: number): number {
  return Math.max(Math.abs(delta), previous * SPEED_DECAY)
}

/**
 * 窗口某一侧的提前量：朝运动方向的那一侧按速度放大（下一帧滚到哪里都还在窗口
 * 里），背向的一侧保持静态提前量。
 */
export function overscanForSide(input: {
  speed: number
  toward: boolean
  base: number
}): number {
  const { speed, toward, base } = input
  if (!toward) return base
  return Math.min(OVERSCAN_FAST_MAX, Math.max(base, Math.round(speed * SPEED_FACTOR)))
}

/**
 * 已挂载行在「运动背向」那一侧的离场余量：高速行进时跟着速度放大，否则窗口
 * 往前推、身后行按 1280 卸载，scrollHeight 一缩一涨交替（压测高度振荡，
 * #283 遗留）。速度衰减后自然缩回 OVERSCAN_EXIT。
 */
export function retainedTrailingBase(speed: number): number {
  return Math.min(
    OVERSCAN_FAST_MAX,
    Math.max(OVERSCAN_EXIT, Math.round(speed))
  )
}

/**
 * 渲染窗口的上边缘（内容坐标）。锚定行还在就用它算——插入一整页之后 offset 整体
 * 平移，而「视口顶边是哪一行、离行顶多远」不随平移改变，于是窗口原点也不变，不会
 * 先按旧 scrollTop 画一帧空窗口再等下一帧纠正。锚定行不在了（整体替换 / 折叠组换
 * 键）返回 null，调用方退回按 scrollTop 裁。
 */
export function windowTopFromAnchor(
  anchor: { rowKey: string; delta: number } | null | undefined,
  rows: readonly { rowKey: string; offset: number }[]
): number | null {
  if (!anchor) return null
  const row = rowByKey(rows, anchor.rowKey)
  if (!row) return null
  return Math.max(0, row.offset - anchor.delta)
}

/** 这一帧的 scrollTop 是不是我们自己写的（值对得上才算）。 */
export function isOwnScrollWrite(input: {
  current: number
  written: number
  sinceWriteMs: number
  windowMs: number
}): boolean {
  const { current, written, sinceWriteMs, windowMs } = input
  return sinceWriteMs <= windowMs && Math.abs(current - written) < 1
}

/**
 * 这一段负位移是不是「头部被裁、浏览器把 scrollTop 钳到新底部」的布局钳位
 * （#283 裁剪路径）。判据纯几何：scrollHeight 本帧缩水 + scrollTop 落在新最大
 * 值上。用户自己往上滚时 scrollTop 不会贴着新底部，不会误判。
 */
export function isShrinkClamp(input: {
  delta: number
  scrollHeightBefore: number
  scrollHeightAfter: number
  scrollTop: number
  clientHeight: number
  overscroll: number
}): boolean {
  const {
    delta,
    scrollHeightBefore,
    scrollHeightAfter,
    scrollTop,
    clientHeight,
    overscroll,
  } = input
  if (delta >= -0.5) return false
  if (scrollHeightBefore - scrollHeightAfter <= 0) return false
  const maxScroll = Math.max(0, scrollHeightAfter - overscroll - clientHeight)
  return scrollTop >= maxScroll - 1
}
