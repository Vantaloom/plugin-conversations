import { create } from "@bufbuild/protobuf"
import {
  GetRoundPreviewRequestSchema,
  GetTimelineIndexRequestSchema,
  type TimelineRoundTick,
} from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

import type { ConversationTimelineTick } from "../../modules/conversation-data/api"
import {
  type ConversationServiceEnv,
  formatRpcError,
  type LiveConvState,
  mapAttachment,
  nodeHeaders,
} from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"

const TIMELINE_RETRY_COOLDOWN_MS = 5000

export class TimelineLoader {
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly roundStore: RoundWindowStore

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    roundStore: RoundWindowStore
  ) {
    this.env = env
    this.convStates = convStates
    this.roundStore = roundStore
  }

  timeline(id: string): ReadonlyArray<ConversationTimelineTick> | null {
    if (!this.env.isLiveV3() || this.roundStore.isRecentlyDeleted(id)) return null
    const st = this.roundStore.ensureState(id)
    if (
      !st.timelineLoaded &&
      !st.timelineLoading &&
      !st.timelineCutPending &&
      st.status === "ready" &&
      st.totalRounds >= 2 &&
      (!st.timelineFailedAt || Date.now() - st.timelineFailedAt >= TIMELINE_RETRY_COOLDOWN_MS)
    ) {
      void this.loadTimeline(id)
    }
    return st.timelineTicks
  }

  async loadTimeline(id: string): Promise<void> {
    if (this.roundStore.isRecentlyDeleted(id)) return
    const st = this.convStates.get(id)
    if (!st || st.timelineLoading || st.timelineCutPending) return
    st.timelineLoading = true
    const gen = st.timelineGen ?? 0
    try {
      const res = await this.env.rpc().getTimelineIndex(
        create(GetTimelineIndexRequestSchema, { conversationId: id }),
        { headers: nodeHeaders(st.record.machine) }
      )
      // 加载途中会话被截断过：这份索引是截断前的，丢掉（截断做完会重新加载）。
      if ((st.timelineGen ?? 0) !== gen) return
      const loadedMap = new Map<string, AgentConversationFlowEvent>()
      for (const s of st.roundSlices) {
        if (s.events[0]) loadedMap.set(s.roundId, s.events[0])
      }
      st.timelineTicks = res.rounds.map((tick: TimelineRoundTick) => {
        const hit = loadedMap.get(tick.roundId)
        return {
          id: tick.roundId,
          startedAt: Number(tick.startedAtUnixMs),
          volume: Number(tick.volume),
          previewText: hit ? hit.title.slice(0, 600) : undefined,
          attachments: hit?.attachments,
        }
      })
      st.timelineLoaded = true
      st.timelineFailedAt = undefined
      this.env.invalidateConv(st)
    } catch (err) {
      if (this.roundStore.isRecentlyDeleted(id) || !this.convStates.has(id)) return
      // Do NOT lock timelineLoaded = true or poison timelineTicks with empty array!
      st.timelineLoaded = false
      st.timelineFailedAt = Date.now()
      this.env.notifyError(formatRpcError(err))
    } finally {
      st.timelineLoading = false
    }
  }

  requestRoundPreview(id: string, roundId: string): void {
    if (!this.env.isLiveV3()) return
    const st = this.convStates.get(id)
    if (!st || !st.timelineTicks || st.previewInFlight.has(roundId)) return
    const existing = st.timelineTicks.find((t) => t.id === roundId)
    if (!existing || existing.previewText !== undefined) return

    st.previewInFlight.add(roundId)
    void this.env
      .rpc()
      .getRoundPreview(
        create(GetRoundPreviewRequestSchema, { conversationId: id, roundId }),
        { headers: nodeHeaders(st.record.machine) }
      )
      .then((res) => {
        if (!st.timelineTicks) return
        st.timelineTicks = st.timelineTicks.map((t) =>
          t.id === roundId
            ? {
                ...t,
                previewText: res.previewText,
                attachments: res.attachments.length > 0 ? res.attachments.map(mapAttachment) : undefined,
              }
            : t
        )
        this.env.invalidateConv(st)
      })
      .catch((err) => {
        if (this.roundStore.isRecentlyDeleted(id) || !this.convStates.has(id)) return
        // Leave previewText undefined so subsequent hover retries cleanly without poisoning
        this.env.notifyError(formatRpcError(err))
      })
      .finally(() => {
        st.previewInFlight.delete(roundId)
      })
  }
}
