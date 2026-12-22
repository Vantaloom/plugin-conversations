// 文字量宽（只在浏览器里用）：pretext 用浏览器自己的字体引擎量每一小段字的宽度（canvas measureText，不碰 DOM、
// 不触发重排），折行按 CSS 的规则自己算。对话流靠它在一行挂上去之前就知道它多高（row-layout.ts）。
//
//   · 字体族取样式表里的 --font-family-sans / --font-family-mono（和 DOM 用的是同一串），字号 / 字重按 CSS 换算好传进来；
//   · 字体没加载完之前量出来的是后备字体的宽度——等 document.fonts 把要用的几种字重都加载完才算「就绪」，就绪前
//     调用方退回估高；就绪那一刻清掉 pretext 的缓存、版本号 +1，已经算过的行按新版本重算；
//   · 准备好的段落（prepare 的结果）按「内容 + 字体」缓存，只留最近的一批；宽度变了只重跑折行（纯算术）。

import { clearCache, layout, measureLineStats, prepare, type PreparedText } from "@chenglou/pretext"
import {
  measureRichInlineStats,
  prepareRichInline,
  type PreparedRichInline,
  type RichInlineBox,
  type RichInlineItem,
} from "@chenglou/pretext/rich-inline"

import type { FontSpec, InlineRun, TextMeasurer } from "./types"

let families: { sans: string; mono: string } | null = null

function fontFamilies() {
  if (families) return families
  const style = getComputedStyle(document.documentElement)
  families = {
    sans: style.getPropertyValue("--font-family-sans").trim() || "sans-serif",
    mono: style.getPropertyValue("--font-family-mono").trim() || "monospace",
  }
  return families
}

export function fontString(font: FontSpec): string {
  const family = font.mono ? fontFamilies().mono : fontFamilies().sans
  return `${font.italic ? "italic " : ""}${font.weight} ${font.size}px ${family}`
}

// ── 就绪 ─────────────────────────────────────────────────────────────────────

/** 对话流里用到的字体（字重 × 字族）：就绪前都要加载完。 */
const WARM_FONTS: FontSpec[] = [
  { size: 14, weight: 400 },
  { size: 14, weight: 700 },
  { size: 13, weight: 650 },
  { size: 13, weight: 400 },
  { size: 12, weight: 400, mono: true },
  { size: 12, weight: 700, mono: true },
]

let ready = false
let warming = false
let version = 0
const listeners = new Set<() => void>()

/** 量宽就绪了吗（没就绪 = 调用方先用估高）。第一次问的时候开始加载字体。 */
export function measureReady(): boolean {
  if (ready || typeof document === "undefined") return ready
  if (!warming) {
    warming = true
    const fonts = document.fonts
    if (!fonts) {
      markReady()
    } else {
      // 拉丁与中文各给一个字：VantaLatin 只管拉丁区段（unicode-range），中文落到 VantaCJK（本机字体）。
      void Promise.all(WARM_FONTS.map((font) => fonts.load(fontString(font), "a中").catch(() => [])))
        .then(() => fonts.ready)
        .then(markReady, markReady)
      // 之后再有字体加载完（后备字形用到的字体、换主题换字体）：量宽结果作废重来。
      fonts.addEventListener?.("loadingdone", () => {
        if (!ready) return
        invalidate()
      })
    }
  }
  return ready
}

function markReady() {
  ready = true
  invalidate()
}

function invalidate() {
  clearCache()
  plainCache.clear()
  richCache.clear()
  version += 1
  for (const listener of listeners) listener()
}

/** 量宽结果的版本：字体就绪 / 换了字体时变。行高缓存带着它，版本不同就重算。 */
export function measureVersion(): number {
  return version
}

/** 就绪 / 失效时通知（对话流据此重排）。 */
export function onMeasureChange(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

// ── 缓存 ─────────────────────────────────────────────────────────────────────

const CACHE_LIMIT = 4000
const plainCache = new Map<string, PreparedText>()
const richCache = new Map<string, PreparedRichInline>()

function remember<T>(cache: Map<string, T>, key: string, make: () => T): T {
  const hit = cache.get(key)
  if (hit !== undefined) {
    // 最近用过的挪到末尾（Map 按插入顺序），满了从最久没用的删。
    cache.delete(key)
    cache.set(key, hit)
    return hit
  }
  const value = make()
  cache.set(key, value)
  if (cache.size > CACHE_LIMIT) cache.delete(cache.keys().next().value!)
  return value
}

function isPlain(runs: readonly InlineRun[]): runs is readonly [Extract<InlineRun, { text: string }>] {
  const only = runs[0]
  return runs.length === 1 && only !== undefined && "text" in only && !only.extraWidth && !only.atomic
}

function preparedPlain(text: string, font: FontSpec, preWrap: boolean): PreparedText {
  const css = fontString(font)
  return remember(plainCache, `${preWrap ? "p" : "n"}|${css}|${text}`, () =>
    prepare(text, css, preWrap ? { whiteSpace: "pre-wrap" } : undefined)
  )
}

function preparedRich(runs: readonly InlineRun[], preWrap: boolean): PreparedRichInline {
  let key = preWrap ? "p" : "n"
  const items: Array<RichInlineItem | RichInlineBox> = []
  for (const run of runs) {
    if ("box" in run) {
      key += `|#${run.box}`
      items.push({ width: run.box })
      continue
    }
    const css = fontString(run.font)
    key += `|${css}~${run.extraWidth ?? 0}~${run.atomic ? 1 : 0}~${run.text}`
    items.push({
      text: run.text,
      font: css,
      ...(run.extraWidth ? { extraWidth: run.extraWidth } : {}),
      ...(run.atomic ? { break: "never" as const } : {}),
    })
  }
  return remember(richCache, key, () => prepareRichInline(items, preWrap ? { whiteSpace: "pre-wrap" } : undefined))
}

/** 一段字（中间没有硬换行，pre-wrap 时可以有）在 maxWidth 里折成几行。空的一段 = 0 行。 */
function lineCount(runs: readonly InlineRun[], maxWidth: number, preWrap = false): number {
  if (runs.length === 0) return 0
  const width = Math.max(1, maxWidth)
  if (isPlain(runs)) {
    if (!runs[0].text) return 0
    return layout(preparedPlain(runs[0].text, runs[0].font, preWrap), width, 1).lineCount
  }
  return measureRichInlineStats(preparedRich(runs, preWrap), width).lineCount
}

/** 不折行时最宽的一行有多宽（pre-wrap 时按硬换行分行）。 */
function naturalWidth(runs: readonly InlineRun[], preWrap = false): number {
  if (runs.length === 0) return 0
  const huge = 1e7
  if (isPlain(runs)) {
    if (!runs[0].text) return 0
    return measureLineStats(preparedPlain(runs[0].text, runs[0].font, preWrap), huge).maxLineWidth
  }
  return measureRichInlineStats(preparedRich(runs, preWrap), huge).maxLineWidth
}

export const PRETEXT_MEASURER: TextMeasurer = { lineCount, naturalWidth }
