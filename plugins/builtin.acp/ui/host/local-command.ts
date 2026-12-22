// 输入框里在本地执行、不发给智能体的命令：「/compact [关注点]」由宿主压缩（各智能体通用），「/model」在本地切模型。
// 它们不能按 Tab 存成待发送——到点时是宿主把这条消息交给智能体，本地没有人再执行它，会被当成普通正文发出去。

import { parseModelCommand } from "./model-command"

export type LocalCommand = "/compact" | "/model"

/** 这条输入是不是本地命令（是就返回命令名）。 */
export function localCommandOf(text: string): LocalCommand | null {
  const trimmed = text.trim()
  if (/^\/compact(?:\s|$)/.test(trimmed)) return "/compact"
  if (parseModelCommand(trimmed)) return "/model"
  return null
}
