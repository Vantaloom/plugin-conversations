import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  ConversationsService as ConversationsRpcService,
  GetTimelineIndexRequestSchema,
  HarnessService,
} from "@vantaloom/contracts"
import { toast } from "@vantaloom/ui/components/sonner"
import { type Context, Service } from "@vantaloom/workbench-kernel"

import type { AgentConversationFlowEvent, ShellOutputReader } from "../../modules/conversation-flow/api"

import {
  type ArtifactContentState,
  type ConversationArtifact,
  type ConversationCreateOptions,
  type ConversationFolder,
  type ConversationLoadPhase,
  type ConversationRecord,
  type ConversationRecoveryAction,
  type ConversationSendOptions,
  type ConversationService,
  type ConversationSnapshot,
  type ConversationTimelineTick,
  CONVERSATIONS_SERVICE,
  type ForkConversationOptions,
  type QueuedMessage,
  type SendAttachment,
  type SendTrigger,
  type UpsertFolderOptions,
} from "../../modules/conversation-data/api"
import { CONVERSATION_DELETE_GUARDS, type ConversationDeleteGuard } from "../../modules/conversation-data/extension-points"
import { ArtifactBlobClient } from "./artifact-blob-client"
import { ConversationMutations } from "./conversation-mutations"
import { ConversationWatcher } from "./conversation-watcher"
import { DirectoryStore } from "./directory-store"
import { ForkRecoveryClient } from "./fork-recovery-client"
import {
  type ConversationServiceEnv,
  formatRpcError,
  type LiveConvState,
  msgText,
  nodeHeaders,
} from "./proto-mappers"
import { RoundNumbers } from "./round-numbers"
import { RoundWindowStore } from "./round-window-store"
import { TimelineLoader } from "./timeline-loader"
import { TurnController } from "./turn-controller"

export class LiveConversationService extends Service implements ConversationService {
  static provide = CONVERSATIONS_SERVICE

  private readonly listeners = new Set<() => void>()
  private readonly convStates = new Map<string, LiveConvState>()
  private syncedKey: string | null = null

  private readonly dirStore: DirectoryStore
  private readonly roundStore: RoundWindowStore
  private readonly timelineLoader: TimelineLoader
  private readonly turnController: TurnController
  private readonly mutations: ConversationMutations
  private readonly forkClient: ForkRecoveryClient
  private readonly artifactClient: ArtifactBlobClient
  private readonly watcher: ConversationWatcher
  private readonly roundNumbers: RoundNumbers
  readonly readShellOutput: ShellOutputReader

  constructor(ctx: Context) {
    super(ctx, CONVERSATIONS_SERVICE)

    const env: ConversationServiceEnv = {
      ctx,
      isLiveV3: () => this.isLiveV3(),
      connectionLoadPhase: () => this.connectionLoadPhase(),
      rpc: () => this.ctx.backend.transport.client(ConversationsRpcService),
      acpRpc: () => this.ctx.backend.transport.client(AcpHostService),
      harnessRpc: () => this.ctx.backend.transport.client(HarnessService),
      normalizeNodeId: (nodeId) => this.ctx.backend.normalizeNodeId(nodeId),
      onlineRemoteNodeIds: () => this.ctx.machines.onlineRemoteNodeIds(),
      machineGone: (nodeId) => this.ctx.machines.gone(nodeId),
      emitAll: () => this.emitAll(),
      invalidateConv: (st) => this.invalidateConv(st),
      notifyError: (message) => {
        toast.error(message)
      },
      notifyWarning: (message) => {
        toast.warning(message)
      },
      deleteGuards: () => this.ctx.ui.getContributions<ConversationDeleteGuard>(CONVERSATION_DELETE_GUARDS),
    }

    this.dirStore = new DirectoryStore(env, this.convStates, (id) => {
      void this.roundStore.loadConversationInitial(id, true)
    })
    this.roundStore = new RoundWindowStore(env, this.convStates, this.dirStore, (id, st) => {
      if (st.totalRounds >= 2 && !st.timelineLoaded) {
        void this.timelineLoader.loadTimeline(id)
      }
    })
    this.timelineLoader = new TimelineLoader(env, this.convStates, this.roundStore)
    this.turnController = new TurnController(env, this.convStates, this.dirStore, this.roundStore)
    this.mutations = new ConversationMutations(
      env,
      this.convStates,
      this.dirStore,
      this.roundStore,
      this.turnController
    )
    this.forkClient = new ForkRecoveryClient(env, this.convStates, this.dirStore, this.roundStore)
    this.artifactClient = new ArtifactBlobClient(env, this.convStates, this.dirStore)
    this.watcher = new ConversationWatcher(
      env,
      this.convStates,
      this.dirStore,
      this.roundStore,
      this.turnController,
      this.artifactClient
    )
    this.readShellOutput = this.artifactClient.readShellOutput
    this.roundNumbers = new RoundNumbers({
      loaded: (id, roundId) => {
        const st = this.convStates.get(id)
        if (!st) return undefined
        const tick = st.timelineTicks?.findIndex((t) => t.id === roundId) ?? -1
        if (tick >= 0) return tick + 1
        const slice = st.roundSlices.find((s) => s.roundId === roundId)
        return slice ? slice.roundIndex + 1 : undefined
      },
      record: (id) => (this.isLiveV3() && !this.dirStore.isRecentlyDeleted(id) ? this.dirStore.getById(id) : undefined),
      fetchIndex: async (id, machine) => {
        try {
          const res = await env.rpc().getTimelineIndex(create(GetTimelineIndexRequestSchema, { conversationId: id }), {
            headers: nodeHeaders(machine),
          })
          return res.rounds.map((r) => ({ roundId: r.roundId, roundIndex: r.roundIndex }))
        } catch (err) {
          throw new Error(formatRpcError(err))
        }
      },
      changed: () => this.emitAll(),
      failed: (message) => env.notifyError(message),
    })

    const refreshAllVisibleArtifacts = () => {
      void this.artifactClient.refreshArtifacts("local")
      for (const nodeId of this.ctx.machines.onlineRemoteNodeIds()) {
        void this.artifactClient.refreshArtifacts(nodeId)
      }
    }

    const syncConn = () => {
      const conn = this.ctx.backend.getConnectionSnapshot()
      if (!conn.connected || conn.wireMode !== "connect-v1") {
        if (this.syncedKey !== null) {
          this.syncedKey = null
          this.watcher.stopAll()
          this.artifactClient.resetOnDisconnect()
        }
        for (const st of this.convStates.values()) {
          st.snapshot = null
        }
        this.emitAll()
        return
      }
      const key = `${conn.bootId ?? "v3"}:${conn.lastConnectedAtMs ?? 0}`
      if (this.syncedKey === key) return
      this.syncedKey = key
      this.watcher.syncNodes(false)
      void this.dirStore.bootstrapDirectory(() => {
        refreshAllVisibleArtifacts()
        for (const [cid, st] of this.convStates) {
          if (st.status !== "ready") {
            void this.roundStore.loadConversationInitial(cid, true)
          }
        }
      })
    }

    const unsubMachines = this.ctx.machines.subscribe(() => {
      if (this.syncedKey !== null) this.watcher.syncNodes(true)
    })

    const unsubConn = this.ctx.backend.subscribeConnection(syncConn)
    this.ctx.on("backend/account-switched", () => {
      this.syncedKey = null
      this.watcher.stopAll()
      this.artifactClient.resetOnDisconnect()
      this.convStates.clear()
      this.dirStore.resetForAccountSwitch()
      this.emitAll()
      syncConn()
    })
    syncConn()

    this.ctx.effect(
      () => () => {
        unsubConn()
        unsubMachines()
        this.watcher.stopAll()
      },
      "conversations.live"
    )
  }

  private isLiveV3(): boolean {
    const conn = this.ctx.backend.getConnectionSnapshot()
    return conn.connected && conn.wireMode === "connect-v1"
  }

  private connectionLoadPhase(): ConversationLoadPhase {
    const conn = this.ctx.backend.getConnectionSnapshot()
    return conn.phase === "connecting" || conn.phase === "reconnecting" ? "connecting" : "error"
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  private emitAll(): void {
    for (const fn of this.listeners) fn()
  }

  private invalidateConv(st: LiveConvState): void {
    st.snapshot = null
    this.emitAll()
  }

  get homeConversationId(): string {
    return this.dirStore.homeConversationId
  }

  listStatus = (): ConversationLoadPhase => this.dirStore.listStatus()

  retryList = (): void => {
    if (!this.isLiveV3()) {
      void this.ctx.backend.refresh()
      return
    }
    this.watcher.syncNodes(false)
    void this.dirStore.bootstrapDirectory(() => {
      void this.artifactClient.refreshArtifacts("local")
      for (const nodeId of this.ctx.machines.onlineRemoteNodeIds()) {
        void this.artifactClient.refreshArtifacts(nodeId)
      }
    })
  }

  list = (): ReadonlyArray<ConversationRecord> => this.dirStore.list()
  folders = (): ReadonlyArray<ConversationFolder> => this.dirStore.folders()
  tags = (): ReadonlyArray<string> => this.dirStore.tags()
  created = (): ReadonlyArray<ConversationRecord> => this.dirStore.created()

  ensureRemoteConversationSummary = (
    machineId: string,
    convId: string
  ): Promise<ConversationRecord | null> =>
    this.dirStore.ensureRemoteConversationSummary(machineId, convId)

  get = (id: string): ConversationSnapshot => {
    const st = this.roundStore.ensureState(id)
    const live = this.isLiveV3()
    const effectiveStatus = live ? st.status : this.connectionLoadPhase()
    const effectiveError = live
      ? st.errorMessage
      : effectiveStatus === "error"
        ? (this.ctx.backend.getConnectionSnapshot().lastError ?? msgText("error.disconnected"))
        : undefined

    if (!st.snapshot || st.snapshot.status !== effectiveStatus || st.snapshot.errorMessage !== effectiveError) {
      const events: AgentConversationFlowEvent[] = []
      for (const slice of st.roundSlices) {
        for (const ev of slice.events) events.push(ev)
      }
      for (const ev of st.liveTailEvents) {
        events.push(ev)
      }
      st.snapshot = {
        record: st.record,
        events,
        running: live ? st.running : false,
        runStartedAt: live ? st.runStartedAt : undefined,
        queued: st.queued,
        status: effectiveStatus,
        errorMessage: effectiveError,
        hasEarlier: st.hasEarlier,
        loadingEarlier: st.loadingEarlier,
        hasMore: st.hasMore,
        loadingLater: st.loadingLater,
        totalRounds: st.totalRounds,
        loadedRounds: st.roundSlices.length,
      }
    }
    return st.snapshot
  }

  create = (options?: ConversationCreateOptions): ConversationRecord => this.mutations.create(options)
  update = (id: string, patch: Partial<ConversationRecord>): void => this.mutations.update(id, patch)
  deleteConversation = (id: string): Promise<boolean> => this.mutations.deleteConversation(id)
  markAllRead = (): void => this.dirStore.markAllRead()

  upsertFolder = (name: string, id?: string, options?: UpsertFolderOptions): ConversationFolder =>
    this.dirStore.upsertFolder(name, id, options)
  deleteFolder = (id: string): void => this.dirStore.deleteFolder(id)
  upsertTag = (tag: string, previousTag?: string): void => this.dirStore.upsertTag(tag, previousTag)
  deleteTag = (tag: string): void => this.dirStore.deleteTag(tag)

  truncateAfterRound = (id: string, roundId: string, inclusive?: boolean): Promise<void> =>
    this.forkClient.truncateAfterRound(id, roundId, inclusive)
  rollback = (id: string, input: import("../../modules/conversation-data/api").RollbackInput) => this.forkClient.rollback(id, input)
  rollbackContext = (id: string, roundId: string): Promise<void> =>
    this.forkClient.rollbackContext(id, roundId, true)
  forkConversation = (
    id: string,
    upToRoundId?: string,
    newTitle?: string,
    options?: ForkConversationOptions
  ): Promise<ConversationRecord | null> =>
    this.forkClient.forkConversation(id, upToRoundId, newTitle, options)
  recoverConversation = (id: string, action: ConversationRecoveryAction): Promise<void> =>
    this.forkClient.recoverConversation(id, action)

  insert = (id: string, event: Omit<AgentConversationFlowEvent, "id"> & { id?: string }): string =>
    this.mutations.insert(id, event)
  remove = (id: string, eventId: string): void => this.mutations.remove(id, eventId)

  send = (id: string, text: string, options?: ConversationSendOptions): void =>
    this.turnController.send(id, text, options)
  retryRound = (id: string, roundId: string, text: string, options?: ConversationSendOptions): void =>
    this.turnController.retryRound(id, roundId, text, options)
  stop = (id: string): void => this.turnController.stop(id)
  decideApproval = (id: string, approvalId: string, decision: "approve" | "reject", note?: string): void =>
    this.turnController.decideApproval(id, approvalId, decision, note)
  compactSession = (id: string, options?: ConversationSendOptions & { commandText?: string }): Promise<boolean> =>
    this.turnController.compactSession(id, options)

  setQueue = (id: string, queued: QueuedMessage[]): void => this.turnController.setQueue(id, queued)
  schedule = (id: string, text: string, attachments?: readonly SendAttachment[]): void =>
    this.turnController.schedule(id, text, attachments)
  setSendTrigger = (id: string, itemId: string, trigger: SendTrigger | undefined): void =>
    this.turnController.setSendTrigger(id, itemId, trigger)
  retractQueued = (id: string, itemId: string): Promise<boolean> =>
    this.turnController.retractQueued(id, itemId)
  nudge = (id: string, messageId: string, options?: ConversationSendOptions): void =>
    this.turnController.nudge(id, messageId, options)

  timeline = (id: string): ReadonlyArray<ConversationTimelineTick> | null =>
    this.timelineLoader.timeline(id)
  requestRoundPreview = (id: string, roundId: string): void =>
    this.timelineLoader.requestRoundPreview(id, roundId)
  ensureRoundLoaded = (id: string, roundId: string): Promise<void> =>
    this.roundStore.ensureRoundLoaded(id, roundId)
  roundNumber = (id: string, roundId: string): number | null | undefined =>
    this.roundNumbers.peek(id, roundId)
  findRoundNumber = (id: string, roundId: string): Promise<number | null> =>
    this.roundNumbers.find(id, roundId)

  loadEarlierRounds = (id: string): void => this.roundStore.loadEarlierRounds(id)
  loadLaterRounds = (id: string): void => this.roundStore.loadLaterRounds(id)
  requestRoundEvents = (id: string, roundId: string): void =>
    this.roundStore.requestRoundEvents(id, roundId)
  requestTraceEvents = (id: string, opts?: { maxRounds?: number; all?: boolean }): void =>
    this.roundStore.requestTraceEvents(id, opts)

  artifacts = (conversationId?: string): ReadonlyArray<ConversationArtifact> =>
    this.artifactClient.artifacts(conversationId)
  artifactsReady = (conversationId: string): boolean =>
    this.artifactClient.artifactsReady(conversationId)
  artifactContent = (artifactId: string, conversationId?: string): ArtifactContentState =>
    this.artifactClient.artifactContent(artifactId, conversationId)
}
