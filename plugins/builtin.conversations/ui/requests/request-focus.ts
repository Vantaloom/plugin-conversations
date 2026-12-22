// 收件箱里点了一条请求：先记下「哪个会话的卡要停在哪一条上」，再跳过去；那个会话的停靠卡挂上（或已挂着）时
// 切到这一条并清掉记录。请求在跳过去之前已被处理了，卡上没有它，记录同样清掉。

export class RequestFocus {
  private readonly pending = new Map<string, string>()
  private readonly listeners = new Set<() => void>()

  request(conversationId: string, key: string): void {
    this.pending.set(conversationId, key)
    this.emit()
  }

  peek = (conversationId: string): string | undefined => this.pending.get(conversationId)

  clear(conversationId: string, key: string): void {
    if (this.pending.get(conversationId) !== key) return
    this.pending.delete(conversationId)
    this.emit()
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private emit(): void {
    for (const fn of [...this.listeners]) fn()
  }
}
