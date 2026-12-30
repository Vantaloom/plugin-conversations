// 会话内侧栏的树形装配、筛选、排序与文件夹安全父节点解析。

import type {
  ConversationFolder,
  ConversationRecord,
} from "../modules/conversation-data/api"
import { compareText } from "@vantaloom/plugin-sdk/shared/collate"
import { conversationNeedsInput, type SidebarConversation } from "../modules/conversation-list/contract"
import { dateBucket } from "@vantaloom/plugin-sdk/shared/time-ago"

import type { ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"

export const CONVERSATION_FLOW_TAB_KIND = "conversation"

export const conversationRoute = (c: Pick<SidebarConversation, "id">) => `/conversations/${c.id}`

/**
 * 每个会话落在哪个另列的分类（CONVERSATION_CATEGORIES）：自己命中的，否则跟着父会话（一路往上找）。
 * categoryOf 只看会话自己。
 */
export function resolveCategories(
  records: ReadonlyArray<ConversationRecord>,
  categoryOf?: (record: ConversationRecord) => string | undefined
): Map<string, string> {
  const out = new Map<string, string>()
  if (!categoryOf) return out
  const byId = new Map(records.map((r) => [r.id, r]))
  const own = new Map<string, string | undefined>()
  const ownOf = (r: ConversationRecord) => {
    if (!own.has(r.id)) own.set(r.id, categoryOf(r))
    return own.get(r.id)
  }
  for (const r of records) {
    const seen = new Set<string>()
    let cur: ConversationRecord | undefined = r
    let found: string | undefined
    while (cur && !seen.has(cur.id)) {
      seen.add(cur.id)
      found = ownOf(cur)
      if (found) break
      cur = cur.parentConversationId ? byId.get(cur.parentConversationId) : undefined
    }
    if (found) out.set(r.id, found)
  }
  return out
}

/**
 * 树里放哪些会话（L58）：会话面板 = 不在现存工程里的（liveProjects 是现有的工程；不给 = 凡是带工程的都不放）；
 * 某个工程 = 只有它的。工程插件停用（没有现存工程）时，工程里的会话回到会话面板，不会两边都看不到。
 */
export type SidebarTreeScope =
  | { kind: "conversations"; liveProjects?: ReadonlySet<string> }
  | { kind: "project"; projectId: string }

export function inTreeScope(record: Pick<ConversationRecord, "projectId">, scope: SidebarTreeScope): boolean {
  if (scope.kind === "project") return record.projectId === scope.projectId
  if (!record.projectId) return true
  return scope.liveProjects ? !scope.liveProjects.has(record.projectId) : false
}

const CONVERSATIONS_SCOPE: SidebarTreeScope = { kind: "conversations" }

export function buildSidebarTree(
  records: ReadonlyArray<ConversationRecord>,
  categoryOf?: (record: ConversationRecord) => string | undefined,
  scope: SidebarTreeScope = CONVERSATIONS_SCOPE
): SidebarConversation[] {
  const now = Date.now()
  const categories = resolveCategories(records, categoryOf)
  const byId = new Map<string, SidebarConversation & { children?: SidebarConversation[] }>()
  const rawParentById = new Map<string, string>()
  const scoped = records.filter((r) => inTreeScope(r, scope))
  for (const r of scoped) {
    if (r.parentConversationId) rawParentById.set(r.id, r.parentConversationId)
  }
  // 运行或等待中的子代理保留整条父链，哪怕中间的代理已经结束。
  const visibleIds = new Set<string>()
  for (const r of scoped) {
    if (r.parentConversationId && r.subagentStatus !== "running" && r.subagentStatus !== "waiting") continue
    let id: string | undefined = r.id
    while (id && !visibleIds.has(id)) {
      visibleIds.add(id)
      id = rawParentById.get(id)
    }
  }
  const visible = scoped.filter((r) => visibleIds.has(r.id))
  for (const r of visible) {
    const refMs = r.updatedAt ?? r.createdAt ?? now
    const minutesAgo = Math.max(0, Math.floor((now - refMs) / 60_000))
    byId.set(r.id, {
      id: r.id,
      title: r.title,
      minutesAgo,
      sortOrder: r.sortOrder,
      machine: r.machine,
      preset: r.preset,
      unread: r.unread,
      pinned: r.pinned,
      archived: r.archived,
      running: r.running,
      pendingApproval: r.pendingApproval,
      automation: r.automation,
      folderId: r.folderId,
      tags: r.tags && r.tags.length > 0 ? r.tags : undefined,
      pr: r.pullRequests && r.pullRequests.length > 0 ? "open" : undefined,
      runtime: r.runtime,
      runtimeName: r.runtimeName,
      trackMode: r.trackMode,
      forkStatus: r.forkStatus,
      forkProgressPct: r.forkProgressPct,
      forkStageLabel: r.forkStageLabel,
      forkErrorMessage: r.forkErrorMessage,
      category: categories.get(r.id),
    })
  }
  const roots: SidebarConversation[] = []
  for (const r of visible) {
    const node = byId.get(r.id)
    if (!node) continue
    const rawParent = r.parentConversationId
    let parent: (SidebarConversation & { children?: SidebarConversation[] }) | undefined
    if (rawParent && rawParent !== r.id && byId.has(rawParent)) {
      const visited = new Set<string>([r.id])
      let cur: string | undefined = rawParent
      let cycle = false
      while (cur) {
        if (visited.has(cur)) {
          cycle = true
          break
        }
        visited.add(cur)
        const nextParent = rawParentById.get(cur)
        cur = nextParent && byId.has(nextParent) ? nextParent : undefined
      }
      if (!cycle) {
        const candidate = byId.get(rawParent)
        if (candidate && Boolean(candidate.archived) === Boolean(node.archived)) {
          parent = candidate
        }
      }
    }
    if (parent) {
      parent.children = parent.children ? [...parent.children, node] : [node]
    } else {
      roots.push(node)
    }
  }
  for (const root of roots) markChildActivity(root)
  return roots
}

function runningInTree(node: SidebarConversation): boolean {
  return Boolean(node.running || node.childRunning)
}

function markChildActivity(node: SidebarConversation): void {
  for (const child of node.children ?? []) {
    markChildActivity(child)
    if (runningInTree(child)) node.childRunning = true
    if (conversationNeedsInput(child) || child.childNeedsInput) node.childNeedsInput = true
  }
}

export function hasUnreadConversations(
  items: ReadonlyArray<SidebarConversation>
): boolean {
  return items.some(
    (c) => Boolean(c.unread) || (c.children ? hasUnreadConversations(c.children) : false)
  )
}

export function collectAppliedConversationTags(
  records: ReadonlyArray<ConversationRecord>,
  selectedTags?: readonly string[],
  scope: SidebarTreeScope = CONVERSATIONS_SCOPE
): string[] {
  const tagSet = new Set<string>()
  for (const r of records) {
    if (!inTreeScope(r, scope)) continue
    for (const tag of r.tags ?? []) {
      const clean = tag.trim()
      if (clean) tagSet.add(clean)
    }
  }
  for (const selected of selectedTags ?? []) {
    if (selected) tagSet.add(selected)
  }
  return [...tagSet].sort((a, b) => compareText(a, b))
}

/** 每一类筛选的判定：某一类选了若干值 = 命中其中任一即可；各类之间是「且」。 */
export const FILTER_TESTS: Record<
  string,
  (c: SidebarConversation, value: string) => boolean
> = {
  origin: (c, v) => (v === "local" ? !c.machine : c.machine === v),
  type: (c, v) => (v === "agent" ? Boolean(c.preset) : !c.preset),
  status: (c, v) =>
    v === "running"
      ? runningInTree(c) && !c.pendingApproval
      : v === "approval"
        ? Boolean(c.pendingApproval)
        : v === "unread"
          ? Boolean(c.unread)
          : !runningInTree(c) && !c.pendingApproval,
  tags: (c, v) => Boolean(c.tags?.includes(v)),
  automation: (c, v) => (v === "auto" ? Boolean(c.automation) : !c.automation),
  pr: (c, v) => (v === "none" ? !c.pr : c.pr === v),
  updated: (c, v) => dateBucket(c.minutesAgo) === v,
}

export function passesFilters(
  c: SidebarConversation,
  filters: ViewState["filters"]
): boolean {
  return Object.entries(FILTER_TESTS).every(([key, test]) => {
    const values = filters[key] ?? []
    return values.length === 0 || values.some((value) => test(c, value))
  })
}

export function sortItems(
  items: SidebarConversation[],
  sort: ViewState["sort"]
): SidebarConversation[] {
  const copy = [...items]
  if (sort === "manual") {
    copy.sort((a, b) => {
      const aHas = typeof a.sortOrder === "number" && a.sortOrder > 0
      const bHas = typeof b.sortOrder === "number" && b.sortOrder > 0
      if (aHas && bHas) return a.sortOrder! - b.sortOrder!
      if (aHas) return -1
      if (bHas) return 1
      return a.minutesAgo - b.minutesAgo
    })
  } else if (sort === "recent") {
    copy.sort((a, b) => a.minutesAgo - b.minutesAgo)
  } else if (sort === "oldest") {
    copy.sort((a, b) => b.minutesAgo - a.minutesAgo)
  } else {
    copy.sort((a, b) => compareText(a.title, b.title))
  }
  return copy
}

/** 解析每个文件夹的有效父文件夹 id（若父节点不存在或存在异常环路则回退为顶层 ""）。 */
export function resolveSafeFolderParents(
  folders: ReadonlyArray<ConversationFolder>
): Map<string, string> {
  const byId = new Map(folders.map((f) => [f.id, f]))
  const safeParent = new Map<string, string>()
  for (const f of folders) {
    const rawParent = f.parentFolderId ?? ""
    if (!rawParent || !byId.has(rawParent) || rawParent === f.id) {
      safeParent.set(f.id, "")
      continue
    }
    const visited = new Set<string>([f.id])
    let cur: string | undefined = rawParent
    let cycle = false
    while (cur) {
      if (visited.has(cur)) {
        cycle = true
        break
      }
      visited.add(cur)
      cur = byId.get(cur)?.parentFolderId
    }
    safeParent.set(f.id, cycle ? "" : rawParent)
  }
  return safeParent
}

function conversationBucketOf(
  c: SidebarConversation,
  validFolderIds: ReadonlySet<string>
): string {
  if (c.archived) return "archived"
  if (c.category) {
    // 另列一栏的会话在栏里只分文件夹 / 散放（跑着、置顶都不把它挪出这一栏）。
    const folder = c.folderId && validFolderIds.has(c.folderId) ? c.folderId : ""
    return `category:${c.category}:${folder}`
  }
  if (runningInTree(c)) return "running"
  if (c.pinned) return "pinned"
  if (c.folderId && validFolderIds.has(c.folderId)) return `folder:${c.folderId}`
  return "loose"
}

function normalizeForestByBucket(
  items: ReadonlyArray<SidebarConversation>,
  validFolderIds: ReadonlySet<string>,
  revealChildren: boolean
): SidebarConversation[] {
  const visited = new Set<string>()
  if (!revealChildren) {
    const flat: SidebarConversation[] = []
    const walkFlat = (list: ReadonlyArray<SidebarConversation>) => {
      for (const node of list) {
        if (visited.has(node.id)) continue
        visited.add(node.id)
        flat.push({ ...node, children: undefined })
        if (node.children && node.children.length > 0) {
          walkFlat(node.children)
        }
      }
    }
    walkFlat(items)
    return flat
  }

  const topRoots: SidebarConversation[] = []
  const promotedRoots: SidebarConversation[] = []

  const visitTree = (node: SidebarConversation): SidebarConversation | null => {
    if (visited.has(node.id)) return null
    visited.add(node.id)
    const ownBucket = conversationBucketOf(node, validFolderIds)
    const sameBucketChildren: SidebarConversation[] = []
    for (const child of node.children ?? []) {
      const cleaned = visitTree(child)
      if (!cleaned) continue
      if (conversationBucketOf(cleaned, validFolderIds) === ownBucket) {
        sameBucketChildren.push(cleaned)
      } else {
        promotedRoots.push(cleaned)
      }
    }
    return sameBucketChildren.length > 0
      ? { ...node, children: sameBucketChildren }
      : { ...node, children: undefined }
  }

  for (const item of items) {
    const cleaned = visitTree(item)
    if (cleaned) topRoots.push(cleaned)
  }

  return [...topRoots, ...promotedRoots]
}

function filterAndSortForest(
  nodes: ReadonlyArray<SidebarConversation>,
  filters: ViewState["filters"],
  sort: ViewState["sort"]
): SidebarConversation[] {
  const out: SidebarConversation[] = []
  for (const node of nodes) {
    const matchingChildren = node.children
      ? filterAndSortForest(node.children, filters, sort)
      : []
    if (passesFilters(node, filters)) {
      out.push(
        matchingChildren.length > 0
          ? { ...node, children: matchingChildren }
          : { ...node, children: undefined }
      )
    } else if (matchingChildren.length > 0) {
      out.push(...matchingChildren)
    }
  }
  return sortItems(out, sort)
}

/** 另列一栏的一类会话（partitionSidebarConversations 的结果）。 */
export interface CategorySection {
  id: string
  /** 栏里的会话（筛选、排序后，文件夹里的与散放的都在内）。 */
  members: SidebarConversation[]
  /** 不在文件夹里的那些。 */
  loose: SidebarConversation[]
  /** 栏里出现的文件夹：里面（连同子文件夹）有这一栏的会话（不看筛选）。 */
  folderIds: ReadonlySet<string>
  /** 这一栏有没归档的会话（不看筛选）：没有时整栏不出现。 */
  present: boolean
}

/**
 * 文件夹出现在哪：里面（连同子文件夹）有某一栏的会话就在那一栏；有普通会话的在「最近」。一个会话都没有的跟着上一层
 * （上一层在「最近」或它在顶层 = 「最近」，否则跟上一层进那几栏）——清空了的文件夹同普通文件夹一样留着。
 * 每一处列出的文件夹都连着它的上层。roots 是没归档、没筛选的顶层会话（子会话与父会话同一个文件夹）。
 */
export function placeFolders(
  roots: ReadonlyArray<SidebarConversation>,
  folders: ReadonlyArray<ConversationFolder>,
  safeFolderParents: ReadonlyMap<string, string>
): { normal: ReadonlySet<string>; byCategory: ReadonlyMap<string, ReadonlySet<string>> } {
  const valid = new Set(folders.map((f) => f.id))
  // 每个文件夹（往上的每一层都算）里有哪几类：普通会话记作 ""。
  const kinds = new Map<string, Set<string>>()
  for (const c of roots) {
    if (!c.folderId || !valid.has(c.folderId)) continue
    const kind = c.category ?? ""
    const seen = new Set<string>()
    for (let cur: string | undefined = c.folderId; cur && !seen.has(cur); cur = safeFolderParents.get(cur) || undefined) {
      seen.add(cur)
      const set = kinds.get(cur) ?? new Set<string>()
      set.add(kind)
      kinds.set(cur, set)
    }
  }
  // 一个会话都没有的文件夹：跟着上一层放（上一层在「最近」就只在「最近」）。
  const placed = new Map<string, ReadonlySet<string>>()
  const placeOf = (id: string, guard: Set<string>): ReadonlySet<string> => {
    const done = placed.get(id)
    if (done) return done
    let out: ReadonlySet<string> = kinds.get(id) ?? new Set<string>()
    if (out.size === 0) {
      const parent = safeFolderParents.get(id) ?? ""
      if (!parent || guard.has(parent)) out = new Set([""])
      else {
        guard.add(id)
        const up = placeOf(parent, guard)
        out = up.has("") ? new Set([""]) : up
      }
    }
    placed.set(id, out)
    return out
  }
  const normal = new Set<string>()
  const byCategory = new Map<string, Set<string>>()
  for (const f of folders) {
    for (const kind of placeOf(f.id, new Set())) {
      if (!kind) {
        normal.add(f.id)
        continue
      }
      const ids = byCategory.get(kind) ?? new Set<string>()
      ids.add(f.id)
      byCategory.set(kind, ids)
    }
  }
  return { normal, byCategory }
}

export function partitionSidebarConversations(params: {
  items: SidebarConversation[]
  folders: ReadonlyArray<ConversationFolder>
  view: ViewState
  /** 另列的几栏（按先后）；不给 = 没有。 */
  categories?: ReadonlyArray<{ id: string }>
}) {
  const { items, folders, view, categories = [] } = params
  const sortedFolders = [...folders].sort(
    (a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0) || compareText(a.name, b.name)
  )
  const safeFolderParents = resolveSafeFolderParents(sortedFolders)
  const validFolderIds = new Set(sortedFolders.map((f) => f.id))
  const revealChildren = view.revealChildren ?? true
  const bucketRoots = normalizeForestByBucket(items, validFolderIds, revealChildren)

  const unarchivedRoots = bucketRoots.filter((c) => !c.archived)
  const unarchivedVisible = filterAndSortForest(unarchivedRoots, view.filters, view.sort)
  const knownCategories = new Set(categories.map((c) => c.id))
  const inCategory = (c: SidebarConversation) => Boolean(c.category && knownCategories.has(c.category))
  const normalVisible = unarchivedVisible.filter((c) => !inCategory(c))
  const running = normalVisible.filter(runningInTree)
  const pinned = normalVisible.filter((c) => c.pinned && !runningInTree(c))
  const rest = normalVisible.filter((c) => !runningInTree(c) && !c.pinned)
  const loose = rest.filter((c) => !c.folderId || !validFolderIds.has(c.folderId))
  const placement = placeFolders(
    unarchivedRoots.map((c) => (inCategory(c) ? c : { ...c, category: undefined })),
    sortedFolders,
    safeFolderParents
  )
  const categorySections: CategorySection[] = categories.map(({ id }) => {
    const members = unarchivedVisible.filter((c) => c.category === id)
    return {
      id,
      members,
      loose: members.filter((c) => !c.folderId || !validFolderIds.has(c.folderId)),
      folderIds: placement.byCategory.get(id) ?? new Set<string>(),
      present: unarchivedRoots.some((c) => c.category === id),
    }
  })
  const archivedItems = view.showArchived
    ? filterAndSortForest(
        bucketRoots.filter((c) => Boolean(c.archived)),
        view.filters,
        view.sort
      )
    : []
  return {
    sortedFolders,
    safeFolderParents,
    unarchivedVisible,
    running,
    pinned,
    rest,
    loose,
    archivedItems,
    /** 「最近」里出现的文件夹。 */
    normalFolderIds: placement.normal,
    categorySections,
  }
}
