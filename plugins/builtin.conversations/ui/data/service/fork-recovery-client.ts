import { create } from "@bufbuild/protobuf"
import {
  ForkConversationRequestSchema,
  RecoverConversationRequestSchema,
  RollbackContextRequestSchema,
  ManageRollbackRequestSchema,
  TruncateAfterRoundRequestSchema,
} from "@vantaloom/contracts"

import type {
  ConversationRecord,
  ConversationRecoveryAction,
  ForkConversationOptions,
} from "../../modules/conversation-data/api"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  type LiveConvState,
  makeCmdMeta,
  msgText,
  nodeHeaders,
} from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"

export class ForkRecoveryClient {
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

  async truncateAfterRound(id: string, roundId: string, inclusive = false): Promise<void> {
    await this.cutAfterRound(id, roundId, inclusive, async (nodeId, resolvedRoundId) => {
      const res = await this.env.rpc().truncateAfterRound(
        create(TruncateAfterRoundRequestSchema, {
          meta: makeCmdMeta(nodeId),
          conversationId: id,
          roundId: resolvedRoundId,
          inclusive,
        }),
        { headers: nodeHeaders(nodeId) }
      )
      if (res.conversation) {
        this.dirStore.upsertDirRecord(this.dirStore.mapItem(res.conversation, nodeId))
      }
    })
  }

  /**
   * 回退上下文：会话截到这一轮，并让智能体丢掉记着后面几轮的那个进程（acp-host RollbackContext），下一轮按截断后的
   * 历史重建上下文。智能体在干活时后端拒绝。
   */
  async rollback(id: string, input: import("../../modules/conversation-data/api").RollbackInput) {
    const rec = await this.roundStore.ensureRecordLoaded(id)
    const nodeId = rec.machine || "local"
    const st = this.convStates.get(id)
    const { signal, ...request } = input
    const target = st?.roundSlices.find((slice) =>
      slice.roundId === input.roundId || slice.events.some((event) => event.id === input.roundId))
    const { result: response } = await this.env.acpRpc().manageRollback(create(ManageRollbackRequestSchema, { request: {
      ...request, meta: makeCmdMeta(nodeId), conversationId: id,
      roundId: target?.roundId || input.roundId || "", inclusive: true,
    } }), { headers: nodeHeaders(nodeId), signal })
    if (!response) throw new Error("No rollback result")
    if (["smart", "context", "undo", "recover"].includes(input.action)) {
      if (st) {
        st.timelineGen = (st.timelineGen ?? 0) + 1
        st.timelineLoaded = false
        st.timelineTicks = null
        st.liveTailEvents = []
        this.env.invalidateConv(st)
      }
      await this.roundStore.loadConversationInitial(id, true)
      this.env.emitAll()
    }
    return response
  }

  async rollbackContext(id: string, roundId: string, inclusive = true): Promise<void> {
    await this.cutAfterRound(id, roundId, inclusive, async (nodeId, resolvedRoundId) => {
      await this.env.acpRpc().rollbackContext(
        create(RollbackContextRequestSchema, {
          meta: makeCmdMeta(nodeId),
          conversationId: id,
          roundId: resolvedRoundId,
          inclusive,
        }),
        { headers: nodeHeaders(nodeId) }
      )
    })
  }

  /** 先在本地把这一轮之后的切掉（乐观），再让后端做；后端失败就恢复原样并抛错。 */
  private async cutAfterRound(
    id: string,
    roundId: string,
    inclusive: boolean,
    remote: (nodeId: string, resolvedRoundId: string) => Promise<void>
  ): Promise<void> {
    if (!this.env.isLiveV3()) {
      throw new Error(msgText("error.disconnected"))
    }
    const rec = await this.roundStore.ensureRecordLoaded(id)
    const nodeId = rec.machine || "local"
    const st = this.convStates.get(id)
    const prevSlices = st ? [...st.roundSlices] : null
    const prevLiveTail = st ? [...st.liveTailEvents] : null
    const prevTimelineLoaded = st?.timelineLoaded ?? false
    const prevTimelineTicks = st?.timelineTicks ?? null

    let resolvedRoundId = roundId
    if (st) {
      const idx = st.roundSlices.findIndex(
        (s) => s.roundId === roundId || s.events.some((e) => e.id === roundId)
      )
      if (idx >= 0) {
        resolvedRoundId = st.roundSlices[idx]!.roundId
        st.roundSlices = st.roundSlices.slice(0, inclusive ? idx : idx + 1)
        st.liveTailEvents = []
        this.env.invalidateConv(st)
      }
      // 时间轴：截掉的轮次立刻从轴上去掉（没有索引时按已加载的轮画），后端截完之前不加载索引、在途的加载作废——
      // 否则会拿到截断前的索引，被截的轮留在轴上、成了空白，悬停报「找不到这一轮」（12-17 用户报）。
      st.timelineGen = (st.timelineGen ?? 0) + 1
      st.timelineCutPending = true
      st.timelineTicks = cutTimelineTicks(st.timelineTicks, resolvedRoundId, inclusive)
      st.timelineLoaded = false
      this.env.invalidateConv(st)
    }

    try {
      await remote(nodeId, resolvedRoundId)
      await this.roundStore.loadConversationInitial(id, true)
      if (st) {
        st.timelineCutPending = false
        st.timelineLoaded = false
        this.env.invalidateConv(st)
      }
    } catch (err) {
      if (st && prevSlices && prevLiveTail) {
        st.roundSlices = prevSlices
        st.liveTailEvents = prevLiveTail
        st.timelineTicks = prevTimelineTicks
        st.timelineLoaded = prevTimelineLoaded
        st.timelineCutPending = false
        this.env.invalidateConv(st)
      }
      throw err
    }
  }

  async forkConversation(
    id: string,
    upToRoundId?: string,
    newTitle?: string,
    options?: ForkConversationOptions
  ): Promise<ConversationRecord | null> {
    if (!this.env.isLiveV3()) {
      throw new Error(msgText("error.disconnected"))
    }
    const sourceRec = await this.roundStore.ensureRecordLoaded(id)
    const nodeId = sourceRec.machine || "local"
    const res = await this.env.rpc().forkConversation(
      create(ForkConversationRequestSchema, {
        meta: makeCmdMeta(nodeId),
        sourceConversationId: id,
        upToRoundId: upToRoundId ?? "",
        newTitle: newTitle ?? "",
        targetRuntime: options?.targetRuntime ?? "",
        targetRuntimeName: options?.targetRuntimeName ?? "",
        targetTrackMode: options?.targetTrackMode ?? "",
        targetConnectionPoolKey: options?.targetConnectionPoolKey ?? "",
        retainContext: options?.retainContext,
        ...(typeof options?.keepLastNRounds === "number" ? { keepLastNRounds: options.keepLastNRounds } : {}),
        handoffDepth: options?.handoffDepth ?? "",
        retainAllowedModels: options?.retainAllowedModels,
        targetModelId: options?.targetModelId ?? "",
        targetAllowedModelIds: options?.targetAllowedModelIds ? [...options.targetAllowedModelIds] : [],
        asyncExecution: Boolean(options?.asyncExecution),
        targetLaunchConfigJson: options?.targetLaunchConfigJson ?? "",
      }),
      { headers: nodeHeaders(nodeId) }
    )
    if (!res.conversation) {
      throw new Error(msgText("error.forkEmptyResponse"))
    }
    const rec = this.dirStore.mapItem(res.conversation, nodeId)
    this.dirStore.upsertDirRecord(rec)
    this.env.emitAll()
    return rec
  }

  async recoverConversation(id: string, action: ConversationRecoveryAction): Promise<void> {
    if (!this.env.isLiveV3()) {
      throw new Error(msgText("error.disconnected"))
    }
    const knownMachine = this.dirStore.getById(id)?.machine ?? this.convStates.get(id)?.record.machine
    const nodeId = knownMachine || "local"
    const res = await this.env.rpc().recoverConversation(
      create(RecoverConversationRequestSchema, {
        meta: makeCmdMeta(nodeId),
        conversationId: id,
        action,
      }),
      { headers: nodeHeaders(nodeId) }
    )
    if (res.deleted || action === "force_delete") {
      this.dirStore.removeDirRecord(id)
      this.convStates.delete(id)
      this.env.emitAll()
      return
    }
    if (res.conversation) {
      const rec = this.dirStore.mapItem(res.conversation, nodeId)
      this.dirStore.upsertDirRecord(rec)
      if (!rec.forkStatus) {
        await this.roundStore.loadConversationInitial(id, true)
      }
      this.env.emitAll()
    }
  }
}

/** 时间轴的刻度截到这一轮（inclusive：这一轮也去掉）；找不到这一轮就清空，等重新加载。 */
export function cutTimelineTicks<T extends { id: string }>(
  ticks: readonly T[] | null,
  roundId: string,
  inclusive: boolean
): T[] | null {
  if (!ticks) return null
  const i = ticks.findIndex((t) => t.id === roundId)
  if (i < 0) return null
  return ticks.slice(0, inclusive ? i : i + 1)
}
