// 哪些会话的主输入框锁着（H3：智能体在等这个会话回答提问时，输入框不能输入、不能发送；答题在「需要你的输入」卡里）。
// 停靠卡按自己会话的队列写进来；对话面板经 CONVERSATION_LISTS.composerLocks 读。

import type { ComposerLockEntry } from "../modules/conversation/extension-points"

export class ComposerLockStore implements ComposerLockEntry {
  readonly id = "input-requests"
  private readonly locked = new Set<string>()
  private readonly listeners = new Set<() => void>()

  set(conversationId: string, locked: boolean): void {
    if (locked === this.locked.has(conversationId)) return
    if (locked) this.locked.add(conversationId)
    else this.locked.delete(conversationId)
    for (const listener of this.listeners) listener()
  }

  isLocked = (conversationId: string): boolean => this.locked.has(conversationId)

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }
}
