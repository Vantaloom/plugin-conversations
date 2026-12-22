// 临时会话在界面上的状态：哪些会话是临时的（从会话目录里挑出来）、每台机器的清理阈值（本机跟主题走，别的机器问一次）、
// 每个会话名后面的小标显示什么（每分钟按本机时钟刷新）。侧栏每一行只订阅自己那一个会话的小标。

import type { Context } from "@vantaloom/workbench-kernel"

import type { ConversationRecord, ConversationService } from "../../builtin.conversations/ui/modules/conversation-data/api"

import { type BadgeView, badgeKey, badgeView, type ThresholdState } from "./countdown"
import { SETTINGS_TOPIC, type TemporarySettingsClient, thresholdFromTopic } from "./settings-client"

const LOCAL = "local"
const TICK_MS = 60_000

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

export class TemporaryStore {
  private readonly client: TemporarySettingsClient
  private records = new Map<string, ConversationRecord>()
  private lastList: ReadonlyArray<ConversationRecord> | null = null
  private thresholds = new Map<string, ThresholdState>()
  private asked = new Set<string>()
  private now = Date.now()
  private badges = new Map<string, { key: string; view: BadgeView }>()
  private readonly listeners = new Set<() => void>()

  constructor(ctx: Context, client: TemporarySettingsClient) {
    this.client = client
    ctx.effect(() => {
      const conversations: ConversationService = ctx.conversations
      const sync = () => this.syncRecords(conversations.list())
      sync()
      return conversations.subscribe(sync)
    }, "temporary-conversations.records")
    const backend = ctx.backend
    ctx.effect(() => {
      this.applyTopic(backend.getTopic<unknown>(SETTINGS_TOPIC, undefined))
      return backend.subscribeTopic<unknown>(SETTINGS_TOPIC, (ev) => {
        if (ev.kind === "delta") return
        this.applyTopic(ev.data)
      })
    }, "temporary-conversations.threshold")
    ctx.effect(() => {
      const timer = setInterval(() => {
        this.now = Date.now()
        if (this.records.size > 0) this.emit()
      }, TICK_MS)
      return () => clearInterval(timer)
    }, "temporary-conversations.tick")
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

  private syncRecords(list: ReadonlyArray<ConversationRecord>): void {
    if (list === this.lastList) return
    this.lastList = list
    const next = new Map<string, ConversationRecord>()
    for (const r of list) {
      if (r.temporary) next.set(r.id, r)
    }
    let changed = next.size !== this.records.size
    if (!changed) {
      for (const [id, r] of next) {
        if (this.records.get(id) !== r) {
          changed = true
          break
        }
      }
    }
    if (!changed) return
    this.records = next
    for (const r of next.values()) {
      if (r.machine) this.askRemote(r.machine)
    }
    this.now = Date.now()
    this.emit()
  }

  private applyTopic(data: unknown): void {
    try {
      const minutes = thresholdFromTopic(data)
      if (minutes === null) this.thresholds.delete(LOCAL)
      else this.thresholds.set(LOCAL, { minutes })
    } catch (err) {
      this.thresholds.set(LOCAL, { error: errorText(err) })
    }
    this.now = Date.now()
    this.emit()
  }

  /** 别的机器上的临时会话：向那台机器问一次阈值。 */
  private askRemote(machine: string): void {
    if (this.asked.has(machine)) return
    this.asked.add(machine)
    this.client.thresholdMinutes(machine).then(
      (minutes) => this.thresholds.set(machine, { minutes }),
      (err: unknown) => this.thresholds.set(machine, { error: errorText(err) })
    ).finally(() => this.emit())
  }

  /** 某台机器阈值刚存下。 */
  setNodeThreshold(nodeId: string, minutes: number): void {
    const clean = nodeId.trim() || LOCAL
    this.thresholds.set(clean, { minutes })
    this.now = Date.now()
    this.emit()
  }

  /** 本机阈值刚存下（主题随后也会到）。 */
  setLocalThreshold(minutes: number): void {
    this.setNodeThreshold(LOCAL, minutes)
  }

  isTemporary = (id: string): boolean => this.records.has(id)

  /** 这个会话名后面的小标；不是临时会话为 null。没变时给同一个对象。 */
  badge = (id: string): BadgeView | null => {
    const r = this.records.get(id)
    if (!r) {
      this.badges.delete(id)
      return null
    }
    const view = badgeView(r, this.thresholds.get(r.machine || LOCAL), this.now)
    const key = badgeKey(view)
    const prev = this.badges.get(id)
    if (prev && prev.key === key) return prev.view
    this.badges.set(id, { key, view })
    return view
  }
}
