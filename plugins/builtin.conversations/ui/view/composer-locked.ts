// 这个会话的主输入框锁没锁（任何登记了 CONVERSATION_LISTS.composerLocks 的来源说锁就锁）。

import * as React from "react"

import { useContributions } from "@vantaloom/workbench-kernel"

import { CONVERSATION_LISTS, type ComposerLockEntry } from "../modules/conversation/extension-points"

export function useComposerLocked(conversationId: string): boolean {
  const entries = useContributions<ComposerLockEntry>(CONVERSATION_LISTS.composerLocks)
  const subscribe = React.useCallback(
    (listener: () => void) => {
      const unsubs = entries.map((entry) => entry.subscribe(listener))
      return () => {
        for (const unsub of unsubs) unsub()
      }
    },
    [entries]
  )
  const get = React.useCallback(() => entries.some((entry) => entry.isLocked(conversationId)), [entries, conversationId])
  return React.useSyncExternalStore(subscribe, get, get)
}
