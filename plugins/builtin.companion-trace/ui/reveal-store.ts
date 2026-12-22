// 「打开轨迹并选中某一条」的请求：插件收到 TRACE_EVENTS.reveal 时写进来，轨迹面板读到就选中那一条
// （每次请求带一个递增的 nonce，同一条再点一次也会重新定位）。

import * as React from "react"

export interface TraceRevealRequest {
  conversationId: string
  eventId: string
  nonce: number
}

let current: TraceRevealRequest | null = null
let nonce = 0
const listeners = new Set<() => void>()

export function requestTraceReveal(conversationId: string, eventId: string): void {
  current = { conversationId, eventId, nonce: ++nonce }
  for (const listener of listeners) listener()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export function useTraceRevealRequest(): TraceRevealRequest | null {
  return React.useSyncExternalStore(subscribe, () => current, () => current)
}
