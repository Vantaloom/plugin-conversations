// 用户气泡收起态只画开头一段（#283）。
//
// 收起态只看得见 12 行，但以前整条消息都进 DOM——一条几千行的粘贴日志（实测 5000 行、
// 40 万字）每次滚进渲染窗口都要排一遍完整版式，那一帧就要上百毫秒；更要命的是对话流在
// 行挂载那一刻量高，量到的是收起之前的完整高度（22 万像素），随后才收回 285——高度一来
// 一回，视口被补偿甩飞、中间留下一大段空白。收起时只画够填满可见区的开头，既省版式，也让
// 「没收起的那一瞬」本来就矮。

/** 收起态最多画多少行：可见 12 行，多留一倍给窄栏折行之外的余量。 */
export const USER_BUBBLE_PREVIEW_LINES = 24
/** 收起态最多画多少字：单行超长（没有换行的整段）时按字截。 */
export const USER_BUBBLE_PREVIEW_CHARS = 3000

/**
 * 收起态要画的文字。`truncated` 为真 = 后面确实还有内容（气泡必然是「长」的，
 * 不用等量高）。尽量切在行尾，不把一行（以及行里的 `[file_1]` 这类 token）切成两半。
 */
export function userBubblePreview(text: string): {
  text: string
  truncated: boolean
} {
  let end = 0
  for (let line = 0; line < USER_BUBBLE_PREVIEW_LINES; line += 1) {
    const next = text.indexOf("\n", end)
    if (next < 0) {
      end = text.length
      break
    }
    end = next + 1
  }
  if (end > USER_BUBBLE_PREVIEW_CHARS) {
    const lineEnd = text.lastIndexOf("\n", USER_BUBBLE_PREVIEW_CHARS)
    end = lineEnd > 0 ? lineEnd + 1 : USER_BUBBLE_PREVIEW_CHARS
  }
  if (end >= text.length) {
    return { text, truncated: false }
  }
  return { text: text.slice(0, end).replace(/\n$/, ""), truncated: true }
}
