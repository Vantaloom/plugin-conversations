// 所有会话里「现在在等用户」的请求（钩子）：主会话的卡里排子代理的请求、收件箱的通知都从这里来。怎么挑见 pending-select.ts。

import * as React from "react"

import { useContributions } from "@vantaloom/workbench-kernel"

import { INPUT_REQUEST_LISTS, type InputRequestSource, type PendingEvent, type PendingEventFeed } from "../modules/input-requests/extension-points"
import { type PendingRequest, selectPendingRequests } from "./pending-select"
import { isSettled, SettledRequests } from "./settled-requests"

export const settledRequests = new SettledRequests()

export function useSettledRequests(): ReadonlySet<string> {
  return React.useSyncExternalStore(settledRequests.subscribe, settledRequests.snapshot, settledRequests.snapshot)
}

/** 各路 feed 的事件合在一起；没变时给同一个数组。 */
function useFeedEvents(feeds: readonly PendingEventFeed[]): readonly PendingEvent[] {
  const lastRef = React.useRef<{ parts: readonly (readonly PendingEvent[])[]; merged: readonly PendingEvent[] }>({
    parts: [],
    merged: [],
  })
  const subscribe = React.useCallback(
    (listener: () => void) => {
      const unsubs = feeds.map((feed) => feed.subscribe(listener))
      return () => {
        for (const unsub of unsubs) unsub()
      }
    },
    [feeds]
  )
  const get = React.useCallback(() => {
    const parts = feeds.map((feed) => feed.snapshot())
    const last = lastRef.current
    if (parts.length === last.parts.length && parts.every((p, i) => p === last.parts[i])) return last.merged
    const merged = parts.length === 1 ? parts[0]! : parts.flat()
    lastRef.current = { parts, merged }
    return merged
  }, [feeds])
  return React.useSyncExternalStore(subscribe, get, get)
}

/** 所有会话里现在在等用户的请求（先来的在前）。 */
export function usePendingRequests(): readonly PendingRequest[] {
  const feeds = useContributions<PendingEventFeed>(INPUT_REQUEST_LISTS.feeds)
  const sources = useContributions<InputRequestSource>(INPUT_REQUEST_LISTS.sources)
  const events = useFeedEvents(feeds)
  const settled = useSettledRequests()
  return React.useMemo(() => {
    const list = selectPendingRequests(events, sources).filter((p) => !isSettled(settled, p.conversationId, p.key))
    return list.sort((a, b) => (a.createdAt ?? 0) - (b.createdAt ?? 0))
  }, [events, sources, settled])
}

/** 各路 feed 的第一份完整清单都到手了没有。 */
export function usePendingFeedsReady(): boolean {
  const feeds = useContributions<PendingEventFeed>(INPUT_REQUEST_LISTS.feeds)
  const subscribe = React.useCallback(
    (listener: () => void) => {
      const unsubs = feeds.map((feed) => feed.subscribe(listener))
      return () => {
        for (const unsub of unsubs) unsub()
      }
    },
    [feeds]
  )
  const get = React.useCallback(() => feeds.every((feed) => feed.ready()), [feeds])
  return React.useSyncExternalStore(subscribe, get, get)
}
