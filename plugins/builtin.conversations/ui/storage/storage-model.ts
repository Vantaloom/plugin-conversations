// 存储页的数据：把设置插件汇总来的各提供方条目（storage.usage.*）分成「会话」「全局」「孤儿」三组。纯函数，有单测。

export interface UsageItem {
  conversationId: string
  category: string
  logical: number
  allocated: number
  files: number
  orphan: boolean
  path: string
}

export interface UnclaimedEntry {
  name: string
  logical: number
  allocated: number
  files: number
}

export interface ProviderStatus {
  capability: string
  pluginId: string
  done: boolean
  error: string
}

export interface StorageSnapshot {
  root: string
  total: number
  totalAllocated: number
  items: UsageItem[]
  unclaimed: UnclaimedEntry[]
  providers: ProviderStatus[]
  scanning: boolean
  /** 没扫过 = undefined。 */
  scannedAt?: number
  conversationCount: number
}

export interface CategoryPart {
  category: string
  logical: number
  allocated: number
  files: number
}

export interface ConversationUsage {
  id: string
  logical: number
  allocated: number
  files: number
  /** 这个会话名下各类数据，大的在前。 */
  parts: CategoryPart[]
}

export interface OrphanUsage {
  /** 已删会话的 id；全局的残留（探测残留、台账条目）为 ""。 */
  conversationId: string
  logical: number
  files: number
  parts: CategoryPart[]
}

export interface StorageSummary {
  conversations: ConversationUsage[]
  global: CategoryPart[]
  orphans: OrphanUsage[]
  orphanBytes: number
}

function addPart(parts: Map<string, CategoryPart>, item: UsageItem) {
  const p = parts.get(item.category) ?? { category: item.category, logical: 0, allocated: 0, files: 0 }
  p.logical += item.logical
  p.allocated += item.allocated
  p.files += item.files
  parts.set(item.category, p)
}

const bySizeDesc = <T extends { logical: number }>(a: T, b: T) => b.logical - a.logical

export function summarize(items: readonly UsageItem[]): StorageSummary {
  const convs = new Map<string, Map<string, CategoryPart>>()
  const orphans = new Map<string, Map<string, CategoryPart>>()
  const global = new Map<string, CategoryPart>()
  for (const item of items) {
    if (item.orphan) {
      const parts = orphans.get(item.conversationId) ?? new Map()
      addPart(parts, item)
      orphans.set(item.conversationId, parts)
    } else if (item.conversationId) {
      const parts = convs.get(item.conversationId) ?? new Map()
      addPart(parts, item)
      convs.set(item.conversationId, parts)
    } else {
      addPart(global, item)
    }
  }
  const conversations = [...convs].map(([id, parts]) => {
    const list = [...parts.values()].sort(bySizeDesc)
    return {
      id,
      logical: list.reduce((n, p) => n + p.logical, 0),
      allocated: list.reduce((n, p) => n + p.allocated, 0),
      files: list.reduce((n, p) => n + p.files, 0),
      parts: list,
    }
  })
  const orphanList = [...orphans].map(([conversationId, parts]) => {
    const list = [...parts.values()].sort(bySizeDesc)
    return {
      conversationId,
      logical: list.reduce((n, p) => n + p.logical, 0),
      files: list.reduce((n, p) => n + p.files, 0),
      parts: list,
    }
  })
  return {
    conversations: conversations.sort(bySizeDesc),
    global: [...global.values()].sort(bySizeDesc),
    orphans: orphanList.sort(bySizeDesc),
    orphanBytes: orphanList.reduce((n, o) => n + o.logical, 0),
  }
}

/** 1536 → "1.5 KB"。 */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B"
  const units = ["B", "KB", "MB", "GB", "TB"]
  let value = bytes
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i += 1
  }
  return `${value >= 10 || i === 0 ? Math.round(value) : value.toFixed(1)} ${units[i]}`
}
