// 一轮是它那个会话的第几轮（L55 会话链接 token 上的「第 N 轮」，点链接时判「找不到这一轮」）。
//
// 先看前端已经有的：那个会话载进来的轮刻度（时间轴的定长索引）或轮切片里有这一轮，直接用。没有就向后端要一次那个会话的
// 轮刻度（GetTimelineIndex，时间轴用的同一份定长索引），按会话缓存——一个会话只拉一次，会话的轮数变了（目录里的 roundCount
// 跟拉的时候不一样）才重拉。拉的时候还不知道给 undefined，拉到了没有这一轮给 null。
// 拉失败：渲染里顺带拉的照实提示一次（同一个会话连着失败不反复弹），冷却一会儿再试；点链接时拉的把错交给点的那一下。

/** 一个会话里的一轮：id 与它的序号（从 0 数，和后端一样）。 */
export interface RoundIndexEntry {
  roundId: string
  roundIndex: number
}

export interface RoundNumbersDeps {
  /** 会话已经载进前端的轮（轮刻度、轮切片）里有这一轮就给第几轮（从 1 数），没有 undefined。 */
  loaded(id: string, roundId: string): number | undefined
  /** 目录里这个会话的记录（拉索引要它所在的机器；不在目录里不拉）。 */
  record(id: string): { machine?: string; roundCount?: number } | undefined
  /** 拉一个会话的轮刻度。 */
  fetchIndex(id: string, machine: string | undefined): Promise<RoundIndexEntry[]>
  /** 拉到了：通知订阅者（token 补上「第 N 轮」）。 */
  changed(): void
  /** 渲染里顺带拉的失败了：照实提示。 */
  failed(message: string): void
  now?(): number
}

const RETRY_COOLDOWN_MS = 5000

type Cached = { byId: Map<string, number>; roundCount: number | undefined }

export class RoundNumbers {
  private readonly deps: RoundNumbersDeps
  private readonly cache = new Map<string, Cached>()
  private readonly inflight = new Map<string, Promise<void>>()
  private readonly failedAt = new Map<string, number>()
  private readonly reported = new Set<string>()

  constructor(deps: RoundNumbersDeps) {
    this.deps = deps
  }

  /** 第几轮：知道就给（从 1 数），确定没有这一轮给 null，还不知道给 undefined（同时去拉）。 */
  peek(id: string, roundId: string): number | null | undefined {
    const loaded = this.deps.loaded(id, roundId)
    if (loaded !== undefined) return loaded
    const rec = this.deps.record(id)
    if (!rec) return undefined
    const cached = this.cache.get(id)
    if (cached && cached.roundCount === rec.roundCount) return cached.byId.get(roundId) ?? null
    const failed = this.failedAt.get(id)
    if (!this.inflight.has(id) && (failed === undefined || this.now() - failed >= RETRY_COOLDOWN_MS)) {
      void this.load(id).catch((err: unknown) => {
        if (this.reported.has(id)) return
        this.reported.add(id)
        this.deps.failed(err instanceof Error ? err.message : String(err))
      })
    }
    return cached?.byId.get(roundId)
  }

  /** 点链接时用：不知道就等拉完再答；拉失败抛出来（点的那一下提示）。 */
  async find(id: string, roundId: string): Promise<number | null> {
    const loaded = this.deps.loaded(id, roundId)
    if (loaded !== undefined) return loaded
    const rec = this.deps.record(id)
    if (!rec) return null
    const cached = this.cache.get(id)
    if (cached && cached.roundCount === rec.roundCount) return cached.byId.get(roundId) ?? null
    const running = this.inflight.get(id)
    if (running) {
      // 渲染里顺带拉的那一次正在路上：等它；它失败了（错已经提示过）这里也答不了。
      await running
      if (this.failedAt.has(id)) throw new Error(`round index of ${id} is unavailable`)
    } else {
      await this.load(id)
    }
    return this.cache.get(id)?.byId.get(roundId) ?? null
  }

  private now(): number {
    return this.deps.now?.() ?? Date.now()
  }

  private load(id: string): Promise<void> {
    const rec = this.deps.record(id)
    const task = this.deps
      .fetchIndex(id, rec?.machine)
      .then((rounds) => {
        const byId = new Map<string, number>()
        for (const r of rounds) byId.set(r.roundId, r.roundIndex + 1)
        this.cache.set(id, { byId, roundCount: rec?.roundCount })
        this.failedAt.delete(id)
        this.reported.delete(id)
        this.deps.changed()
      })
      .catch((err: unknown) => {
        this.failedAt.set(id, this.now())
        throw err
      })
      .finally(() => {
        this.inflight.delete(id)
      })
    // 并发等这一次的调用方（find）不该在这里收到未处理的拒绝：它们自己看缓存有没有。
    this.inflight.set(id, task.catch(() => {}))
    return task
  }
}
