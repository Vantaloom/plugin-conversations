// 收件箱的状态：各路来源收上来的通知、已读与静音（后端界面状态 builtin.inbox，跟着用户走，L73）、面板开没开、看全部还是只看未读。
// 来源的数据由常驻的收集组件（inbox-host.tsx）每路一个钩子收上来写进这里；入口按钮与面板都读这里。

import * as React from "react"

import { decodeStringList, type UiStateHandle } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import type { InboxItem } from "../modules/inbox/extension-points"
import { addReadIds, pruneMuted, pruneReadIds } from "./read-state"
import { INBOX_MUTED_KEY, INBOX_READ_KEY } from "./ui-state"

export type InboxFilter = "all" | "unread"

export interface InboxSnapshot {
  /** 各路来源的通知合在一起（顺序未排）。 */
  items: readonly InboxItem[]
  /** 各路来源的第一份完整数据都到手了。 */
  ready: boolean
  read: ReadonlySet<string>
  muted: ReadonlySet<string>
  open: boolean
  filter: InboxFilter
}

export class InboxState {
  private readonly bySource = new Map<string, { items: readonly InboxItem[]; ready: boolean }>()
  private readonly persisted: UiStateHandle
  private open = false
  private filter: InboxFilter = "all"
  private snap: InboxSnapshot | null = null
  private readonly listeners = new Set<() => void>()
  private readonly unsubPersisted: () => void

  /** persisted：后端界面状态 builtin.inbox 的句柄（ctx.uiState.use(INBOX_UI_STATE)）。 */
  constructor(persisted: UiStateHandle) {
    this.persisted = persisted
    this.unsubPersisted = persisted.subscribe(() => this.emit())
  }

  dispose(): void {
    this.unsubPersisted()
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private readList(): readonly string[] {
    return decodeStringList(this.persisted.get(INBOX_READ_KEY))
  }

  private mutedList(): readonly string[] {
    return decodeStringList(this.persisted.get(INBOX_MUTED_KEY))
  }

  snapshot = (): InboxSnapshot => {
    if (!this.snap) {
      const items: InboxItem[] = []
      let ready = true
      for (const entry of this.bySource.values()) {
        items.push(...entry.items)
        if (!entry.ready) ready = false
      }
      this.snap = {
        items,
        ready,
        read: new Set(this.readList()),
        muted: new Set(this.mutedList()),
        open: this.open,
        filter: this.filter,
      }
    }
    return this.snap
  }

  setSource(id: string, items: readonly InboxItem[], ready: boolean): void {
    const prev = this.bySource.get(id)
    if (prev && prev.items === items && prev.ready === ready) return
    this.bySource.set(id, { items, ready })
    this.emit()
  }

  removeSource(id: string): void {
    if (this.bySource.delete(id)) this.emit()
  }

  markRead(ids: readonly string[]): void {
    const cur = this.readList()
    if (addReadIds(cur, ids) === cur) return
    void this.persisted.update(INBOX_READ_KEY, (raw) => addReadIds(decodeStringList(raw), ids))
  }

  /** 清单到手后清掉已经不在的条目的已读记录。 */
  pruneRead(liveIds: ReadonlySet<string>): void {
    const cur = this.readList()
    if (pruneReadIds(cur, liveIds) === cur) return
    void this.persisted.update(INBOX_READ_KEY, (raw) => pruneReadIds(decodeStringList(raw), liveIds))
  }

  toggleMuted(conversationId: string): void {
    void this.persisted.update(INBOX_MUTED_KEY, (raw) => {
      const muted = decodeStringList(raw)
      return muted.includes(conversationId) ? muted.filter((id) => id !== conversationId) : [...muted, conversationId]
    })
  }

  /** 会话列表到手后清掉已删掉的会话的静音。 */
  pruneMuted(existing: ReadonlySet<string>): void {
    const cur = this.mutedList()
    if (pruneMuted(cur, existing) === cur) return
    void this.persisted.update(INBOX_MUTED_KEY, (raw) => pruneMuted(decodeStringList(raw), existing))
  }

  /** 入口按钮（安全区的起点、Esc 后焦点回到这里）。不触发重渲染。 */
  trigger: HTMLButtonElement | null = null
  /** 这次打开是键盘点的：面板挂上后焦点进第一条。 */
  focusOnOpen = false

  setTrigger = (el: HTMLButtonElement | null): void => {
    this.trigger = el
  }

  setOpen(open: boolean): void {
    if (this.open === open) return
    this.open = open
    if (!open) this.focusOnOpen = false
    this.emit()
  }

  toggle(byKeyboard: boolean): void {
    this.focusOnOpen = !this.open && byKeyboard
    this.setOpen(!this.open)
  }

  setFilter(filter: InboxFilter): void {
    if (this.filter === filter) return
    this.filter = filter
    this.emit()
  }

  private emit(): void {
    this.snap = null
    for (const fn of [...this.listeners]) fn()
  }
}

export function useInboxSnapshot(state: InboxState): InboxSnapshot {
  return React.useSyncExternalStore(state.subscribe, state.snapshot, state.snapshot)
}
