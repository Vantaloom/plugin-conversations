// 会话数据的扩展点。

/**
 * 删会话之前的关卡（贡献列表）：每个关卡看一眼这个会话，可以先问用户（L62：会话名下还开着终端时先弹窗）。
 * 关卡按 order 依次问；有一个给 null 就不删了。都放行时按它们的计划删。
 */
export const CONVERSATION_DELETE_GUARDS = "conversation-data.delete-guards"

/** 删除这样进行。 */
export interface ConversationDeletePlan {
  /**
   * 会话的东西有活下来的（终端移出为用户终端、或还属于别的会话）：会话文件夹里还被进程占着的文件留下（存储页里成孤儿），
   * 其余照删；不给时删不掉就报错、会话不删。
   */
  keepFilesInUse?: boolean
}

export interface ConversationDeleteGuard {
  id: string
  order?: number
  /** 同步给回 = 不用问（会话里没它的东西）；给 null = 用户取消了 / 准备失败了（原因关卡自己提示）。 */
  beforeDelete(conversationId: string): ConversationDeletePlan | null | Promise<ConversationDeletePlan | null>
}
