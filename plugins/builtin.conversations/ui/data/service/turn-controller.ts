import { create } from "@bufbuild/protobuf"
import {
  AgentTrackMode,
  ApprovalDecisionKind,
  CancelTurnRequestSchema,
  CompactSessionRequestSchema,
  DecideAcpApprovalRequestSchema,
  DecideApprovalRequestSchema,
  AppendQueuedPromptRequestSchema,
  NudgeQueuedMessageRequestSchema,
  QueuedPromptItemSchema,
  RefreshInboxRequestSchema,
  QosTier,
  SendMessageRequestSchema,
  SetPromptQueueRequestSchema,
  StartTurnRequestSchema,
  StopConversationRunRequestSchema,
  TakeQueuedPromptsRequestSchema,
  type QueuedPromptItem,
  UpdateQueuedTriggerRequestSchema,
} from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

import type {
  ConversationRecord,
  ConversationSendOptions,
  ConversationTrackMode,
  QueuedMessage,
  SendAttachment,
  SendTrigger,
} from "../../modules/conversation-data/api"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  formatRpcError,
  type LiveConvState,
  makeCmdMeta,
  mapQueuedItem,
  toFlowAttachment,
  toPromptAttachment,
  toProtoAttachment,
  msgText,
  nodeHeaders,
  sendAttachmentOf,
  toProtoQueued,
  toProtoTrigger,
} from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"

export class TurnController {
  private writeChains = new Map<string, Promise<void>>()
  private pendingWriteCounts = new Map<string, number>()
  /** 写请求在路上时推来的最新收件箱快照（acceptQueueSnapshot），写请求都结束后补上。 */
  private heldQueueSnapshots = new Map<string, { revision: bigint; queued: readonly QueuedPromptItem[] }>()
  private stopEpochByConv = new Map<string, number>()
  private lastSendOptionsByConv = new Map<string, ConversationSendOptions>()
  /** 没能存下的消息：会话里没有它的轮，重试就是把它重新发出去。 */
  private unsentByConv = new Map<string, { text: string; options?: ConversationSendOptions }>()
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly dirStore: DirectoryStore
  private readonly roundStore: RoundWindowStore

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    dirStore: DirectoryStore,
    roundStore: RoundWindowStore
  ) {
    this.env = env
    this.convStates = convStates
    this.dirStore = dirStore
    this.roundStore = roundStore
  }

  hasPendingWrites(id: string): boolean {
    return (this.pendingWriteCounts.get(id) ?? 0) > 0
  }

  pendingWriteCount(id: string): number {
    return this.pendingWriteCounts.get(id) ?? 0
  }

  private getStopEpoch(id: string): number {
    return this.stopEpochByConv.get(id) ?? 0
  }

  /**
   * 服务端推来的收件箱快照（QUEUE_UPDATED）。按 queue_revision 排先后，比手上旧的不要。这个会话有写请求在路上时
   * 先记下最新的一份（写请求的回包只带它那一刻的队列，乐观改动也还没定），写请求都结束后再补上——以前是直接丢掉：
   * 发插话那次写请求还没结束时宿主就把这条交给了智能体（这一轮刚好在收尾），本地留着回包里那份旧队列，
   * 流底多出一条已交出去的「未读 · 撤回」（UX 7，agy-fixes-should.md §3）。
   */
  acceptQueueSnapshot(id: string, revision: bigint, queued: readonly QueuedPromptItem[]): void {
    const st = this.convStates.get(id)
    if (!st) return
    if (this.hasPendingWrites(id)) {
      const held = this.heldQueueSnapshots.get(id)
      if (!held || revision > held.revision) this.heldQueueSnapshots.set(id, { revision, queued })
      return
    }
    this.applyQueueSnapshot(st, revision, queued)
  }

  private applyQueueSnapshot(st: LiveConvState, revision: bigint, queued: readonly QueuedPromptItem[]): void {
    if (revision < st.queueRevision) return
    st.queueRevision = revision
    st.queued = queued.map(mapQueuedItem)
    this.env.invalidateConv(st)
  }

  private releaseHeldQueueSnapshot(id: string): void {
    const held = this.heldQueueSnapshots.get(id)
    if (!held) return
    this.heldQueueSnapshots.delete(id)
    const st = this.convStates.get(id)
    if (st) this.applyQueueSnapshot(st, held.revision, held.queued)
  }

  enqueueConvWrite(id: string, fn: () => Promise<void>): void {
    this.pendingWriteCounts.set(id, (this.pendingWriteCounts.get(id) ?? 0) + 1)
    const prev = this.writeChains.get(id) ?? Promise.resolve()
    const next = prev
      .catch(() => {})
      .then(async () => {
        try {
          await fn()
        } finally {
          const left = (this.pendingWriteCounts.get(id) ?? 1) - 1
          if (left <= 0) {
            this.pendingWriteCounts.delete(id)
            this.releaseHeldQueueSnapshot(id)
          } else this.pendingWriteCounts.set(id, left)
        }
      })
      .finally(() => {
        if (this.writeChains.get(id) === next) {
          this.writeChains.delete(id)
        }
      })
    this.writeChains.set(id, next)
  }

  private appendVisibleTurnError(st: LiveConvState, err: unknown): void {
    const errText = formatRpcError(err)
    const statusMatch = /\b(?:HTTP[/ ]+|http_|status[: ]+)([45]\d{2})\b/i.exec(errText)
    const httpCode = statusMatch ? Number(statusMatch[1]) : undefined
    const validHttp =
      httpCode && httpCode >= 400 && httpCode <= 599 && httpCode !== 424
        ? httpCode
        : undefined
    const errEv: AgentConversationFlowEvent = {
      id: `err-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      kind: "error",
      title: errText,
      detail: errText,
      status: "failed",
      retryable: true,
      ...(validHttp ? { httpStatus: validHttp, meta: String(validHttp) } : {}),
      createdAt: Date.now(),
    }
    st.liveTailEvents = [...st.liveTailEvents, errEv]
  }

  send(id: string, text: string, options?: ConversationSendOptions): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const trimmed = text.trim()
    const attachments = options?.attachments ?? []
    if (!id || (!trimmed && attachments.length === 0)) return

    if (options) {
      this.lastSendOptionsByConv.set(id, { ...options })
    }
    const now = Date.now()
    const sendEpoch = this.getStopEpoch(id)
    const cleanTitle = trimmed.replace(/\r\n?/g, "\n")
    const st = this.roundStore.ensureState(id)
    this.unsentByConv.delete(id)
    if (st.running) {
      // 智能体在干活：不打断、不排队，作为插话进收件箱；它一阶段工具调用结束时读到，读到之前可撤回。
      this.appendInbox(id, "interjection", cleanTitle, attachments)
      return
    }
    st.running = true
    st.runStartedAt = now
    const evId = `u-${now.toString(36)}-${Math.random().toString(36).slice(2, 7)}`
    const optEv: AgentConversationFlowEvent = {
      id: evId,
      kind: "user",
      title: cleanTitle,
      createdAt: now,
      ...(attachments.length > 0 ? { attachments: attachments.map(toFlowAttachment) } : {}),
    }
    const appendedOptimisticSlice = !st.hasMore
    if (appendedOptimisticSlice) {
      this.roundStore.commitLiveTailToLastRound(st)
      const nextRoundIndex = (st.roundSlices[st.roundSlices.length - 1]?.roundIndex ?? -1) + 1
      st.eventPool.set(evId, { rev: 1n, obj: optEv })
      st.roundSlices = [
        ...st.roundSlices,
        {
          roundId: evId,
          roundIndex: nextRoundIndex,
          events: [optEv],
        },
      ]
    }
    st.totalRounds += 1
    const addedTimelineTick = Boolean(st.timelineTicks && !st.timelineTicks.some((t) => t.id === evId))
    if (addedTimelineTick && st.timelineTicks) {
      st.timelineTicks = [
        ...st.timelineTicks,
        {
          id: evId,
          startedAt: now,
          volume: cleanTitle.length,
          previewText: cleanTitle.slice(0, 600),
        },
      ]
    }
    this.env.invalidateConv(st)

    const rollbackOptimisticSend = () => {
      st.running = false
      st.runStartedAt = undefined
      if (appendedOptimisticSlice) {
        st.roundSlices = st.roundSlices.filter((s) => s.roundId !== evId)
        st.eventPool.delete(evId)
      }
      st.totalRounds = Math.max(0, st.totalRounds - 1)
      if (addedTimelineTick && st.timelineTicks) {
        st.timelineTicks = st.timelineTicks.filter((t) => t.id !== evId)
      }
    }

    this.enqueueConvWrite(id, async () => {
      if (!this.convStates.has(id)) return
      if (this.getStopEpoch(id) !== sendEpoch) {
        rollbackOptimisticSend()
        this.env.invalidateConv(st)
        return
      }
      try {
        const loadedRec = await this.roundStore.ensureRecordLoaded(id)
        if (this.getStopEpoch(id) !== sendEpoch) {
          rollbackOptimisticSend()
          this.env.invalidateConv(st)
          return
        }
        const nodeId = loadedRec.machine || "local"
        const headers = nodeHeaders(nodeId)

        const res = await this.env.rpc().sendMessage(
          create(SendMessageRequestSchema, {
            meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
            conversationId: id,
            text: trimmed,
            source: "user",
            clientEventId: evId,
            attachments: attachments.map(toProtoAttachment),
          }),
          { headers }
        )

        const serverRec = res.conversation ? this.dirStore.mapItem(res.conversation, nodeId) : loadedRec
        const stoppedDuringSend = this.getStopEpoch(id) !== sendEpoch
        if (res.conversation && this.pendingWriteCount(id) <= 1) {
          this.dirStore.upsertDirRecord({ ...serverRec, running: !stoppedDuringSend })
        }

        if (st.hasMore) {
          await this.roundStore.loadConversationInitial(id, true)
        } else if (res.round && !st.roundSlices.some((s) => s.roundId === res.round!.roundId)) {
          const realSlice = this.roundStore.materializeRoundSlice(st, res.round)
          st.roundSlices = [...st.roundSlices, realSlice]
        }

        if (this.getStopEpoch(id) !== sendEpoch) {
          st.running = false
          st.runStartedAt = undefined
          if (res.conversation && this.pendingWriteCount(id) <= 1) {
            this.dirStore.upsertDirRecord({ ...serverRec, running: false })
          }
          this.env.invalidateConv(st)
          if (!res.conversation || res.conversation.running) {
            await this.env
              .rpc()
              .stopConversationRun(
                create(StopConversationRunRequestSchema, {
                  meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
                  conversationId: id,
                }),
                { headers }
              )
              .catch(() => {})
          }
          return
        }

        st.running = true
        this.env.invalidateConv(st)

        const invokePromise = this.startTurnFor(st, serverRec, evId, trimmed, options)

        void invokePromise.catch((err) => this.turnStartFailed(st, err))
      } catch (err) {
        rollbackOptimisticSend()
        this.unsentByConv.set(id, { text, options })
        this.appendVisibleTurnError(st, err)
        this.env.invalidateConv(st)
        this.env.notifyError(formatRpcError(err))
      }
    })
  }

  private turnStartFailed(st: LiveConvState, err: unknown): void {
    st.running = false
    st.runStartedAt = undefined
    this.appendVisibleTurnError(st, err)
    this.env.invalidateConv(st)
    this.env.notifyError(formatRpcError(err))
  }

  /** 最后一轮失败后原地再来一次：还是那一轮，宿主认得出上次断在哪里，让智能体接着做。 */
  retryRound(id: string, roundId: string, text: string, options?: ConversationSendOptions): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.roundStore.ensureState(id)
    if (st.running) return
    this.dropTailErrors(st)
    const unsent = this.unsentByConv.get(id)
    if (unsent) {
      this.send(id, unsent.text, { ...unsent.options, ...options, attachments: unsent.options?.attachments })
      return
    }
    if (!roundId) return
    if (options) this.lastSendOptionsByConv.set(id, { ...options })
    const epoch = this.getStopEpoch(id)
    st.running = true
    st.runStartedAt = Date.now()
    this.env.invalidateConv(st)
    this.enqueueConvWrite(id, async () => {
      if (!this.convStates.has(id) || this.getStopEpoch(id) !== epoch) return
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        if (this.getStopEpoch(id) !== epoch) return
        void this.startTurnFor(st, rec, roundId, text, options).catch((err) => this.turnStartFailed(st, err))
      } catch (err) {
        this.turnStartFailed(st, err)
      }
    })
  }

  /** 重试开始，收尾的错误行先收起：会话里的那条由宿主删掉，只在界面上的（没发到宿主的）到此为止。 */
  private dropTailErrors(st: LiveConvState): void {
    const withoutTail = (events: readonly AgentConversationFlowEvent[]) => {
      const end = events.findLastIndex((e) => e.kind !== "error" && e.kind !== "system-note")
      return events.filter((e, i) => i <= end || e.kind !== "error")
    }
    if (st.liveTailEvents.length > 0) {
      const kept = withoutTail(st.liveTailEvents)
      st.liveTailEvents = kept
      if (kept.length > 0) return
    }
    const last = st.roundSlices.at(-1)
    if (last) st.roundSlices = [...st.roundSlices.slice(0, -1), { ...last, events: withoutTail(last.events) }]
  }

  stop(id: string): void {
    const nextEpoch = this.getStopEpoch(id) + 1
    this.stopEpochByConv.set(id, nextEpoch)
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.convStates.get(id)
    const prevRunning = st?.running ?? false
    const prevRunStartedAt = st?.runStartedAt
    if (st) {
      st.running = false
      st.runStartedAt = undefined
      this.env.invalidateConv(st)
    }

    void (async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const headers = nodeHeaders(nodeId)
        const results = await Promise.allSettled([
          this.env.acpRpc().cancelTurn(
            create(CancelTurnRequestSchema, {
              meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
              conversationId: id,
            }),
            { headers }
          ),
          this.env.rpc().stopConversationRun(
            create(StopConversationRunRequestSchema, {
              meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
              conversationId: id,
            }),
            { headers }
          ),
        ])
        const [cancel, stop] = results
        if (stop.status === "rejected") throw stop.reason
        if (cancel.status === "rejected") this.env.notifyError(formatRpcError(cancel.reason))
      } catch (err) {
        if (st && prevRunning && this.getStopEpoch(id) === nextEpoch) {
          st.running = prevRunning
          st.runStartedAt = prevRunStartedAt
          this.env.invalidateConv(st)
        }
        this.env.notifyError(formatRpcError(err))
      }
    })()
  }

  decideApproval(id: string, approvalId: string, decision: "approve" | "reject", note?: string): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const protoDecision =
      decision === "approve" ? ApprovalDecisionKind.APPROVE_ONCE : ApprovalDecisionKind.REJECT
    const trimmedNote = note?.trim() ?? ""

    void (async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const headers = nodeHeaders(nodeId)
        let resolvedByHarness = false
        try {
          const res = await this.env.harnessRpc().decideApproval(
            create(DecideApprovalRequestSchema, {
              meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
              conversationId: id,
              approvalId,
              decision: protoDecision,
              note: trimmedNote,
            }),
            { headers }
          )
          resolvedByHarness = Boolean(res.resolved)
        } catch {
          // Fall through to ACP Host approval service
        }
        if (!resolvedByHarness) {
          const res = await this.env.acpRpc().decideAcpApproval(
            create(DecideAcpApprovalRequestSchema, {
              meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
              conversationId: id,
              approvalId,
              decision: protoDecision,
              note: trimmedNote,
            }),
            { headers }
          )
          if (trimmedNote && res.resolved && !res.noteDelivered) {
            this.env.notifyWarning(msgText("warning.approvalNoteNotDelivered"))
          }
        }
      } catch (err) {
        this.env.notifyError(formatRpcError(err))
      }
    })()
  }

  setQueue(id: string, queued: QueuedMessage[]): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.roundStore.ensureState(id)
    const prevQueued = [...st.queued]
    const snapshot = [...queued]
    st.queued = snapshot
    this.env.invalidateConv(st)

    this.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const res = await this.env.rpc().setPromptQueue(
          create(SetPromptQueueRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            expectedQueueRevision: st.queueRevision,
            queued: snapshot.map(toProtoQueued),
          }),
          { headers: nodeHeaders(nodeId) }
        )
        st.queueRevision = res.queueRevision
        if (this.pendingWriteCount(id) <= 1) {
          st.queued = res.queued.map(mapQueuedItem)
          this.env.invalidateConv(st)
        }
      } catch (err) {
        st.queued = prevQueued
        this.env.invalidateConv(st)
        this.env.notifyError(formatRpcError(err))
        void this.roundStore.loadConversationInitial(id, true)
      }
    })
  }

  nudge(id: string, messageId: string, options?: ConversationSendOptions): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    if (options) {
      this.lastSendOptionsByConv.set(id, { ...options })
    }
    const mergedOpts = options ?? this.lastSendOptionsByConv.get(id)
    const st = this.roundStore.ensureState(id)
    const nudgedIdx = st.queued.findIndex((q) => q.id === messageId)
    const nudgedItem = nudgedIdx >= 0 ? st.queued[nudgedIdx] : undefined
    if (st.running) {
      // 智能体在干活：这一条改成插话交给它（只拿走这一条，连同它的附件换成一条插话）。
      if (!nudgedItem) return
      void this.takeQueued(id, messageId).then((taken) => {
        if (taken) this.appendInbox(id, "interjection", taken.content, taken.attachments.map(sendAttachmentOf))
      })
      return
    }
    st.queued = st.queued.filter((q) => q.id !== messageId)
    this.env.invalidateConv(st)

    this.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const res = await this.env.rpc().nudgeQueuedMessage(
          create(NudgeQueuedMessageRequestSchema, {
            meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
            conversationId: id,
            messageId,
          }),
          { headers: nodeHeaders(nodeId) }
        )
        st.queueRevision = res.queueRevision
        const serverRec = res.conversation ? this.dirStore.mapItem(res.conversation, nodeId) : rec
        if (this.pendingWriteCount(id) <= 1) {
          st.queued = res.queued.map(mapQueuedItem)
          if (res.conversation) {
            this.dirStore.upsertDirRecord({ ...serverRec, running: true })
          }
        }

        const userEvProto = res.userEvent
        const promptText = (userEvProto?.title || nudgedItem?.content || "").trim()
        if (userEvProto && !st.hasMore) {
          this.roundStore.commitLiveTailToLastRound(st)
          if (!st.roundSlices.some((s) => s.roundId === userEvProto.id)) {
            const mappedEv = this.roundStore.internEvent(st, userEvProto)
            const nextRoundIndex =
              (st.roundSlices[st.roundSlices.length - 1]?.roundIndex ?? -1) + 1
            st.roundSlices = [
              ...st.roundSlices,
              {
                roundId: userEvProto.id,
                roundIndex: nextRoundIndex,
                events: [mappedEv],
              },
            ]
            st.totalRounds += 1
          }
        }
        st.running = true
        if (!st.runStartedAt) {
          st.runStartedAt = Date.now()
        }
        this.env.invalidateConv(st)

        if (userEvProto && promptText) {
          // 附件是这条消息自己的（不是上一次发送记下的那些）。
          const ownAttachments = userEvProto.attachments.map(sendAttachmentOf)
          void this.startTurnFor(st, serverRec, userEvProto.id, promptText, { ...mergedOpts, attachments: ownAttachments }).catch((err) =>
            this.turnStartFailed(st, err)
          )
        }
      } catch (err) {
        if (nudgedItem && !st.queued.some((q) => q.id === nudgedItem.id)) {
          const restored = [...st.queued]
          restored.splice(Math.min(Math.max(0, nudgedIdx), restored.length), 0, nudgedItem)
          st.queued = restored
          this.env.invalidateConv(st)
        }
        this.env.notifyError(formatRpcError(err))
      }
    })
  }

  /** 发起一轮（会话固化的智能体、连接模式与启动快照）。 */
  private startTurnFor(
    st: LiveConvState,
    serverRec: ConversationRecord,
    roundId: string,
    promptText: string,
    options?: ConversationSendOptions
  ) {
    const id = st.record.id
    const parentRec = id.startsWith("side:")
      ? this.dirStore.getById(id.slice("side:".length))
      : undefined
    const effectiveNodeId = st.record.machine ?? serverRec.machine ?? parentRec?.machine ?? "local"
    const rt = st.record.runtime || serverRec.runtime || parentRec?.runtime || ""
    const runtimeSvc = this.env.ctx.get("agentRuntimes") as
      | { getConversationTrackMode?: (convId: string, runtimeId: string) => ConversationTrackMode }
      | undefined
    const effectiveTrack =
      options?.trackMode ??
      st.record.trackMode ??
      serverRec.trackMode ??
      parentRec?.trackMode ??
      (rt ? runtimeSvc?.getConversationTrackMode?.(id, rt) : undefined)
    const protoTrackMode =
      effectiveTrack === "official"
        ? AgentTrackMode.OFFICIAL_SUBSCRIPTION
        : effectiveTrack === "direct"
          ? AgentTrackMode.DIRECT_ENDPOINT
          : effectiveTrack === "custom"
            ? AgentTrackMode.CUSTOM_GATEWAY
            : AgentTrackMode.UNSPECIFIED
    // 剥不剥离原生工具不在这里定：宿主（acp-host 的启动规划）按会话固化的启动快照与轨道自己算，宿主自己开的轮也走同一处。
    const frozenLaunchConfigJson =
      st.record.launchConfigJson ??
      serverRec.launchConfigJson ??
      parentRec?.launchConfigJson ??
      ""
    return this.env.acpRpc().startTurn(
      create(StartTurnRequestSchema, {
        meta: makeCmdMeta(effectiveNodeId, QosTier.P0_INTERACTIVE),
        conversationId: id,
        roundId,
        runtimeId: rt,
        promptText,
        workspaceRoots: st.record.workspaceRoots ?? serverRec.workspaceRoots ?? [],
        attachments: (options?.attachments ?? []).map(toPromptAttachment),
        modelId: options?.modelId ?? "",
        modeId: options?.modeId ?? "",
        effort: options?.effort ?? "",
        trackMode: protoTrackMode,
        launchConfigJson: frozenLaunchConfigJson,
      }),
      { headers: nodeHeaders(effectiveNodeId) }
    )
  }

  /** 往收件箱末尾加一条（插话 / 待发送），先乐观显示在对话流最下面。插话随后请宿主分派（智能体刚好做完时立刻开一轮）。 */
  private appendInbox(
    id: string,
    kind: "interjection" | "scheduled",
    content: string,
    attachments: readonly SendAttachment[] = []
  ): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.roundStore.ensureState(id)
    const tempId = `pending-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`
    st.queued = [...st.queued, { id: tempId, content, kind, createdAt: Date.now() }]
    this.env.invalidateConv(st)
    this.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const res = await this.env.rpc().appendQueuedPrompt(
          create(AppendQueuedPromptRequestSchema, {
            meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
            conversationId: id,
            item: create(QueuedPromptItemSchema, {
              ...toProtoQueued({ id: "", content, kind }),
              attachments: attachments.map(toProtoAttachment),
            }),
          }),
          { headers: nodeHeaders(nodeId) }
        )
        st.queueRevision = res.queueRevision
        st.queued = res.queued.map(mapQueuedItem)
        this.env.invalidateConv(st)
        if (kind === "interjection") await this.refreshInbox(id, nodeId)
      } catch (err) {
        st.queued = st.queued.filter((q) => q.id !== tempId)
        this.env.invalidateConv(st)
        this.env.notifyError(formatRpcError(err))
      }
    })
  }

  schedule(id: string, text: string, attachments: readonly SendAttachment[] = []): void {
    const content = text.trim().replace(/\r\n?/g, "\n")
    if (content || attachments.length > 0) this.appendInbox(id, "scheduled", content, attachments)
  }

  retractQueued(id: string, itemId: string): Promise<boolean> {
    return this.takeQueued(id, itemId).then((taken) => taken !== null)
  }

  /**
   * 从收件箱里只拿走这一条（服务端按 id 原子地取，不改写别的条目、不记成事件）。返回拿到的那条；
   * null = 没拿到（智能体已经读到了它、它已发出，或请求失败）。
   */
  private takeQueued(id: string, itemId: string): Promise<QueuedPromptItem | null> {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return Promise.resolve(null)
    }
    const st = this.roundStore.ensureState(id)
    const prev = st.queued
    if (!prev.some((q) => q.id === itemId)) return Promise.resolve(null)
    st.queued = prev.filter((q) => q.id !== itemId)
    this.env.invalidateConv(st)
    return new Promise((resolve) => {
      this.enqueueConvWrite(id, async () => {
        let nodeId = "local"
        try {
          const rec = await this.roundStore.ensureRecordLoaded(id)
          nodeId = rec.machine || "local"
          const res = await this.env.rpc().takeQueuedPrompts(
            create(TakeQueuedPromptsRequestSchema, {
              meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
              conversationId: id,
              ids: [itemId],
              recordEvents: false,
            }),
            { headers: nodeHeaders(nodeId) }
          )
          st.queueRevision = res.queueRevision
          st.queued = res.queued.map(mapQueuedItem)
          this.env.invalidateConv(st)
          resolve(res.taken[0] ?? null)
        } catch (err) {
          st.queued = prev
          this.env.invalidateConv(st)
          this.env.notifyError(formatRpcError(err))
          resolve(null)
          return
        }
        // 拿走的若是带条件的待发送消息，宿主的定时也随之撤掉。
        await this.refreshInbox(id, nodeId).catch((err: unknown) => this.env.notifyError(formatRpcError(err)))
      })
    })
  }

  setSendTrigger(id: string, itemId: string, trigger: SendTrigger | undefined): void {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return
    }
    const st = this.roundStore.ensureState(id)
    const prev = st.queued
    st.queued = st.queued.map((q) => (q.id === itemId ? { ...q, trigger } : q))
    this.env.invalidateConv(st)
    this.enqueueConvWrite(id, async () => {
      try {
        const rec = await this.roundStore.ensureRecordLoaded(id)
        const nodeId = rec.machine || "local"
        const res = await this.env.rpc().updateQueuedTrigger(
          create(UpdateQueuedTriggerRequestSchema, {
            meta: makeCmdMeta(nodeId),
            conversationId: id,
            id: itemId,
            trigger: trigger ? toProtoTrigger(trigger) : undefined,
          }),
          { headers: nodeHeaders(nodeId) }
        )
        st.queueRevision = res.queueRevision
        st.queued = res.queued.map(mapQueuedItem)
        this.env.invalidateConv(st)
        await this.refreshInbox(id, nodeId)
      } catch (err) {
        st.queued = prev
        this.env.invalidateConv(st)
        this.env.notifyError(formatRpcError(err))
      }
    })
  }

  /** 收件箱变了：请宿主重排定时、把该交的交出去。 */
  private async refreshInbox(id: string, nodeId: string): Promise<void> {
    await this.env.acpRpc().refreshInbox(
      create(RefreshInboxRequestSchema, { meta: makeCmdMeta(nodeId), conversationId: id }),
      { headers: nodeHeaders(nodeId) }
    )
  }

  async compactSession(id: string, options?: ConversationSendOptions & { commandText?: string }): Promise<boolean> {
    if (!this.env.isLiveV3()) {
      this.env.notifyError(msgText("error.disconnected"))
      return false
    }
    if (!id) return false
    const st = this.roundStore.ensureState(id)
    if (st.running) return false

    const mergedOpts = options ?? this.lastSendOptionsByConv.get(id)
    st.running = true
    st.runStartedAt = Date.now()
    this.env.invalidateConv(st)

    try {
      const rec = await this.roundStore.ensureRecordLoaded(id)
      const parentRec = id.startsWith("side:")
        ? this.dirStore.getById(id.slice("side:".length))
        : undefined
      const nodeId = rec.machine || parentRec?.machine || "local"
      const rt = st.record.runtime || rec.runtime || parentRec?.runtime || ""
      const runtimeSvc = this.env.ctx.get("agentRuntimes") as
        | { getConversationTrackMode?: (convId: string, runtimeId: string) => ConversationTrackMode }
        | undefined
      const effectiveTrack =
        mergedOpts?.trackMode ??
        st.record.trackMode ??
        rec.trackMode ??
        parentRec?.trackMode ??
        (rt ? runtimeSvc?.getConversationTrackMode?.(id, rt) : undefined)
      const protoTrackMode =
        effectiveTrack === "official"
          ? AgentTrackMode.OFFICIAL_SUBSCRIPTION
          : effectiveTrack === "direct"
            ? AgentTrackMode.DIRECT_ENDPOINT
            : effectiveTrack === "custom"
              ? AgentTrackMode.CUSTOM_GATEWAY
              : AgentTrackMode.UNSPECIFIED
      const lastRoundId =
        st.roundSlices[st.roundSlices.length - 1]?.roundId ?? ""

      const res = await this.env.acpRpc().compactSession(
        create(CompactSessionRequestSchema, {
          meta: makeCmdMeta(nodeId, QosTier.P0_INTERACTIVE),
          conversationId: id,
          roundId: lastRoundId,
          runtimeId: rt,
          workspaceRoots: st.record.workspaceRoots ?? rec.workspaceRoots ?? [],
          modelId: mergedOpts?.modelId ?? st.record.activeModelId ?? rec.activeModelId ?? "",
          modeId: mergedOpts?.modeId ?? "",
          effort: mergedOpts?.effort ?? st.record.activeEffort ?? rec.activeEffort ?? "",
          trackMode: protoTrackMode,
          launchConfigJson: st.record.launchConfigJson ?? rec.launchConfigJson ?? "",
          commandText: options?.commandText ?? "",
        }),
        { headers: nodeHeaders(nodeId) }
      )

      if (res.postTokens !== 0n || res.contextWindowTokens !== 0n) {
        const nextRec: typeof st.record = {
          ...st.record,
          ...(res.postTokens !== 0n ? { contextUsedTokens: Number(res.postTokens) } : {}),
          ...(res.contextWindowTokens !== 0n
            ? { contextWindowTokens: Number(res.contextWindowTokens) }
            : {}),
        }
        st.record = nextRec
        this.dirStore.upsertDirRecord(nextRec)
      }
      await this.roundStore.loadConversationInitial(id, true)
      // false: the stop button stopped it before anything was compacted.
      return res.compacted
    } catch (err) {
      this.env.notifyError(formatRpcError(err))
      throw err
    } finally {
      st.running = false
      st.runStartedAt = undefined
      this.env.invalidateConv(st)
    }
  }
}
