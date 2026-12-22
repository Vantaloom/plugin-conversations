// 算行高用的类型（纯类型，单测与浏览器共用）。

/** 一种字体：字号（px）、字重、是不是等宽 / 斜体。字族取样式表里的 --font-family-sans / -mono。 */
export interface FontSpec {
  size: number
  weight: number
  mono?: boolean
  italic?: boolean
}

/**
 * 一段行内内容里的一截：一串字（可带左右外边距 / 内边距 extraWidth；atomic = 整块不拆，像 chip），
 * 或者一个固定宽度的盒子（行内图标）。
 */
export type InlineRun = { text: string; font: FontSpec; extraWidth?: number; atomic?: boolean } | { box: number }

/** 量字：浏览器里是 pretext（text-measure.ts），单测里是按字数算宽的假量尺。 */
export interface TextMeasurer {
  /** 一段字（normal：中间没有硬换行；preWrap：保留空白与换行）在 maxWidth 里折成几行。没有字 = 0 行。 */
  lineCount(runs: readonly InlineRun[], maxWidth: number, preWrap?: boolean): number
  /** 不折行时最宽那一行的宽度。 */
  naturalWidth(runs: readonly InlineRun[], preWrap?: boolean): number
}

/** 算出来的高度：exact = 这一行的每一部分都按排版算得出（没有图片、公式、图表这类挂上去才知道多高的东西）。 */
export interface LayoutHeight {
  height: number
  exact: boolean
}
