// 停靠在输入框上方的那张卡：所有来源挑出来的待处理请求排成一队，一次看一条；右上角左右箭头（或键盘 ← →）
// 一条条切换、逐条决定。决定后先把这条藏起来，不等后端把事件改成「已决定」再消失。
//
// 队里除了这个会话自己的请求，还有它的子代理会话（任意深度）里在等的：标题行标出子代理的名字，在这里同意 / 拒绝 /
// 回答，交给的是子会话。跨会话的那份来自 feed（pending-requests.ts），本会话的事件里有的按同一个键去重。

import * as React from "react"

import type { ComposerLockStore } from "./composer-locks"

import { DockPop } from "@vantaloom/ui/components/dock-pop"
import { useContributions } from "@vantaloom/workbench-kernel"
import { useConversation, useConversationList } from "../modules/conversation-data/api"

import {
  INPUT_REQUEST_LISTS,
  type InputRequest,
  type InputRequestSource,
} from "../modules/input-requests/extension-points"
import { InputRequestCard } from "./input-request-card"
import { settledRequests, usePendingRequests, useSettledRequests } from "./pending-requests"
import { isSettled } from "./settled-requests"
import { isDescendantOf, parentMapOf } from "./pending-select"
import type { RequestFocus } from "./request-focus"

/** 决定后藏多久：后端通常一秒内就回写；过了还在等的就是没处理成，让它回来。 */
const DECIDED_HIDE_MS = 5000

interface QueuedRequest {
  source: InputRequestSource
  request: InputRequest
  key: string
  /** 这条请求属于哪个会话（自己，或某个子代理会话）——回应交给它。 */
  target: string
  /** 子代理会话的请求：子代理的名字。 */
  origin?: string
}

export function InputRequestDock({
  conversationId,
  focus,
  locks,
}: {
  conversationId: string
  focus: RequestFocus
  locks: ComposerLockStore
}) {
  const snapshot = useConversation(conversationId)
  const events = snapshot.events
  const running = snapshot.running
  const records = useConversationList()
  const pending = usePendingRequests()
  const settled = useSettledRequests()
  const sources = useContributions<InputRequestSource>(INPUT_REQUEST_LISTS.sources)
  // 刚决定的先藏起来，不等后端回写；过一会儿还在等（决定没送到、RPC 失败）的就回到卡上。
  const [decided, setDecided] = React.useState<ReadonlyMap<string, number>>(() => new Map())
  React.useEffect(() => {
    if (decided.size === 0) return
    const oldest = Math.min(...decided.values())
    const timer = setTimeout(() => {
      const now = Date.now()
      setDecided((prev) => {
        const next = new Map([...prev].filter(([, at]) => now - at < DECIDED_HIDE_MS))
        return next.size === prev.size ? prev : next
      })
    }, Math.max(0, oldest + DECIDED_HIDE_MS - Date.now()))
    return () => clearTimeout(timer)
  }, [decided])
  // 正在看哪一条：记的是这条的键，队列变了（前面的被决定了）也还停在同一条上。
  const [currentKey, setCurrentKey] = React.useState<string | null>(null)

  const parentOf = React.useMemo(() => parentMapOf(records), [records])
  const titleOf = React.useMemo(() => new Map(records.map((r) => [r.id, r.title])), [records])

  const queue = React.useMemo<QueuedRequest[]>(() => {
    const ordered = [...sources].sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
    const out: QueuedRequest[] = []
    const seen = new Set<string>()
    for (const source of ordered) {
      for (const request of source.select(events, { running })) {
        const key = `${source.id}:${request.id}`
        if (decided.has(key) || seen.has(key) || isSettled(settled, conversationId, key)) continue
        seen.add(key)
        out.push({ source, request, key, target: conversationId })
      }
    }
    for (const p of pending) {
      const own = p.conversationId === conversationId
      if (!own && !isDescendantOf(p.conversationId, conversationId, parentOf)) continue
      if (decided.has(p.key) || seen.has(p.key)) continue
      seen.add(p.key)
      out.push({
        source: p.source,
        request: p.request,
        key: p.key,
        target: p.conversationId,
        origin: own ? undefined : titleOf.get(p.conversationId) || p.conversationId,
      })
    }
    return out
  }, [sources, events, running, decided, settled, pending, conversationId, parentOf, titleOf])

  // 这个会话自己有锁输入框的请求在等（提问）：锁上；答完 / 过期 / 停下就解开。
  const locked = queue.some((q) => q.target === conversationId && q.source.locksComposer === true)
  React.useEffect(() => {
    locks.set(conversationId, locked)
  }, [locks, conversationId, locked])
  React.useEffect(() => () => locks.set(conversationId, false), [locks, conversationId])

  // 收件箱点过来的那一条：在队里就停到它上面；不在（已被处理）就算了。
  const focusKey = React.useSyncExternalStore(
    focus.subscribe,
    () => focus.peek(conversationId),
    () => undefined
  )
  React.useEffect(() => {
    if (!focusKey) return
    if (queue.some((q) => q.key === focusKey)) setCurrentKey(focusKey)
    focus.clear(conversationId, focusKey)
  }, [focus, focusKey, queue, conversationId])

  const foundIndex = currentKey ? queue.findIndex((q) => q.key === currentKey) : -1
  const index = foundIndex >= 0 ? foundIndex : 0
  const current = queue[index]

  const step = React.useCallback(
    (delta: number) => {
      if (queue.length < 2) return
      const next = queue[(index + delta + queue.length) % queue.length]
      if (next) setCurrentKey(next.key)
    },
    [queue, index]
  )

  return (
    // z-20：输入框右上角的小人（z-10）站进卡片那块地方时被卡片挡住，不盖卡上的按钮。
    <DockPop open={Boolean(current)} className="relative z-20">
      {current ? (
        <InputRequestCard
          key={current.key}
          conversationId={current.target}
          request={current.request}
          origin={current.origin}
          Body={current.source.Body}
          position={index + 1}
          total={queue.length}
          onPrev={() => step(-1)}
          onNext={() => step(1)}
          onDone={(state) => {
            if (state === "settled") settledRequests.settle(current.target, current.key)
            else setDecided((prev) => new Map(prev).set(current.key, Date.now()))
            // 处理完停在下一条（原来的位置上），而不是跳回第一条。
            const following = queue[index + 1] ?? queue[index - 1]
            setCurrentKey(following ? following.key : null)
          }}
          onDecide={(decision, note) =>
            current.source.decide({ conversationId: current.target, request: current.request, decision, note })
          }
        />
      ) : null}
    </DockPop>
  )
}
