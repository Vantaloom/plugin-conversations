// 已由后端确认结束的请求不能因为历史事件或远端清单滞后重新出现。按会话、来源和事件隔离，
// 主会话、子会话、收件箱共用；只保留最近的键，不缓存题目或答案。
export class SettledRequests {
  private keys: ReadonlySet<string> = new Set()
  private readonly listeners = new Set<() => void>()

  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  snapshot = () => this.keys

  settle(conversationId: string, key: string): void {
    const id = `${conversationId}\0${key}`
    if (this.keys.has(id)) return
    const keys = new Set(this.keys)
    keys.add(id)
    if (keys.size > 1024) keys.delete(keys.values().next().value!)
    this.keys = keys
    for (const listener of this.listeners) listener()
  }
}

export function isSettled(keys: ReadonlySet<string>, conversationId: string, key: string): boolean {
  return keys.has(`${conversationId}\0${key}`)
}
