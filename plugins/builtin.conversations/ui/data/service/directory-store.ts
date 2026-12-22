import { create } from "@bufbuild/protobuf"
import {
  GetConversationRequestSchema,
  ListConversationsRequestSchema,
  MarkAllConversationsReadRequestSchema,
  NodeTargetSchema,
  PageRequestSchema,
  type ConversationFolderItem,
  type ConversationItem,
} from "@vantaloom/contracts"

import type {
  ConversationFolder,
  ConversationLoadPhase,
  ConversationRecord,
  UpsertFolderOptions,
} from "../../modules/conversation-data/api"
import {
  type FolderTagStoreHost,
  performDeleteFolder,
  performDeleteTag,
  performUpsertFolder,
  performUpsertTag,
} from "./folder-tag-mutations"
import {
  type ConversationServiceEnv,
  envNormalizeNodeId,
  formatRpcError,
  type LiveConvState,
  makeCmdMeta,
  mapFolder,
  mapRecord,
  msgText,
  nodeHeaders,
} from "./proto-mappers"

const EMPTY_LIST: readonly ConversationRecord[] = Object.freeze([])
const EMPTY_FOLDERS: readonly ConversationFolder[] = Object.freeze([])
const EMPTY_TAGS: readonly string[] = Object.freeze([])
const NOT_FOUND_RE = /\[not_found\]|\bnot[ _]found\b/i

export class DirectoryStore {
  private dirPhase: ConversationLoadPhase = "loading"
  private dirItems: ConversationRecord[] = []
  private dirById = new Map<string, ConversationRecord>()
  private dirSnapshot: ReadonlyArray<ConversationRecord> = EMPTY_LIST
  private createdRecords: ConversationRecord[] = []
  private folderItems: ReadonlyArray<ConversationFolder> = EMPTY_FOLDERS
  private tagItems: ReadonlyArray<string> = EMPTY_TAGS
  private recentlyDeletedAt = new Map<string, number>()
  private inflightSummaries = new Map<string, Promise<ConversationRecord | null>>()
  private mutationSeq = 0
  private recordTouchSeq = new Map<string, number>()
  private recordRemovedSeq = new Map<string, number>()
  private completedRefreshStartSeqByNode = new Map<string, number>()
  private foldersTouchSeq = 0

  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly onForkUnblocked: (id: string) => void
  private readonly folderTagHost: FolderTagStoreHost

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    onForkUnblocked: (id: string) => void
  ) {
    this.env = env
    this.convStates = convStates
    this.onForkUnblocked = onForkUnblocked
    this.folderTagHost = {
      env,
      convStates,
      getFolders: () => this.folderItems,
      setFolders: (next) => {
        this.foldersTouchSeq = ++this.mutationSeq
        this.folderItems = next
      },
      getTags: () => this.tagItems,
      setTags: (next) => {
        this.foldersTouchSeq = ++this.mutationSeq
        this.tagItems = next
      },
      applyFoldersOnly: (folders) => this.applyFoldersOnly(folders),
      mapDirItems: (fn) => {
        this.dirItems = this.dirItems.map((c) => {
          const next = fn(c)
          if (next !== c) this.dirById.set(c.id, next)
          return next
        })
      },
      rebuildDirSnapshot: () => this.rebuildDirSnapshot(),
    }
  }

  ownerNodeOf(rec: Pick<ConversationRecord, "machine">): string {
    return envNormalizeNodeId(this.env, rec.machine)
  }

  resetForAccountSwitch(): void {
    this.dirPhase = "loading"
    this.dirItems = []
    this.createdRecords = []
    this.dirSnapshot = EMPTY_LIST
    this.folderItems = EMPTY_FOLDERS
    this.tagItems = EMPTY_TAGS
    for (const m of [this.dirById, this.recentlyDeletedAt, this.inflightSummaries, this.recordTouchSeq, this.recordRemovedSeq, this.completedRefreshStartSeqByNode]) m.clear()
  }

  mapItem(item: ConversationItem, sourceNodeId = "local"): ConversationRecord {
    return mapRecord(item, sourceNodeId, (id) => envNormalizeNodeId(this.env, id))
  }

  get homeConversationId(): string {
    return this.env.isLiveV3() ? (this.dirItems.find((c) => !c.archived)?.id ?? "") : ""
  }

  listStatus(): ConversationLoadPhase {
    return this.env.isLiveV3() ? this.dirPhase : this.env.connectionLoadPhase()
  }

  list(): ReadonlyArray<ConversationRecord> {
    if (!this.env.isLiveV3()) return EMPTY_LIST
    return this.dirSnapshot
  }

  folders(): ReadonlyArray<ConversationFolder> {
    if (!this.env.isLiveV3()) return EMPTY_FOLDERS
    return this.folderItems
  }

  tags(): ReadonlyArray<string> {
    if (!this.env.isLiveV3()) return EMPTY_TAGS
    return this.tagItems
  }

  created(): ReadonlyArray<ConversationRecord> {
    if (!this.env.isLiveV3()) return EMPTY_LIST
    return this.createdRecords
  }

  getById(id: string): ConversationRecord | undefined {
    return this.dirById.get(id)
  }

  addCreatedRecord(rec: ConversationRecord): void {
    this.recordTouchSeq.set(rec.id, ++this.mutationSeq)
    this.recordRemovedSeq.delete(rec.id)
    this.createdRecords = [...this.createdRecords, rec]
  }

  removeCreatedRecord(id: string): void {
    this.createdRecords = this.createdRecords.filter((c) => c.id !== id)
  }

  rebuildDirSnapshot(): void {
    this.dirItems.sort((a, b) => (b.updatedAt ?? b.createdAt ?? 0) - (a.updatedAt ?? a.createdAt ?? 0))
    this.dirSnapshot = Object.freeze([...this.dirItems])
  }

  markDeleted(id: string): void {
    this.recentlyDeletedAt.set(id, Date.now())
    this.recordRemovedSeq.set(id, ++this.mutationSeq)
  }

  unmarkDeleted(id: string): void {
    this.recentlyDeletedAt.delete(id)
    this.recordRemovedSeq.delete(id)
  }

  isRecentlyDeleted(id: string): boolean {
    const ts = this.recentlyDeletedAt.get(id)
    if (ts === undefined) return false
    if (Date.now() - ts > 30_000) {
      this.recentlyDeletedAt.delete(id)
      return false
    }
    return true
  }

  upsertDirRecord(rawRec: ConversationRecord): void {
    this.recentlyDeletedAt.delete(rawRec.id)
    this.recordTouchSeq.set(rawRec.id, ++this.mutationSeq)
    this.recordRemovedSeq.delete(rawRec.id)
    const prev = this.dirById.get(rawRec.id)
    const normalizedMachine =
      rawRec.machine !== undefined
        ? (() => {
            const norm = envNormalizeNodeId(this.env, rawRec.machine)
            return norm !== "local" ? norm : undefined
          })()
        : prev?.machine
    const rec: ConversationRecord =
      normalizedMachine !== rawRec.machine
        ? { ...rawRec, machine: normalizedMachine }
        : rawRec

    this.dirById.set(rec.id, rec)
    const idx = this.dirItems.findIndex((c) => c.id === rec.id)
    if (idx >= 0) this.dirItems[idx] = rec
    else this.dirItems.unshift(rec)
    this.rebuildDirSnapshot()

    const cIdx = this.createdRecords.findIndex((c) => c.id === rec.id)
    if (cIdx >= 0) {
      this.createdRecords = this.createdRecords.map((c, i) => (i === cIdx ? rec : c))
    }

    const st = this.convStates.get(rec.id)
    if (st) {
      const wasBlockedByFork = Boolean(st.record.forkStatus)
      st.record = rec
      st.recordLoaded = true
      st.running = Boolean(rec.running)
      if (!st.running) {
        st.runStartedAt = undefined
      }
      st.snapshot = null
      if (wasBlockedByFork && !rec.forkStatus && this.env.isLiveV3()) {
        this.onForkUnblocked(rec.id)
      }
    }
  }

  removeDirRecord(id: string): void {
    this.recordRemovedSeq.set(id, ++this.mutationSeq)
    this.dirById.delete(id)
    this.dirItems = this.dirItems.filter((c) => c.id !== id)
    this.createdRecords = this.createdRecords.filter((c) => c.id !== id)
    this.rebuildDirSnapshot()
  }

  /** 忘掉不在了的机器：它列过来的会话从列表里去掉，连同打开着的。 */
  forgetGoneMachines(): void {
    const gone = [...this.completedRefreshStartSeqByNode.keys()].filter((node) => node !== "local" && this.env.machineGone?.(node))
    if (gone.length === 0) return
    for (const node of gone) this.completedRefreshStartSeqByNode.delete(node)
    for (const rec of this.dirItems.filter((c) => gone.includes(this.ownerNodeOf(c)))) {
      this.removeDirRecord(rec.id)
      this.convStates.delete(rec.id)
    }
    this.env.emitAll()
  }

  syncRuntimeFlagsFromProto(item: ConversationItem, sourceNodeId = "local"): void {
    const mapped = this.mapItem(item, sourceNodeId)
    const prev = this.dirById.get(item.id)
    if (!prev) return
    this.recordTouchSeq.set(item.id, ++this.mutationSeq)
    const patched: ConversationRecord = {
      ...prev,
      running: mapped.running,
      pendingApproval: mapped.pendingApproval,
      subagentStatus: mapped.subagentStatus,
      forkStatus: mapped.forkStatus,
      forkProgressPct: mapped.forkProgressPct,
      forkStageLabel: mapped.forkStageLabel,
      forkErrorMessage: mapped.forkErrorMessage,
    }
    this.dirById.set(item.id, patched)
    const idx = this.dirItems.findIndex((c) => c.id === item.id)
    if (idx >= 0) this.dirItems[idx] = patched
    this.rebuildDirSnapshot()
    const st = this.convStates.get(item.id)
    if (st) {
      const wasBlockedByFork = Boolean(st.record.forkStatus)
      st.record = patched
      st.recordLoaded = true
      st.running = Boolean(mapped.running)
      if (!st.running) {
        st.runStartedAt = undefined
      }
      st.snapshot = null
      if (wasBlockedByFork && !patched.forkStatus && this.env.isLiveV3()) {
        this.onForkUnblocked(patched.id)
      }
    }
  }

  applyFoldersAndTags(folders: readonly ConversationFolderItem[], tags: readonly string[]): void {
    this.foldersTouchSeq = ++this.mutationSeq
    const mapped = folders.map(mapFolder)
    mapped.sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0))
    this.folderItems = Object.freeze(mapped)
    this.tagItems = Object.freeze([...tags])
  }

  applyFoldersOnly(folders: readonly ConversationFolderItem[]): void {
    this.foldersTouchSeq = ++this.mutationSeq
    const mapped = folders.map(mapFolder)
    mapped.sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0))
    this.folderItems = Object.freeze(mapped)
  }

  /**
   * 拉取并对齐单个节点的会话列表：只替换/清理属于该节点的记录，其余节点（含暂时离线的远端机器）保留最后已知记录；
   * 若 `listConversations` 在途期间 `watchConversations` 已推送增量（新建 / 更新 / 删除），按单调序号水位保留更新后的状态！
   */
  async refreshNodeDirectory(
    sourceNodeId: string,
    options?: { applyFoldersAndTags?: boolean }
  ): Promise<void> {
    const cleanNode = envNormalizeNodeId(this.env, sourceNodeId)
    const startSeq = this.mutationSeq
    const res = await this.env.rpc().listConversations(
      create(ListConversationsRequestSchema, {
        ...(cleanNode !== "local" ? { target: create(NodeTargetSchema, { nodeId: cleanNode }) } : {}),
        includeArchived: true,
        page: create(PageRequestSchema, { limit: 1000 }),
      }),
      { headers: nodeHeaders(cleanNode) }
    )
    if ((this.completedRefreshStartSeqByNode.get(cleanNode) ?? -1) > startSeq) return
    this.completedRefreshStartSeqByNode.set(cleanNode, startSeq)

    const mergedNodeRecords = new Map<string, ConversationRecord>()
    for (const item of res.items) {
      if (this.isRecentlyDeleted(item.id)) continue
      const removedSeq = this.recordRemovedSeq.get(item.id) ?? 0
      const touchedSeq = this.recordTouchSeq.get(item.id) ?? 0
      if (removedSeq > startSeq && removedSeq >= touchedSeq) continue
      const mapped = this.mapItem(item, cleanNode)
      const live = this.dirById.get(item.id)
      if (live && touchedSeq > startSeq) {
        const mappedTs = mapped.updatedAt ?? mapped.createdAt ?? 0
        const liveTs = live.updatedAt ?? live.createdAt ?? 0
        mergedNodeRecords.set(item.id, mappedTs > liveTs ? mapped : live)
      } else {
        mergedNodeRecords.set(item.id, mapped)
      }
    }
    for (const existing of this.dirItems) {
      if (this.ownerNodeOf(existing) !== cleanNode || mergedNodeRecords.has(existing.id)) continue
      const touchedSeq = this.recordTouchSeq.get(existing.id) ?? 0
      const removedSeq = this.recordRemovedSeq.get(existing.id) ?? 0
      if (touchedSeq > startSeq && touchedSeq > removedSeq) {
        mergedNodeRecords.set(existing.id, existing)
      }
    }

    const retainedOtherNodes = this.dirItems.filter(
      (c) => this.ownerNodeOf(c) !== cleanNode && !mergedNodeRecords.has(c.id)
    )
    this.dirById.clear()
    this.dirItems = [...mergedNodeRecords.values(), ...retainedOtherNodes]
    for (const r of this.dirItems) {
      this.dirById.set(r.id, r)
    }
    this.rebuildDirSnapshot()

    if (cleanNode === "local" && options?.applyFoldersAndTags !== false && this.foldersTouchSeq <= startSeq) {
      const prevSeq = this.foldersTouchSeq
      this.applyFoldersAndTags(res.folders, res.tags)
      this.foldersTouchSeq = prevSeq
    }

    for (const [cid, st] of this.convStates) {
      const hit = this.dirById.get(cid)
      if (hit) {
        st.record = hit
        st.recordLoaded = true
        st.snapshot = null
      }
    }
  }

  async bootstrapDirectory(onReady?: () => void): Promise<void> {
    this.dirPhase = "loading"
    this.env.emitAll()
    const remoteNodes = [
      ...new Set(
        (this.env.onlineRemoteNodeIds?.() ?? [])
          .map((id) => envNormalizeNodeId(this.env, id))
          .filter((id) => id !== "local")
      ),
    ]
    const localTask = this.refreshNodeDirectory("local", { applyFoldersAndTags: true }).then(
      () => {
        this.dirPhase = "ready"
        this.env.emitAll()
        onReady?.()
      },
      () => {
        this.dirPhase = "error"
        this.env.emitAll()
      }
    )
    const remoteTasks = remoteNodes.map((nodeId) =>
      this.refreshNodeDirectory(nodeId, { applyFoldersAndTags: false }).then(
        () => this.env.emitAll(),
        () => {}
      )
    )
    await Promise.allSettled([localTask, ...remoteTasks])
  }

  async ensureRemoteConversationSummary(machineId: string, convId: string): Promise<ConversationRecord | null> {
    const cleanId = convId.trim()
    if (!cleanId || this.isRecentlyDeleted(cleanId)) return null
    const existing = this.dirById.get(cleanId)
    if (existing) return existing
    if (!this.env.isLiveV3()) return null

    const cleanNode = envNormalizeNodeId(this.env, machineId)
    const inflightKey = `${cleanNode}::${cleanId}`
    const inflight = this.inflightSummaries.get(inflightKey)
    if (inflight) return inflight

    const task = (async (): Promise<ConversationRecord | null> => {
      try {
        const res = await this.env.rpc().getConversation(
          create(GetConversationRequestSchema, { conversationId: cleanId }),
          { headers: nodeHeaders(cleanNode) }
        )
        if (!res.conversation) return null
        const rec = this.mapItem(res.conversation, cleanNode)
        this.upsertDirRecord(rec)
        this.env.emitAll()
        return rec
      } catch (err) {
        const raw = err instanceof Error ? err.message : String(err ?? "")
        if (NOT_FOUND_RE.test(raw)) return null
        throw new Error(formatRpcError(err))
      } finally {
        this.inflightSummaries.delete(inflightKey)
      }
    })()
    this.inflightSummaries.set(inflightKey, task)
    return task
  }

  private patchUnreadByIds(ids: ReadonlySet<string>, unread: boolean): void {
    const seq = ++this.mutationSeq
    this.dirItems = this.dirItems.map((c) => {
      if (!ids.has(c.id)) return c
      const updated = { ...c, unread }
      this.dirById.set(c.id, updated)
      this.recordTouchSeq.set(c.id, seq)
      const st = this.convStates.get(c.id)
      if (st) {
        st.record = updated
        st.snapshot = null
      }
      return updated
    })
    this.rebuildDirSnapshot()
  }

  markAllRead(): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const affectedByNode = new Map<string, Set<string>>()
    const allUnread = new Set<string>()
    for (const c of this.dirItems) {
      if (!c.unread) continue
      allUnread.add(c.id)
      const nodeId = this.ownerNodeOf(c)
      const ids = affectedByNode.get(nodeId) ?? new Set<string>()
      ids.add(c.id)
      affectedByNode.set(nodeId, ids)
    }
    if (allUnread.size > 0) {
      this.patchUnreadByIds(allUnread, false)
      this.env.emitAll()
    }
    const targetNodes = affectedByNode.size > 0 ? [...affectedByNode.keys()] : ["local"]
    for (const nodeId of targetNodes) {
      const nodeAffected = affectedByNode.get(nodeId)
      void this.env
        .rpc()
        .markAllConversationsRead(
          create(MarkAllConversationsReadRequestSchema, { meta: makeCmdMeta(nodeId) }),
          { headers: nodeHeaders(nodeId) }
        )
        .catch((err) => {
          if (nodeAffected && nodeAffected.size > 0) {
            this.patchUnreadByIds(nodeAffected, true)
            this.env.emitAll()
          }
          this.env.notifyError(formatRpcError(err))
        })
    }
  }

  upsertFolder(name: string, id?: string, options?: UpsertFolderOptions): ConversationFolder {
    return performUpsertFolder(this.folderTagHost, name, id, options)
  }

  deleteFolder(id: string): void {
    performDeleteFolder(this.folderTagHost, id)
  }

  upsertTag(tag: string, previousTag?: string): void {
    performUpsertTag(this.folderTagHost, tag, previousTag)
  }

  deleteTag(tag: string): void {
    performDeleteTag(this.folderTagHost, tag)
  }
}
