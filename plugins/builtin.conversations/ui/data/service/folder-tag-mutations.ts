import { create } from "@bufbuild/protobuf"
import {
  DeleteFolderRequestSchema,
  DeleteTagRequestSchema,
  UpsertFolderRequestSchema,
  UpsertTagRequestSchema,
  type ConversationFolderItem,
} from "@vantaloom/contracts"

import type { ConversationFolder, ConversationRecord, UpsertFolderOptions } from "../../modules/conversation-data/api"
import {
  type ConversationServiceEnv,
  formatRpcError,
  type LiveConvState,
  makeCmdMeta,
  msgText,
} from "./proto-mappers"

export interface FolderTagStoreHost {
  readonly env: ConversationServiceEnv
  readonly convStates: Map<string, LiveConvState>
  getFolders(): ReadonlyArray<ConversationFolder>
  setFolders(next: ReadonlyArray<ConversationFolder>): void
  getTags(): ReadonlyArray<string>
  setTags(next: ReadonlyArray<string>): void
  applyFoldersOnly(folders: readonly ConversationFolderItem[]): void
  mapDirItems(fn: (c: ConversationRecord) => ConversationRecord): void
  rebuildDirSnapshot(): void
}

export function performUpsertFolder(
  host: FolderTagStoreHost,
  name: string,
  id?: string,
  options?: UpsertFolderOptions
): ConversationFolder {
  const fid = id ?? `cf-${Date.now().toString(36)}`
  if (!host.env.isLiveV3()) {
    host.env.notifyError(msgText("error.disconnected"))
    return {
      id: fid,
      name,
      parentFolderId: options?.parentFolderId || undefined,
      sortOrder: options?.sortOrder,
    }
  }
  const prevFolders = host.getFolders()
  const idx = prevFolders.findIndex((f) => f.id === fid)
  const prev = idx >= 0 ? prevFolders[idx] : undefined
  const nextParent =
    options?.parentFolderId !== undefined ? options.parentFolderId || undefined : prev?.parentFolderId
  const nextSort =
    options?.sortOrder !== undefined
      ? options.sortOrder
      : (prev?.sortOrder ?? (prevFolders.length + 1) * 1000)
  const folder: ConversationFolder = {
    id: fid,
    name,
    parentFolderId: nextParent,
    sortOrder: nextSort,
  }
  const nextList =
    idx >= 0 ? prevFolders.map((f, i) => (i === idx ? folder : f)) : [...prevFolders, folder]
  nextList.sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0))
  host.setFolders(Object.freeze(nextList))
  host.env.emitAll()

  void host.env
    .rpc()
    .upsertFolder(
      create(UpsertFolderRequestSchema, {
        meta: makeCmdMeta(),
        folderId: fid,
        name,
        sortOrder: Math.max(0, Math.round(nextSort)),
        ...(options?.parentFolderId !== undefined ? { parentFolderId: options.parentFolderId } : {}),
      })
    )
    .then((res) => {
      host.applyFoldersOnly(res.folders)
      host.env.emitAll()
    })
    .catch((err) => {
      host.setFolders(prevFolders)
      host.env.emitAll()
      host.env.notifyError(formatRpcError(err))
    })
  return folder
}

export function performDeleteFolder(host: FolderTagStoreHost, id: string): void {
  if (!host.env.isLiveV3()) {
    host.env.notifyError(msgText("error.disconnected"))
    return
  }
  const prevFolders = host.getFolders()
  const prevFolderByConv = new Map<string, string | undefined>()
  const doomed = prevFolders.find((f) => f.id === id)
  const promotedParent = doomed?.parentFolderId
  host.setFolders(
    Object.freeze(
      prevFolders
        .filter((f) => f.id !== id)
        .map((f) => (f.parentFolderId === id ? { ...f, parentFolderId: promotedParent } : f))
    )
  )
  host.mapDirItems((c) => {
    if (c.folderId !== id) return c
    prevFolderByConv.set(c.id, c.folderId)
    return { ...c, folderId: undefined }
  })
  for (const st of host.convStates.values()) {
    if (st.record.folderId === id) {
      prevFolderByConv.set(st.record.id, id)
      st.record = { ...st.record, folderId: undefined }
      st.snapshot = null
    }
  }
  host.rebuildDirSnapshot()
  host.env.emitAll()

  void host.env
    .rpc()
    .deleteFolder(create(DeleteFolderRequestSchema, { meta: makeCmdMeta(), folderId: id }))
    .then((res) => {
      host.applyFoldersOnly(res.folders)
      host.env.emitAll()
    })
    .catch((err) => {
      host.setFolders(prevFolders)
      host.mapDirItems((c) => {
        if (!prevFolderByConv.has(c.id)) return c
        return { ...c, folderId: prevFolderByConv.get(c.id) }
      })
      for (const [cid, folderId] of prevFolderByConv) {
        const st = host.convStates.get(cid)
        if (st) {
          st.record = { ...st.record, folderId }
          st.snapshot = null
        }
      }
      host.rebuildDirSnapshot()
      host.env.emitAll()
      host.env.notifyError(formatRpcError(err))
    })
}

export function performUpsertTag(host: FolderTagStoreHost, tag: string, previousTag?: string): void {
  if (!host.env.isLiveV3()) {
    host.env.notifyError(msgText("error.disconnected"))
    return
  }
  const clean = tag.trim()
  const prev = previousTag?.trim() ?? ""
  if (!clean) return
  const prevTags = host.getTags()
  const prevTagsByConv = new Map<string, string[]>()

  if (prev && prev !== clean) {
    const next = prevTags.map((tItem) => (tItem === prev ? clean : tItem))
    host.setTags(Object.freeze([...new Set(next.includes(clean) ? next : [...next, clean])]))
    host.mapDirItems((c) => {
      if (!c.tags?.includes(prev)) return c
      prevTagsByConv.set(c.id, [...c.tags])
      const nextTags = [...new Set(c.tags.map((tItem) => (tItem === prev ? clean : tItem)))]
      return { ...c, tags: nextTags }
    })
    for (const st of host.convStates.values()) {
      if (st.record.tags?.includes(prev)) {
        if (!prevTagsByConv.has(st.record.id)) prevTagsByConv.set(st.record.id, [...st.record.tags])
        st.record = {
          ...st.record,
          tags: [...new Set(st.record.tags.map((tItem) => (tItem === prev ? clean : tItem)))],
        }
        st.snapshot = null
      }
    }
    host.rebuildDirSnapshot()
  } else if (!prevTags.includes(clean)) {
    host.setTags(Object.freeze([...prevTags, clean]))
  }
  host.env.emitAll()

  void host.env
    .rpc()
    .upsertTag(
      create(UpsertTagRequestSchema, {
        meta: makeCmdMeta(),
        tag: clean,
        previousTag: prev,
      })
    )
    .then((res) => {
      host.setTags(Object.freeze([...res.tags]))
      host.env.emitAll()
    })
    .catch((err) => {
      host.setTags(prevTags)
      if (prevTagsByConv.size > 0) {
        host.mapDirItems((c) => {
          const old = prevTagsByConv.get(c.id)
          return old ? { ...c, tags: old } : c
        })
        for (const [cid, old] of prevTagsByConv) {
          const st = host.convStates.get(cid)
          if (st) {
            st.record = { ...st.record, tags: old }
            st.snapshot = null
          }
        }
        host.rebuildDirSnapshot()
      }
      host.env.emitAll()
      host.env.notifyError(formatRpcError(err))
    })
}

export function performDeleteTag(host: FolderTagStoreHost, tag: string): void {
  if (!host.env.isLiveV3()) {
    host.env.notifyError(msgText("error.disconnected"))
    return
  }
  const clean = tag.trim()
  if (!clean) return
  const prevTags = host.getTags()
  const prevTagsByConv = new Map<string, string[]>()

  host.setTags(Object.freeze(prevTags.filter((tItem) => tItem !== clean)))
  host.mapDirItems((c) => {
    if (!c.tags?.includes(clean)) return c
    prevTagsByConv.set(c.id, [...c.tags])
    return { ...c, tags: c.tags.filter((tItem) => tItem !== clean) }
  })
  for (const st of host.convStates.values()) {
    if (st.record.tags?.includes(clean)) {
      if (!prevTagsByConv.has(st.record.id)) prevTagsByConv.set(st.record.id, [...st.record.tags])
      st.record = { ...st.record, tags: st.record.tags.filter((tItem) => tItem !== clean) }
      st.snapshot = null
    }
  }
  host.rebuildDirSnapshot()
  host.env.emitAll()

  void host.env
    .rpc()
    .deleteTag(
      create(DeleteTagRequestSchema, {
        meta: makeCmdMeta(),
        tag: clean,
      })
    )
    .then((res) => {
      host.setTags(Object.freeze([...res.tags]))
      host.env.emitAll()
    })
    .catch((err) => {
      host.setTags(prevTags)
      if (prevTagsByConv.size > 0) {
        host.mapDirItems((c) => {
          const old = prevTagsByConv.get(c.id)
          return old ? { ...c, tags: old } : c
        })
        for (const [cid, old] of prevTagsByConv) {
          const st = host.convStates.get(cid)
          if (st) {
            st.record = { ...st.record, tags: old }
            st.snapshot = null
          }
        }
        host.rebuildDirSnapshot()
      }
      host.env.emitAll()
      host.env.notifyError(formatRpcError(err))
    })
}
