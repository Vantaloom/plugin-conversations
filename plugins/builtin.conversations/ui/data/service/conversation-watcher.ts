import { create } from "@bufbuild/protobuf"
import {
  ConversationDeltaKind,
  ConversationsService as ConversationsRpcService,
  NodeTargetSchema,
  WatchConversationsRequestSchema,
  type ConversationArtifactItem,
  type ConversationEventItem,
  type ConversationFolderItem,
  type ConversationItem,
  type QueuedPromptItem,
} from "@vantaloom/contracts"

import { isRoundCutUserEvent } from "../../modules/conversation-data/round-cut"

import type { ArtifactBlobClient } from "./artifact-blob-client"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  envNormalizeNodeId,
  type LiveConvState,
  nodeHeaders,
} from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"
import type { TurnController } from "./turn-controller"

export interface ConversationWatchDeltaMsg {
  kind: ConversationDeltaKind
  conversationId: string
  conversation?: ConversationItem
  event?: ConversationEventItem
  queueRevision: bigint
  queued: readonly QueuedPromptItem[]
  folders: readonly ConversationFolderItem[]
  tags: readonly string[]
  artifact?: ConversationArtifactItem
  header?: { entityId: string }
}

export class ConversationWatcher {
  private readonly streams = new Map<string, AbortController>()
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly dirStore: DirectoryStore
  private readonly roundStore: RoundWindowStore
  private readonly turnController: TurnController
  private readonly artifactClient: ArtifactBlobClient

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    dirStore: DirectoryStore,
    roundStore: RoundWindowStore,
    turnController: TurnController,
    artifactClient: ArtifactBlobClient
  ) {
    this.env = env
    this.convStates = convStates
    this.dirStore = dirStore
    this.roundStore = roundStore
    this.turnController = turnController
    this.artifactClient = artifactClient
  }

  stopAll(): void {
    for (const ctrl of this.streams.values()) {
      ctrl.abort()
    }
    this.streams.clear()
  }

  /**
   * 对齐 `"local"` 与所有在线远端机器的 `watchConversations` 流：
   * - 新上线的远端机器：启动订阅流并立即触发一次 `refreshNodeDirectory` + `refreshArtifacts` 对齐离线期间增量；
   * - 离线的远端机器：只关闭该机器的订阅流，DirectoryStore 中保留其最后已知记录（防 Inbox 静音状态丢失）；
   * - 不在了的机器：连同它的会话一起去掉。
   */
  syncNodes(reconcileNewRemotes: boolean): void {
    if (!this.env.isLiveV3()) {
      this.stopAll()
      return
    }
    const desired = new Set<string>(["local"])
    for (const raw of this.env.onlineRemoteNodeIds?.() ?? []) {
      const clean = envNormalizeNodeId(this.env, raw)
      if (clean !== "local") desired.add(clean)
    }

    for (const [nodeId, ctrl] of this.streams) {
      if (!desired.has(nodeId)) {
        ctrl.abort()
        this.streams.delete(nodeId)
      }
    }
    this.dirStore.forgetGoneMachines()

    for (const nodeId of desired) {
      if (!this.streams.has(nodeId)) {
        this.startNodeStream(nodeId)
        if (reconcileNewRemotes && nodeId !== "local") {
          void this.dirStore
            .refreshNodeDirectory(nodeId, { applyFoldersAndTags: false })
            .then(() => {
              this.env.emitAll()
              for (const [cid, st] of this.convStates) {
                if (this.dirStore.ownerNodeOf(st.record) === nodeId && st.status !== "ready") {
                  void this.roundStore.loadConversationInitial(cid, true)
                }
              }
            })
            .catch(() => {})
          void this.artifactClient.refreshArtifacts(nodeId)
        }
      }
    }
  }

  private startNodeStream(nodeId: string): void {
    const ctrl = new AbortController()
    this.streams.set(nodeId, ctrl)
    const client = this.env.ctx.backend.forNode(nodeId).transport.client(ConversationsRpcService)

    void (async () => {
      while (!ctrl.signal.aborted && this.env.isLiveV3()) {
        try {
          const stream = client.watchConversations(
            create(WatchConversationsRequestSchema, {
              ...(nodeId !== "local" ? { target: create(NodeTargetSchema, { nodeId }) } : {}),
            }),
            { signal: ctrl.signal, headers: nodeHeaders(nodeId) }
          )
          for await (const msg of stream) {
            if (ctrl.signal.aborted) return
            this.handleWatchDelta(msg, nodeId)
          }
        } catch {
          if (ctrl.signal.aborted) return
          await new Promise((r) => setTimeout(r, 600))
        }
      }
    })()
  }

  handleWatchDelta(msg: ConversationWatchDeltaMsg, sourceNodeId = "local"): void {
    const cleanSource = envNormalizeNodeId(this.env, sourceNodeId)
    switch (msg.kind) {
      case ConversationDeltaKind.FOLDERS_UPDATED: {
        // 远端节点的文件夹 / 标签变更绝不覆盖本机工作台侧栏文件夹与标签！
        if (cleanSource !== "local") return
        this.dirStore.applyFoldersAndTags(msg.folders, msg.tags)
        this.env.emitAll()
        break
      }
      case ConversationDeltaKind.CONVERSATION_UPSERT: {
        if (msg.conversation) {
          if (!this.turnController.hasPendingWrites(msg.conversation.id)) {
            this.dirStore.upsertDirRecord(this.dirStore.mapItem(msg.conversation, cleanSource))
          } else {
            this.dirStore.syncRuntimeFlagsFromProto(msg.conversation, cleanSource)
          }
          this.env.emitAll()
        }
        break
      }
      case ConversationDeltaKind.CONVERSATION_REMOVE: {
        const cid = msg.conversationId
        this.dirStore.removeDirRecord(cid)
        this.convStates.delete(cid)
        this.env.emitAll()
        break
      }
      case ConversationDeltaKind.QUEUE_UPDATED: {
        this.turnController.acceptQueueSnapshot(msg.conversationId, msg.queueRevision, msg.queued)
        break
      }
      case ConversationDeltaKind.EVENT_APPEND: {
        if (msg.conversation) {
          if (!this.turnController.hasPendingWrites(msg.conversation.id)) {
            this.dirStore.upsertDirRecord(this.dirStore.mapItem(msg.conversation, cleanSource))
          } else {
            this.dirStore.syncRuntimeFlagsFromProto(msg.conversation, cleanSource)
          }
        }
        const st = this.convStates.get(msg.conversationId)
        if (st && msg.event) {
          const alreadyHasRound = st.roundSlices.some((s) => s.roundId === msg.event!.id)
          const ev = this.roundStore.internEvent(st, msg.event)
          const changed = this.roundStore.mergeLiveEventIntoState(st, ev, false)
          let metaChanged = false
          if (isRoundCutUserEvent(ev) && !alreadyHasRound) {
            st.totalRounds += 1
            if (st.hasMore) st.hasMore = true
            metaChanged = true
          }
          if (isRoundCutUserEvent(ev) && st.timelineTicks && !st.timelineTicks.some((t) => t.id === ev.id)) {
            st.timelineTicks = [
              ...st.timelineTicks,
              {
                id: ev.id,
                startedAt: ev.createdAt ?? Date.now(),
                volume: ev.title.length + (ev.detail?.length ?? 0),
                previewText: ev.title.slice(0, 600),
                attachments: ev.attachments,
              },
            ]
            metaChanged = true
          }
          if (changed || metaChanged) {
            this.env.invalidateConv(st)
          } else if (msg.conversation && !this.turnController.hasPendingWrites(msg.conversation.id)) {
            this.env.emitAll()
          }
        } else {
          this.env.emitAll()
        }
        break
      }
      case ConversationDeltaKind.EVENT_PATCH: {
        const st = this.convStates.get(msg.conversationId)
        if (st && msg.event) {
          const ev = this.roundStore.internEvent(st, msg.event)
          this.roundStore.mergeLiveEventIntoState(st, ev, true)
          this.env.invalidateConv(st)
        }
        break
      }
      case ConversationDeltaKind.EVENT_REMOVE: {
        const st = this.convStates.get(msg.conversationId)
        if (st) {
          void this.roundStore.loadConversationInitial(msg.conversationId, true)
        }
        break
      }
      case ConversationDeltaKind.ARTIFACT_UPSERT: {
        if (msg.artifact) {
          this.artifactClient.upsertArtifactFromWatch(msg.artifact)
        }
        break
      }
      case ConversationDeltaKind.ARTIFACT_REMOVE: {
        const artifactId = msg.header?.entityId
        if (artifactId) this.artifactClient.removeArtifactFromWatch(artifactId)
        else if (msg.conversationId) void this.artifactClient.refreshConversationArtifacts(msg.conversationId)
        break
      }
    }
  }
}
