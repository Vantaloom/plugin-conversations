// 多机互联里别的机器上「在等用户」的清单：那台机器上有会话亮起「在等你」时按需去拉，拉不到就隔一会再拉。

import type { ConversationRecord } from "../modules/conversation-data/api"
import type { PendingEvent } from "../modules/input-requests/extension-points"
import { remoteWaitingKey } from "./pending-wire"

/** 拉不到时隔多久再拉，按次数翻倍，到上限为止。 */
const RETRY_MS = 2_000
const RETRY_MAX_MS = 30_000

export class RemotePendingLists {
  private readonly lists = new Map<string, PendingEvent[]>()
  private readonly loading = new Map<string, symbol>()
  private readonly retries = new Map<string, ReturnType<typeof setTimeout>>()
  /** 每台机器上在等的会话：变了才去拉。 */
  private waiting = new Map<string, string>()
  private readonly pull: (nodeId: string) => Promise<PendingEvent[]>
  private readonly onChange: () => void
  private readonly onError: (err: unknown) => void

  constructor(pull: (nodeId: string) => Promise<PendingEvent[]>, onChange: () => void, onError: (err: unknown) => void) {
    this.pull = pull
    this.onChange = onChange
    this.onError = onError
  }

  events(): PendingEvent[] {
    return [...this.lists.values()].flat()
  }

  sync(records: ReadonlyArray<ConversationRecord>): void {
    const next = remoteWaitingKey(records)
    const prev = this.waiting
    this.waiting = next
    for (const node of [...this.retries.keys()]) {
      if (prev.get(node) !== next.get(node)) this.stopRetry(node)
    }
    let changed = false
    for (const node of this.loading.keys()) {
      if (!next.has(node)) this.loading.delete(node)
    }
    for (const node of [...this.lists.keys()]) {
      if (!next.has(node)) {
        this.lists.delete(node)
        changed = true
      }
    }
    for (const [node, key] of next) {
      if (prev.get(node) !== key && !this.loading.has(node)) void this.load(node, key, 0)
    }
    if (changed) this.onChange()
  }

  stop(): void {
    this.waiting = new Map()
    this.loading.clear()
    this.lists.clear()
    for (const node of [...this.retries.keys()]) this.stopRetry(node)
  }

  private stopRetry(node: string): void {
    clearTimeout(this.retries.get(node))
    this.retries.delete(node)
  }

  /** key 是拉的时候在等的会话：期间变了，由新的一次接手。只在第一次失败时报错。 */
  private async load(node: string, key: string, attempt: number): Promise<void> {
    const token = Symbol()
    this.loading.set(node, token)
    try {
      const events = await this.pull(node)
      if (this.loading.get(node) !== token || this.waiting.get(node) !== key) return
      this.lists.set(node, events)
      this.onChange()
    } catch (err) {
      if (this.loading.get(node) !== token || this.waiting.get(node) !== key) return
      if (attempt === 0) this.onError(err)
      const again = () => {
        this.retries.delete(node)
        void this.load(node, key, attempt + 1)
      }
      this.retries.set(node, setTimeout(again, Math.min(RETRY_MS * 2 ** attempt, RETRY_MAX_MS)))
    } finally {
      if (this.loading.get(node) === token) {
        this.loading.delete(node)
        const latest = this.waiting.get(node)
        if (latest && latest !== key) void this.load(node, latest, 0)
      }
    }
  }
}
