// 会话 fork 的唯一入口：对话里「从这里 Fork」、会话菜单 / 顶栏的「Fork 会话…」对话框都走这里，
// 后端也只有一条 fork 路径（ForkConversationWithRequest）。fork 出来的会话放在原会话正下方，
// 和原会话平级（只有子代理会话才挂在父会话下面），标题前面加「Fork · 」（普通文字，之后随便改）。

import type { Context } from "cordis"

import { toast } from "@vantaloom/ui/components/sonner"

import type { ConversationRecord, ForkConversationOptions } from "../modules/conversation-data/api"

export interface ForkRequest {
  /** 只带到这一轮（含）为止；不给就是整段会话。 */
  upToRoundId?: string
  /** 新标题；不给由后端在原标题前加「Fork · 」。 */
  title?: string
  /** 换智能体 / 连接模式（Fork 对话框）。不给就是原样复制：同一个智能体、可用模型、启动快照，什么都不改。 */
  target?: Omit<ForkConversationOptions, "asyncExecution">
}

/** fork 一个会话并立刻打开新会话（复制在后台进行，会话页显示进度）。失败时提示并返回 null。 */
export async function forkAndOpen(
  ctx: Context,
  sourceId: string,
  request: ForkRequest = {}
): Promise<ConversationRecord | null> {
  const options: ForkConversationOptions = request.target
    ? { ...request.target, asyncExecution: true }
    : { retainContext: true, retainAllowedModels: true, asyncExecution: true }
  try {
    const created = await ctx.conversations.forkConversation(
      sourceId,
      request.upToRoundId,
      request.title,
      options
    )
    if (created) ctx.shell.navigate(`/conversations/${created.id}`)
    return created
  } catch (err) {
    toast.error(err instanceof Error ? err.message : String(err))
    return null
  }
}
