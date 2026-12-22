// 对话流里一轮的产物卡片怎么排（L68 第 3–5、7 条）。纯函数：卡片行（rows/artifact-cards.tsx）按它画、row-layout 按它算高，
// 两边同一份结果，行高在挂上去之前就算得准。
//
//   · 小方卡：92×92（上面 68 预览 = 彩色文件图标 + 类型，下面 24 文件名）；
//   · 大卡（图片、SVG、HTML 这类看得见的）：预览固定 120 高、宽按内容比例（图片 / SVG 用原始宽高，HTML 与量不出尺寸的
//     按 4:3），夹在 92–280 之间、不超过行宽；下面同样 24 的文件名；
//   · 从左往右排，放不下换行，卡与卡、行与行之间 8；最多两行，放不下时最后一格换成「还有 N 个」（小方卡大小）；
//   · 一行的高 = 这一行最高的卡；整块上下各 4 的内边距。
// 改了尺寸要同步改 styles/artifacts.css。

export interface ArtifactCardInput {
  id: string
  name: string
  kind: string
  mimeType?: string
  width?: number
  height?: number
}

export const ARTIFACT_CARD = {
  small: 92,
  previewHeight: 120,
  nameHeight: 24,
  minBigWidth: 92,
  maxBigWidth: 280,
  gap: 8,
  padTop: 4,
  padBottom: 4,
  maxLines: 2,
  /** 文件名左右各 6 的内边距。 */
  namePadX: 6,
} as const

/** HTML 与量不出尺寸的图片按这个比例。 */
const DEFAULT_ASPECT = 4 / 3

export interface ArtifactCardBox {
  id: string
  big: boolean
  width: number
  height: number
}

export interface ArtifactCardsLine {
  cards: ArtifactCardBox[]
  /** 这一行最后放「还有 N 个」。 */
  more?: number
  height: number
}

export interface ArtifactCardsLayout {
  lines: ArtifactCardsLine[]
  /** 没放下的个数。 */
  hidden: number
  /** 整块的高（含上下内边距）。 */
  height: number
}

function extOf(name: string): string {
  const dot = name.lastIndexOf(".")
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : ""
}

/** 看得见的产物（大卡）：图片（含 SVG）与 HTML；视频不算（不播放就没有画面）。 */
export function isVisualArtifact(item: ArtifactCardInput): boolean {
  if (item.kind === "html" || item.kind === "image") return true
  const ext = extOf(item.name)
  return ext === "html" || ext === "htm" || ext === "svg" || (item.mimeType?.startsWith("image/") ?? false)
}

/** 大卡预览的宽。 */
export function bigPreviewWidth(item: ArtifactCardInput, rowWidth: number): number {
  const aspect = item.width && item.height && item.kind !== "html" ? item.width / item.height : DEFAULT_ASPECT
  const natural = Math.round(ARTIFACT_CARD.previewHeight * aspect)
  const clamped = Math.min(ARTIFACT_CARD.maxBigWidth, Math.max(ARTIFACT_CARD.minBigWidth, natural))
  return Math.max(1, Math.min(clamped, Math.floor(rowWidth)))
}

function boxOf(item: ArtifactCardInput, rowWidth: number): ArtifactCardBox {
  if (isVisualArtifact(item)) {
    return { id: item.id, big: true, width: bigPreviewWidth(item, rowWidth), height: ARTIFACT_CARD.previewHeight + ARTIFACT_CARD.nameHeight }
  }
  return { id: item.id, big: false, width: ARTIFACT_CARD.small, height: ARTIFACT_CARD.small }
}

const MORE_ID = "\u0000more"

/** 贪心地一行一行排（和 flex-wrap 一样：放不下就换行；一行至少一张）。 */
function pack(boxes: readonly ArtifactCardBox[], rowWidth: number): ArtifactCardBox[][] {
  const lines: ArtifactCardBox[][] = []
  let current: ArtifactCardBox[] = []
  let used = 0
  for (const box of boxes) {
    const need = current.length === 0 ? box.width : used + ARTIFACT_CARD.gap + box.width
    if (current.length > 0 && need > rowWidth) {
      lines.push(current)
      current = [box]
      used = box.width
    } else {
      current.push(box)
      used = need
    }
  }
  if (current.length) lines.push(current)
  return lines
}

/** 一轮的产物卡片（按交付顺序）在 rowWidth 宽里怎么排。 */
export function layoutArtifactCards(items: readonly ArtifactCardInput[], rowWidth: number): ArtifactCardsLayout {
  if (items.length === 0 || !(rowWidth > 0)) return { lines: [], hidden: 0, height: 0 }
  const boxes = items.map((item) => boxOf(item, rowWidth))
  let packed = pack(boxes, rowWidth)
  let hidden = 0
  if (packed.length > ARTIFACT_CARD.maxLines) {
    const more: ArtifactCardBox = { id: MORE_ID, big: false, width: ARTIFACT_CARD.small, height: ARTIFACT_CARD.small }
    const fit = packed.slice(0, ARTIFACT_CARD.maxLines).reduce((sum, line) => sum + line.length, 0)
    for (let shown = fit; shown >= 0; shown--) {
      const attempt = pack([...boxes.slice(0, shown), more], rowWidth)
      if (attempt.length <= ARTIFACT_CARD.maxLines) {
        packed = attempt
        hidden = boxes.length - shown
        break
      }
    }
  }
  const lines: ArtifactCardsLine[] = packed.map((line) => {
    const cards = line.filter((box) => box.id !== MORE_ID)
    const height = Math.max(...line.map((box) => box.height))
    return cards.length < line.length ? { cards, more: hidden, height } : { cards, height }
  })
  const height =
    ARTIFACT_CARD.padTop +
    lines.reduce((sum, line) => sum + line.height, 0) +
    ARTIFACT_CARD.gap * Math.max(0, lines.length - 1) +
    ARTIFACT_CARD.padBottom
  return { lines, hidden, height }
}

/**
 * 文件名放不下时中间省略、留住前后缀（report-final-v2.html → report-fi…v2.html）。measure 量一串字多宽（浏览器里是
 * pretext，单测里是假量尺）。后缀留扩展名再加三个字，放不下就只留扩展名。
 */
export function middleEllipsis(name: string, maxWidth: number, measure: (text: string) => number): string {
  if (measure(name) <= maxWidth) return name
  const chars = Array.from(name)
  const dot = name.lastIndexOf(".")
  const extLength = dot > 0 && name.length - dot <= 9 ? Array.from(name.slice(dot)).length : 0
  for (const suffixLength of [Math.min(chars.length - 1, extLength + 3), extLength, 0]) {
    if (suffixLength < 0) continue
    const suffix = suffixLength > 0 ? chars.slice(chars.length - suffixLength).join("") : ""
    let lo = 1
    let hi = chars.length - suffixLength - 1
    let best = ""
    while (lo <= hi) {
      const mid = (lo + hi) >> 1
      const candidate = `${chars.slice(0, mid).join("")}…${suffix}`
      if (measure(candidate) <= maxWidth) {
        best = candidate
        lo = mid + 1
      } else {
        hi = mid - 1
      }
    }
    if (best) return best
  }
  return `${chars[0] ?? ""}…`
}
