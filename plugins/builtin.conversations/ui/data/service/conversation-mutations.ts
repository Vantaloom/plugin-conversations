import { create } from "@bufbuild/protobuf"
import {
  AppendConversationEventRequestSchema,
  CloseSessionRequestSchema,
  ConversationEventItemSchema,
  CreateConversationRequestSchema,
  DeleteConversationRequestSchema,
  RemoveConversationEventRequestSchema,
  UpdateConversationRequestSchema,
} from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

import type { ConversationCreateOptions, ConversationRecord } from "../../modules/conversation-data/api"
import type { ConversationDeletePlan } from "../../modules/conversation-data/extension-points"
import { runDeleteGuards } from "./delete-guards"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  envNormalizeNodeId,
  formatRpcError,
  type LiveConvState,
  makeCmdMeta,
  msgText,
  nodeHeaders,
  toProtoRemoteWorkspace,
} from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"
import type { TurnController } from "./turn-controller"

export { runDeleteGuards }

export class ConversationMutations {
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly dirStore: DirectoryStore
  private readonly roundStore: RoundWindowStore
  private readonly turnController: TurnController

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    dirStore: DirectoryStore,
    roundStore: RoundWindowStore,
    turnController: TurnController
  ) {
    this.env = env
    this.convStates = convStates
    this.dirStore = dirStore
    this.roundStore = roundStore
    this.turnController = turnController
  }

  create(options: ConversationCreateOptions = {}): ConversationRecord {
    if (!this.env.isLiveV3()) {
      const msg = msgText("error.disconnected")
      this.env.notifyError(msg)
      throw new Error(msg)
    }
    const now = Date.now()
    const id =
      typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
        ? `c-${crypto.randomUUID().slice(0, 12)}`
        : `c-${now.toString(36)}-${Math.random().toString(36).slice(2, 6)}`
    const title = options.title?.trim() || msgText("default.newTitle")
    const normalizedMachine = envNormalizeNodeId(this.env, options.machine)
    const machine = normalizedMachine !== "local" ? normalizedMachine : undefined
    const runtimeSvc = this.env.ctx?.get?.("agentRuntimes") as
      | {
          captureLaunchSnapshotJson?: (
            runtimeId: string,
            nodeId?: string,
            trackOverride?: "official" | "direct" | "custom"
          ) => string
          resolveInitialPoolLock?: (runtimeId: string, nodeId: string) => { trackMode: string }
        }
      | undefined
    const frozenLaunchConfigJson =
      options.launchConfigJson ||
      (options.runtime && runtimeSvc?.captureLaunchSnapshotJson?.(options.runtime, machine, options.trackMode)) ||
      undefined
    const track =
      options.trackMode ??
      (options.runtime
        ? runtimeSvc?.resolveInitialPoolLock?.(options.runtime, normalizedMachine)?.trackMode
        : "custom")
    const startsEmpty = track === "custom"
    const ownModels = options.allowedModelIds !== undefined
    const allowedModelIds = ownModels ? [...(options.allowedModelIds ?? [])] : startsEmpty ? [] : undefined
    const workspaceRoots =
      options.workspaceRoots && options.workspaceRoots.length > 0 ? [...options.workspaceRoots] : undefined
    const accessibleMachineIds =
      options.accessibleMachineIds && options.accessibleMachineIds.length > 0
        ? [...options.accessibleMachineIds]
        : undefined
    const remoteWorkspaces =
      options.remoteWorkspaces && options.remoteWorkspaces.length > 0
        ? options.remoteWorkspaces.map((rw) => ({ ...rw }))
        : undefined

    const record: ConversationRecord = {
      id,
      title,
      machine,
      ...(accessibleMachineIds ? { accessibleMachineIds } : {}),
      ...(remoteWorkspaces ? { remoteWorkspaces } : {}),
      ...(options.parentNodeId ? { parentNodeId: options.parentNodeId } : {}),
      runtime: options.runtime,
      runtimeName: options.runtimeName,
      preset: options.preset,
      trackMode: options.trackMode,
      connectionPoolKey: options.connectionPoolKey,
      launchConfigJson: frozenLaunchConfigJson,
      ...(allowedModelIds ? { allowedModelIds, allowedModelsInitialized: true } : {}),
      ...(ownModels && options.subagentModelIds ? { subagentModelIds: [...options.subagentModelIds] } : {}),
      ...(ownModels && options.subagentInheritDisabled ? { subagentInheritDisabled: true } : {}),
      ...(options.temporary ? { temporary: true, temporarySince: now } : {}),
      ...(options.projectId ? { projectId: options.projectId, projectTitle: options.projectTitle } : {}),
      ...(workspaceRoots ? { workspaceRoots } : {}),
      tags: [],
      createdBy: "self",
      createdAt: now,
      updatedAt: now,
      subscribers: [],
    }

    const st: LiveConvState = {
      record,
      recordLoaded: true,
      status: "ready",
      running: false,
      queued: [],
      queueRevision: 1n,
      totalRounds: 0,
      prevCursor: "",
      nextCursor: "",
      hasEarlier: false,
      hasMore: false,
      loadingEarlier: false,
      loadingLater: false,
      eventPool: new Map(),
      expandedRounds: new Map(),
      loadingRoundIds: new Set(),
      roundSlices: [],
      liveTailEvents: [],
      timelineTicks: [],
      timelineLoaded: true,
      timelineLoading: false,
      previewInFlight: new Set(),
      snapshot: null,
    }
    this.convStates.set(id, st)
    this.dirStore.addCreatedRecord(record)
    this.dirStore.upsertDirRecord(record)
    this.env.emitAll()

    this.turnController.enqueueConvWrite(id, async () => {
      try {
        const nodeId = normalizedMachine
        const res = await this.env.rpc().createConversation(
          create(CreateConversationRequestSchema, {
            // meta 和请求头选定宿主，宿主本地的记录用空 nodeId，避免保存调用端的机器别名。
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            title,
            runtime: options.runtime ?? "",
            runtimeName: options.runtimeName ?? "",
            preset: options.preset ?? "",
            trackMode: options.trackMode ?? "",
            connectionPoolKey: options.connectionPoolKey ?? "",
            launchConfigJson: frozenLaunchConfigJson ?? "",
            allowedModelsInitialized: Boolean(allowedModelIds),
            allowedModelIds: allowedModelIds ?? [],
            subagentModelIds: ownModels ? [...(options.subagentModelIds ?? [])] : [],
            subagentInheritDisabled: ownModels && Boolean(options.subagentInheritDisabled),
            temporary: Boolean(options.temporary),
            projectId: options.projectId ?? "",
            projectTitle: options.projectId ? (options.projectTitle ?? "") : "",
            workspaceRoots: workspaceRoots ?? [],
            accessibleMachineIds: accessibleMachineIds ?? [],
            remoteWorkspaces: (remoteWorkspaces ?? []).map(toProtoRemoteWorkspace),
            parentNodeId: options.parentNodeId ?? "",
          }),
          { headers: nodeHeaders(nodeId) }
        )
        if (res.conversation && this.turnController.pendingWriteCount(id) <= 1) {
          this.dirStore.upsertDirRecord(this.dirStore.mapItem(res.conversation, nodeId))
          this.env.emitAll()
        }
      } catch (err) {
        this.convStates.delete(id)
        this.dirStore.removeDirRecord(id)
        this.env.emitAll()
        this.env.notifyError(formatRpcError(err))
      }
    })

    return record
  }

  update(id: string, patch: Partial<ConversationRecord>): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const hadInDir = Boolean(this.dirStore.getById(id))
    const current = this.dirStore.getById(id) ?? this.roundStore.ensureState(id).record
    const isContentActivity =
      "title" in patch ||
      "done" in patch ||
      "branch" in patch ||
      "preset" in patch ||
      "runtime" in patch ||
      "runtimeName" in patch ||
      "running" in patch ||
      "pendingApproval" in patch ||
      "workspaceRoots" in patch ||
      "accessibleMachineIds" in patch ||
      "remoteWorkspaces" in patch ||
      "pullRequests" in patch
    const next: ConversationRecord = {
      ...current,
      ...patch,
      ...(patch.allowedModelIds !== undefined ? { allowedModelsInitialized: true } : {}),
      folderId: "folderId" in patch ? (patch.folderId || undefined) : current.folderId,
      branch: "branch" in patch ? (patch.branch || undefined) : current.branch,
      preset: "preset" in patch ? (patch.preset || undefined) : current.preset,
      runtime: "runtime" in patch ? (patch.runtime || undefined) : current.runtime,
      runtimeName: "runtimeName" in patch ? (patch.runtimeName || undefined) : current.runtimeName,
      trackMode: "trackMode" in patch ? (patch.trackMode || undefined) : current.trackMode,
      connectionPoolKey:
        "connectionPoolKey" in patch
          ? (patch.connectionPoolKey || undefined)
          : current.connectionPoolKey,
      activeModelId:
        "activeModelId" in patch ? (patch.activeModelId || undefined) : current.activeModelId,
      activeEffort:
        "activeEffort" in patch ? (patch.activeEffort || undefined) : current.activeEffort,
      launchConfigJson:
        "launchConfigJson" in patch
          ? (patch.launchConfigJson || undefined)
          : current.launchConfigJson,
      accessibleMachineIds:
        "accessibleMachineIds" in patch
          ? (patch.accessibleMachineIds && patch.accessibleMachineIds.length > 0
              ? [...patch.accessibleMachineIds]
              : undefined)
          : current.accessibleMachineIds,
      remoteWorkspaces:
        "remoteWorkspaces" in patch
          ? (patch.remoteWorkspaces && patch.remoteWorkspaces.length > 0
              ? patch.remoteWorkspaces.map((rw) => ({ ...rw }))
              : undefined)
          : current.remoteWorkspaces,
      pinned: patch.archived ? false : (patch.pinned ?? current.pinned),
      ...(patch.temporary === false
        ? { temporary: undefined, temporarySince: undefined, temporaryCleanupError: undefined }
        : {}),
      updatedAt: isContentActivity ? Date.now() : (current.updatedAt ?? Date.now()),
    }
    this.dirStore.upsertDirRecord(next)
    this.env.emitAll()

    this.turnController.enqueueConvWrite(id, async () => {
      try {
        const nodeId = envNormalizeNodeId(this.env, next.machine)
        const res = await this.env.rpc().updateConversation(
          create(UpdateConversationRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            title: patch.title,
            done: patch.done,
            pinned: patch.pinned,
            archived: patch.archived,
            unread: patch.unread,
            folderId: "folderId" in patch ? (patch.folderId ?? "") : undefined,
            sortOrder: "sortOrder" in patch ? BigInt(Math.trunc(patch.sortOrder ?? 0)) : undefined,
            branch: "branch" in patch ? (patch.branch ?? "") : undefined,
            preset: "preset" in patch ? (patch.preset ?? "") : undefined,
            runtime: "runtime" in patch ? (patch.runtime ?? "") : undefined,
            runtimeName: "runtimeName" in patch ? (patch.runtimeName ?? "") : undefined,
            replaceTags: patch.tags !== undefined,
            tags: patch.tags ? [...patch.tags] : [],
            replaceWorkspaceRoots: patch.workspaceRoots !== undefined,
            workspaceRoots: patch.workspaceRoots ? [...patch.workspaceRoots] : [],
            replaceAccessibleMachineIds: patch.accessibleMachineIds !== undefined,
            accessibleMachineIds: patch.accessibleMachineIds ? [...patch.accessibleMachineIds] : [],
            replaceRemoteWorkspaces: patch.remoteWorkspaces !== undefined,
            remoteWorkspaces: patch.remoteWorkspaces
              ? patch.remoteWorkspaces.map(toProtoRemoteWorkspace)
              : [],
            replacePullRequests: patch.pullRequests !== undefined,
            pullRequests: patch.pullRequests ? [...patch.pullRequests] : [],
            trackMode: "trackMode" in patch ? (patch.trackMode ?? "") : undefined,
            connectionPoolKey:
              "connectionPoolKey" in patch ? (patch.connectionPoolKey ?? "") : undefined,
            replaceAllowedModelIds: patch.allowedModelIds !== undefined,
            allowedModelIds: patch.allowedModelIds ? [...patch.allowedModelIds] : [],
            replaceSubagentModelIds: patch.subagentModelIds !== undefined,
            subagentModelIds: patch.subagentModelIds ? [...patch.subagentModelIds] : [],
            subagentInheritDisabled:
              "subagentInheritDisabled" in patch ? Boolean(patch.subagentInheritDisabled) : undefined,
            replaceSubagentModelSlots: patch.subagentModelSlots !== undefined,
            subagentModelSlots: patch.subagentModelSlots ? { ...patch.subagentModelSlots } : {},
            activeModelId: "activeModelId" in patch ? (patch.activeModelId ?? "") : undefined,
            activeEffort: "activeEffort" in patch ? (patch.activeEffort ?? "") : undefined,
            launchConfigJson:
              "launchConfigJson" in patch ? (patch.launchConfigJson ?? "") : undefined,
            temporary: "temporary" in patch ? Boolean(patch.temporary) : undefined,
          }),
          { headers: nodeHeaders(nodeId) }
        )
        if (res.conversation && this.turnController.pendingWriteCount(id) <= 1) {
          this.dirStore.upsertDirRecord(this.dirStore.mapItem(res.conversation, nodeId))
          this.env.emitAll()
        }
      } catch (err) {
        if (hadInDir) {
          this.dirStore.upsertDirRecord(current)
        } else {
          this.dirStore.removeDirRecord(id)
          const st = this.convStates.get(id)
          if (st) {
            st.record = current
            st.snapshot = null
          }
        }
        this.env.emitAll()
        this.env.notifyError(formatRpcError(err))
      }
    })
  }

  deleteConversation(id: string): Promise<boolean> {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return Promise.resolve(false)
    }
    const outcome = runDeleteGuards(this.env.deleteGuards?.() ?? [], id)
    if (outcome instanceof Promise) {
      return outcome.then(
        (plan) => (plan ? this.deleteNow(id, plan) : false),
        (err: unknown) => {
          this.env.notifyError(msgText("error.deleteFailed", { reason: formatRpcError(err) }))
          return false
        }
      )
    }
    return outcome ? this.deleteNow(id, outcome) : Promise.resolve(false)
  }

  private deleteNow(id: string, plan: ConversationDeletePlan): Promise<boolean> {
    let settle: (deleted: boolean) => void = () => {}
    const done = new Promise<boolean>((resolve) => {
      settle = resolve
    })
    const prevRec = this.dirStore.getById(id)
    const prevState = this.convStates.get(id)
    const wasCreated = this.dirStore.created().some((c) => c.id === id)

    this.dirStore.markDeleted(id)
    this.dirStore.removeDirRecord(id)
    this.convStates.delete(id)
    this.env.emitAll()

    this.turnController.enqueueConvWrite(id, async () => {
      const nodeId = envNormalizeNodeId(this.env, prevRec?.machine || prevState?.record.machine)
      const headers = nodeHeaders(nodeId)
      try {
        await this.env.acpRpc().closeSession(
          create(CloseSessionRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
          }),
          { headers }
        )
        const children = this.dirStore.list().filter((c) => c.parentConversationId === id)
        const res = await this.env.rpc().deleteConversation(
          create(DeleteConversationRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            keepFilesInUse: Boolean(plan.keepFilesInUse),
          }),
          { headers }
        )
        const kept = res?.keptPaths ?? []
        if (kept.length > 0) {
          this.env.notifyWarning(msgText("warning.filesKept", { count: kept.length, path: kept[0]! }))
        }
        for (const child of children) {
          void this.deleteConversation(child.id)
        }
        settle(true)
      } catch (err) {
        this.dirStore.unmarkDeleted(id)
        if (prevState) this.convStates.set(id, prevState)
        if (prevRec) {
          if (wasCreated) this.dirStore.addCreatedRecord(prevRec)
          this.dirStore.upsertDirRecord(prevRec)
        }
        this.env.emitAll()
        this.env.notifyError(msgText("error.deleteFailed", { reason: formatRpcError(err) }))
        settle(false)
      }
    })
    return done
  }

  insert(id: string, event: Omit<AgentConversationFlowEvent, "id"> & { id?: string }): string {
    const evId = event.id ?? `ev-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return evId
    }
    const st = this.roundStore.ensureState(id)
    const fullEv = { ...event, id: evId, createdAt: event.createdAt ?? Date.now() } as AgentConversationFlowEvent
    st.liveTailEvents = [...st.liveTailEvents, fullEv]
    this.env.invalidateConv(st)

    this.turnController.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = envNormalizeNodeId(this.env, rec.machine)
        await this.env.rpc().appendConversationEvent(
          create(AppendConversationEventRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            event: create(ConversationEventItemSchema, {
              id: evId,
              kind: String(event.kind),
              title: event.title ?? "",
              detail: event.detail ?? "",
              status: event.status ?? "",
              actionLabel: event.actionLabel ?? "",
              createdAtUnixMs: BigInt(fullEv.createdAt ?? Date.now()),
            }),
            fullDetail: event.detail ?? "",
          }),
          { headers: nodeHeaders(nodeId) }
        )
      } catch (err) {
        st.liveTailEvents = st.liveTailEvents.filter((e) => e.id !== evId)
        this.env.invalidateConv(st)
        this.env.notifyError(formatRpcError(err))
      }
    })
    return evId
  }

  remove(id: string, eventId: string): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.convStates.get(id)
    const prevTail = st ? [...st.liveTailEvents] : null
    const prevSlices = st ? [...st.roundSlices] : null
    if (st) {
      st.liveTailEvents = st.liveTailEvents.filter((e) => e.id !== eventId)
      st.roundSlices = st.roundSlices
        .map((s) => ({ ...s, events: s.events.filter((e) => e.id !== eventId) }))
        .filter((s) => s.events.length > 0)
      this.env.invalidateConv(st)
    }
    this.turnController.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = envNormalizeNodeId(this.env, rec.machine)
        await this.env.rpc().removeConversationEvent(
          create(RemoveConversationEventRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            eventId,
          }),
          { headers: nodeHeaders(nodeId) }
        )
      } catch (err) {
        if (st && prevTail && prevSlices) {
          st.liveTailEvents = prevTail
          st.roundSlices = prevSlices
          this.env.invalidateConv(st)
        }
        this.env.notifyError(formatRpcError(err))
      }
    })
  }
}
