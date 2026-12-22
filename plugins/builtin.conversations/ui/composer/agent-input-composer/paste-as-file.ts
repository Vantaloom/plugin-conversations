// 粘贴大段文字时问一句「以文件形式粘贴？」（#282）。纯函数。
//
// 选「是」：这段文字包成一个 .txt 走与粘贴文件同一条摄取（attachmentsFromFiles），正文里只留
// `[file_N]`。发出去之后它和其他文件附件一样存进会话附件区，agent 拿到的是地址、按需读取——
// 几千行日志不再整段进对话（也不再在对话流里画一个几十万像素高的气泡，#283）。

/** 超过任一条就问：行数或字数。几十行以内的代码片段照常直接粘。 */
export const LARGE_PASTE_LINES = 60
export const LARGE_PASTE_CHARS = 6000

/** 这段粘贴算不算「大段」；是的话返回行数与字数（弹窗里说给用户听），否则 null。 */
export function largePasteStats(
  text: string
): { lines: number; chars: number } | null {
  const chars = text.length
  let lines = 1
  for (let index = text.indexOf("\n"); index >= 0; index = text.indexOf("\n", index + 1)) {
    lines += 1
  }
  if (text.endsWith("\n")) lines -= 1
  if (lines <= LARGE_PASTE_LINES && chars <= LARGE_PASTE_CHARS) return null
  return { lines, chars }
}

/** 粘贴成的文件名：`粘贴-1031-1530.txt`（月日-时分，本地时间）。 */
export function pastedFileName(now: Date): string {
  const pad = (value: number) => String(value).padStart(2, "0")
  return `粘贴-${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}.txt`
}
