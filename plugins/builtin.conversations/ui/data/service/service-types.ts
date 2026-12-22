import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  CommandMetaSchema,
  ConversationsService as ConversationsRpcService,
  HarnessService,
  QosTier,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type {
  ConversationLoadPhase,
  ConversationRecord,
  ConversationSnapshot,
  ConversationTimelineTick,
  QueuedMessage,
} from "../../modules/conversation-data/api"
import type { ConversationDeleteGuard } from "../../modules/conversation-data/extension-points"
import { MESSAGES, NS } from "../i18n"

export const ROUND_WINDOW_LIMIT = 80
export const REMOTE_ROUND_WINDOW_LIMIT = 24
export const MAX_IN_MEMORY_ROUNDS = 240
export const TRACE_INITIAL_ROUNDS_LOCAL = 12
export const TRACE_INITIAL_ROUNDS_REMOTE = 6
export const TRACE_FETCH_CONCURRENCY = 3

/** 实时输出的 commandId 后缀：读的是运行中进程的输出，不是事件存档。 */
export const LIVE_OUTPUT_SUFFIX = "#live"

export interface RoundSliceEntry {
  roundId: string
  roundIndex: number
  events: AgentConversationFlowEvent[]
}

export interface LiveConvState {
  record: ConversationRecord
  recordLoaded: boolean
  status: ConversationLoadPhase
  errorMessage?: string
  running: boolean
  runStartedAt?: number
  queued: QueuedMessage[]
  queueRevision: bigint
  totalRounds: number
  prevCursor: string
  nextCursor: string
  hasEarlier: boolean
  hasMore: boolean
  loadingEarlier: boolean
  loadingLater: boolean
  /** Stable per-(eventId) memoized event objects so unchanged events preserve 100% object-reference identity. */
  eventPool: Map<string, { rev: bigint; obj: AgentConversationFlowEvent }>
  /** Expanded inner round events cached on demand (`GetRoundEvents`). */
  expandedRounds: Map<string, AgentConversationFlowEvent[]>
  loadingRoundIds: Set<string>
  /** Ordered loaded round slices in the active window. */
  roundSlices: RoundSliceEntry[]
  /** Extra streamed events appended in the active live turn before next ListRounds sync. */
  liveTailEvents: AgentConversationFlowEvent[]
  /** Timeline index from 64B `rounds.idx`. */
  timelineTicks: ConversationTimelineTick[] | null
  timelineLoaded: boolean
  timelineLoading: boolean
  timelineFailedAt?: number
  /** 截断次数：在途时间轴加载拿到结果时这个数变了就丢掉结果。 */
  timelineGen?: number
  /** 截断还在后端做：这期间不加载时间轴。 */
  timelineCutPending?: boolean
  previewInFlight: Set<string>
  snapshot: ConversationSnapshot | null
}

export interface ConversationServiceEnv {
  readonly ctx: Context
  isLiveV3(): boolean
  connectionLoadPhase(): ConversationLoadPhase
  rpc(): ReturnType<typeof clientOfConversations>
  acpRpc(): ReturnType<typeof clientOfAcp>
  harnessRpc(): ReturnType<typeof clientOfHarness>
  normalizeNodeId?(nodeId?: string): string
  onlineRemoteNodeIds?(): readonly string[]
  /** 这台机器真的不在了（解除了配对、来源停用），不是离线。 */
  machineGone?(nodeId: string): boolean
  emitAll(): void
  invalidateConv(st: LiveConvState): void
  notifyError(message: string): void
  notifyWarning(message: string): void
  /** 删会话前的关卡（extension-points CONVERSATION_DELETE_GUARDS）；不给 = 没有。 */
  deleteGuards?(): readonly ConversationDeleteGuard[]
}

function clientOfConversations(ctx: Context) {
  return ctx.backend.transport.client(ConversationsRpcService)
}

function clientOfAcp(ctx: Context) {
  return ctx.backend.transport.client(AcpHostService)
}

function clientOfHarness(ctx: Context) {
  return ctx.backend.transport.client(HarnessService)
}

export function envNormalizeNodeId(env: Pick<ConversationServiceEnv, "normalizeNodeId" | "ctx">, nodeId?: string): string {
  if (env.normalizeNodeId) return env.normalizeNodeId(nodeId)
  if (env.ctx?.backend?.normalizeNodeId) return env.ctx.backend.normalizeNodeId(nodeId)
  const clean = nodeId?.trim() || ""
  return clean || "local"
}

export function msgText(key: keyof typeof MESSAGES.zh, params?: Record<string, string | number>): string {
  const val = t(NS, key, params)
  if (val !== key) return val
  let raw: string = MESSAGES.zh[key]
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      raw = raw.replaceAll(`{${k}}`, String(v))
    }
  }
  return raw
}

const TRANSPORT_PREFIX =
  /^(?:\[[a-z_]+\]\s*|(?:canceled|unknown|invalid_argument|deadline_exceeded|not_found|already_exists|permission_denied|resource_exhausted|failed_precondition|aborted|out_of_range|unimplemented|internal|unavailable|data_loss|unauthenticated):\s+|acp rpc error -?\d+:\s*)/

export function formatRpcError(err: unknown): string {
  const raw = err instanceof Error && err.message ? err.message : String(err ?? "RPC failed")
  let text = raw.trim()
  for (let next = text.replace(TRANSPORT_PREFIX, ""); next !== text; next = text.replace(TRANSPORT_PREFIX, "")) {
    text = next.trim()
  }
  return text || raw.trim()
}

export function makeCmdMeta(nodeId = "local", qos = QosTier.P1_CONTROL) {
  const id =
    typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
      ? crypto.randomUUID()
      : `cv-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
  return create(CommandMetaSchema, {
    commandId: id,
    qos,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

export function nodeHeaders(nodeId?: string): Record<string, string> | undefined {
  return nodeId && nodeId !== "local" ? { "X-Vantaloom-Node-Id": nodeId } : undefined
}
