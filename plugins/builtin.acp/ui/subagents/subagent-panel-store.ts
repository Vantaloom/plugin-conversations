// 每个会话的「进行中的子代理」卡片开没开：输入框上方的芯片开关它，停靠卡片读它。

import * as React from "react"

export class SubagentPanelStore {
  private readonly open = new Map<string, boolean>()
  private readonly listeners = new Set<() => void>()

  isOpen(conversationId: string): boolean {
    return this.open.get(conversationId) ?? false
  }

  setOpen(conversationId: string, open: boolean): void {
    if (this.isOpen(conversationId) === open) return
    this.open.set(conversationId, open)
    for (const listener of this.listeners) listener()
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }
}

export function useSubagentPanelOpen(store: SubagentPanelStore, conversationId: string): boolean {
  return React.useSyncExternalStore(
    store.subscribe,
    () => store.isOpen(conversationId),
    () => store.isOpen(conversationId)
  )
}
