import { create } from "@bufbuild/protobuf"
import {
  AgentProcessService,
  GetArtifactRequestSchema,
  ReadAgentProcessOutputRequestSchema,
  ListArtifactsRequestSchema,
  NodeTargetSchema,
  PageRequestSchema,
  ReadConversationBlobRequestSchema,
  type ConversationArtifactItem,
} from "@vantaloom/contracts"

import type { ShellOutputReader } from "../../modules/conversation-flow/api"

import type { ArtifactContentState, ConversationArtifact } from "../../modules/conversation-data/api"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  formatRpcError,
  type LiveConvState,
  mapArtifact,
  msgText,
  nodeHeaders,
  LIVE_OUTPUT_SUFFIX,
} from "./proto-mappers"

const EMPTY_ARTIFACTS: readonly ConversationArtifact[] = Object.freeze([])
const ARTIFACT_RETRY_COOLDOWN_MS = 5000

interface CachedArtifactContent extends ArtifactContentState {
  failedAt?: number
  failedNodeId?: string
  /** 读的是哪一版（产物更新时间）：新版本来了就重读。 */
  updatedAt: number
}

export class ArtifactBlobClient {
  private allArtifacts: ReadonlyArray<ConversationArtifact> = EMPTY_ARTIFACTS
  /** 按会话筛出来的列表：同一份数据每次给同一个数组（useSyncExternalStore 要求）。allArtifacts 一变就清空。 */
  private byConversation = new Map<string, ReadonlyArray<ConversationArtifact>>()
  private bootstrappedNodes = new Set<string>()
  private inFlightNodes = new Set<string>()
  private failedAtByNode = new Map<string, number>()
  /** 单独拉过全部产物的会话（各会话最近的那一批只有 200 条，老会话的产物要按会话补拉）。 */
  private fetchedConversations = new Set<string>()
  private inFlightConversations = new Set<string>()
  private failedAtByConversation = new Map<string, number>()
  private contentCache = new Map<string, CachedArtifactContent>()
  private connectionEpoch = 0
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly dirStore?: DirectoryStore

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    dirStore?: DirectoryStore
  ) {
    this.env = env
    this.convStates = convStates
    this.dirStore = dirStore
  }

  private resolveConversationNodeId(conversationId?: string): string {
    if (!conversationId) return "local"
    const machine =
      this.convStates.get(conversationId)?.record.machine ??
      this.dirStore?.getById(conversationId)?.machine
    return machine?.trim() || "local"
  }

  /** 上一版按会话筛出来的列表：重新筛出来一样（同样的对象、同样的顺序）就还给它，别的会话的产物变了不打扰这个会话。 */
  private staleByConversation = new Map<string, ReadonlyArray<ConversationArtifact>>()

  private setAll(next: ReadonlyArray<ConversationArtifact>): void {
    this.allArtifacts = Object.freeze([...next])
    for (const [id, list] of this.byConversation) this.staleByConversation.set(id, list)
    this.byConversation.clear()
  }

  resetOnDisconnect(): void {
    // 断线/切账号后，旧连接的响应不能再填充新连接的列表或内容。
    this.connectionEpoch++
    for (const id of this.contentCache.keys()) this.dropContent(id)
    this.allArtifacts = EMPTY_ARTIFACTS
    this.byConversation.clear()
    this.staleByConversation.clear()
    this.inFlightConversations.clear()
    this.bootstrappedNodes.clear()
    this.inFlightNodes.clear()
    this.failedAtByNode.clear()
    this.fetchedConversations.clear()
    this.failedAtByConversation.clear()
  }

  upsertArtifactFromWatch(item: ConversationArtifactItem): void {
    const mapped = mapArtifact(item)
    this.setAll([mapped, ...this.allArtifacts.filter((a) => a.id !== mapped.id)])
    this.dropContent(mapped.id)
    this.env.emitAll()
  }

  removeArtifactFromWatch(artifactId: string): void {
    if (!this.allArtifacts.some((a) => a.id === artifactId)) return
    this.setAll(this.allArtifacts.filter((a) => a.id !== artifactId))
    this.dropContent(artifactId)
    this.env.emitAll()
  }

  private dropContent(artifactId: string): void {
    const hit = this.contentCache.get(artifactId)
    if (hit?.url?.startsWith("blob:")) URL.revokeObjectURL(hit.url)
    this.contentCache.delete(artifactId)
  }

  private async fetchArtifacts(nodeId: string, conversationId: string): Promise<ConversationArtifact[]> {
    const res = await this.env.rpc().listArtifacts(
      create(ListArtifactsRequestSchema, {
        target: create(NodeTargetSchema, { nodeId }),
        conversationId,
        page: create(PageRequestSchema, { limit: conversationId ? 500 : 200 }),
      }),
      { headers: nodeHeaders(nodeId) }
    )
    return res.items.map(mapArtifact)
  }

  async refreshArtifacts(nodeId = "local"): Promise<void> {
    const cleanNode = nodeId.trim() || "local"
    if (!this.env.isLiveV3() || this.inFlightNodes.has(cleanNode)) return
    this.inFlightNodes.add(cleanNode)
    const epoch = this.connectionEpoch
    try {
      const fetched = await this.fetchArtifacts(cleanNode, "")
      if (epoch !== this.connectionEpoch) return
      const fetchedIds = new Set(fetched.map((a) => a.id))
      // 这台机器上这一批没带回来的：单独拉过的会话的留着（批次只有最近 200 条），其余的当已删掉。
      const preserved = this.allArtifacts.filter(
        (a) =>
          !fetchedIds.has(a.id) &&
          (this.resolveConversationNodeId(a.conversationId) !== cleanNode || this.fetchedConversations.has(a.conversationId))
      )
      this.setAll([...fetched, ...preserved])
      // Only mark bootstrapped AFTER RPC succeeds so transient errors never permanently lock empty state!
      this.bootstrappedNodes.add(cleanNode)
      this.failedAtByNode.delete(cleanNode)
      // 只重连对端时本机连接没有重置。列表请求成功即唤醒该节点上读取失败的标签。
      for (const [id, content] of this.contentCache) {
        if (content.failedNodeId === cleanNode) this.dropContent(id)
      }
      for (const id of this.failedAtByConversation.keys()) {
        if (this.resolveConversationNodeId(id) === cleanNode) this.failedAtByConversation.delete(id)
      }
      this.env.emitAll()
    } catch (err) {
      if (epoch !== this.connectionEpoch) return
      this.bootstrappedNodes.delete(cleanNode)
      this.failedAtByNode.set(cleanNode, Date.now())
      this.env.notifyError(formatRpcError(err))
    } finally {
      if (epoch === this.connectionEpoch) this.inFlightNodes.delete(cleanNode)
    }
  }

  /** 一个会话的全部产物（会话打开、产物删掉时）。 */
  async refreshConversationArtifacts(conversationId: string): Promise<void> {
    if (!this.env.isLiveV3() || !conversationId || this.inFlightConversations.has(conversationId)) return
    this.inFlightConversations.add(conversationId)
    const epoch = this.connectionEpoch
    try {
      const fetched = await this.fetchArtifacts(this.resolveConversationNodeId(conversationId), conversationId)
      if (epoch !== this.connectionEpoch) return
      this.setAll([...fetched, ...this.allArtifacts.filter((a) => a.conversationId !== conversationId)])
      this.fetchedConversations.add(conversationId)
      this.failedAtByConversation.delete(conversationId)
      this.env.emitAll()
    } catch (err) {
      if (epoch !== this.connectionEpoch) return
      this.failedAtByConversation.set(conversationId, Date.now())
      this.env.notifyError(formatRpcError(err))
    } finally {
      if (epoch === this.connectionEpoch) this.inFlightConversations.delete(conversationId)
    }
  }

  refreshActiveNodes(): void {
    const nodes = new Set<string>(["local", ...this.bootstrappedNodes])
    for (const nodeId of nodes) {
      void this.refreshArtifacts(nodeId)
    }
  }

  artifacts(conversationId?: string): ReadonlyArray<ConversationArtifact> {
    if (!this.env.isLiveV3()) {
      return EMPTY_ARTIFACTS
    }
    if (!conversationId) {
      const lastFailed = this.failedAtByNode.get("local") ?? 0
      if (
        !this.bootstrappedNodes.has("local") &&
        !this.inFlightNodes.has("local") &&
        (lastFailed === 0 || Date.now() - lastFailed >= ARTIFACT_RETRY_COOLDOWN_MS)
      ) {
        void this.refreshArtifacts("local")
      }
      return this.allArtifacts
    }
    const lastFailed = this.failedAtByConversation.get(conversationId) ?? 0
    if (
      !this.fetchedConversations.has(conversationId) &&
      !this.inFlightConversations.has(conversationId) &&
      (lastFailed === 0 || Date.now() - lastFailed >= ARTIFACT_RETRY_COOLDOWN_MS)
    ) {
      void this.refreshConversationArtifacts(conversationId)
    }
    let list = this.byConversation.get(conversationId)
    if (!list) {
      const own = this.allArtifacts.filter((a) => a.conversationId === conversationId)
      own.sort((a, b) => b.updatedAt - a.updatedAt || (a.id < b.id ? 1 : -1))
      const stale = this.staleByConversation.get(conversationId)
      this.staleByConversation.delete(conversationId)
      list =
        stale && stale.length === own.length && stale.every((a, i) => a === own[i])
          ? stale
          : own.length
            ? Object.freeze(own)
            : EMPTY_ARTIFACTS
      this.byConversation.set(conversationId, list)
    }
    return list
  }

  /** 这个会话的产物拉回来过了（拉之前列表是空的，不等于没有产物）。 */
  artifactsReady(conversationId: string): boolean {
    return this.fetchedConversations.has(conversationId)
  }

  artifactContent(artifactId: string, conversationId?: string): ArtifactContentState {
    if (!this.env.isLiveV3()) {
      return { loading: false, error: msgText("error.disconnected") }
    }
    const known = this.allArtifacts.find((a) => a.id === artifactId)
    const updatedAt = known?.updatedAt ?? 0
    const hit = this.contentCache.get(artifactId)
    if (hit && hit.updatedAt === updatedAt) {
      if (!hit.failedAt || Date.now() - hit.failedAt < ARTIFACT_RETRY_COOLDOWN_MS) {
        return hit
      }
    }
    if (hit) this.dropContent(artifactId)
    const effectiveConvId = conversationId || known?.conversationId || ""
    const nodeId = this.resolveConversationNodeId(effectiveConvId)
    const pending: CachedArtifactContent = { loading: true, updatedAt }
    this.contentCache.set(artifactId, pending)
    void this.env
      .rpc()
      .getArtifact(
        create(GetArtifactRequestSchema, {
          target: create(NodeTargetSchema, { nodeId }),
          conversationId: effectiveConvId,
          artifactId,
          includeContent: true,
        }),
        { headers: nodeHeaders(nodeId) }
      )
      .then((res) => {
        if (this.contentCache.get(artifactId) !== pending) return
        let next: CachedArtifactContent
        if (res.text) {
          next = { loading: false, text: res.text, updatedAt }
        } else if (res.data.length > 0) {
          const type = res.artifact?.mimeType || "application/octet-stream"
          next = { loading: false, url: URL.createObjectURL(new Blob([res.data as BlobPart], { type })), updatedAt }
        } else {
          next = { loading: false, error: msgText("error.artifactEmpty"), failedAt: Date.now(), updatedAt }
        }
        this.contentCache.set(artifactId, next)
        this.env.emitAll()
      })
      .catch((err) => {
        if (this.contentCache.get(artifactId) !== pending) return
        // NEVER cache { text: "" } on RPC error! Store explicit error + retry cooldown instead.
        const errMsg = formatRpcError(err)
        this.contentCache.set(artifactId, { loading: false, error: errMsg, failedAt: Date.now(), failedNodeId: nodeId, updatedAt })
        this.env.notifyError(errMsg)
        this.env.emitAll()
      })
    return pending
  }

  private resolveConversationOwningEvent(commandId: string): LiveConvState | undefined {
    for (const st of this.convStates.values()) {
      if (st.eventPool.has(commandId)) return st
      if (st.liveTailEvents.some((e) => e.id === commandId)) return st
      if (st.roundSlices.some((s) => s.events.some((e) => e.id === commandId))) return st
      for (const expanded of st.expandedRounds.values()) {
        if (expanded.some((e) => e.id === commandId)) return st
      }
    }
    return undefined
  }

  readonly readShellOutput: ShellOutputReader = async (commandId, options) => {
    if (!this.env.isLiveV3()) {
      throw new Error(msgText("error.disconnected"))
    }
    if (commandId.endsWith(LIVE_OUTPUT_SUFFIX)) {
      return this.readLiveProcessOutput(commandId.slice(0, -LIVE_OUTPUT_SUFFIX.length), options)
    }
    const ownerState = this.resolveConversationOwningEvent(commandId)
    if (!ownerState) {
      // NEVER query an unrelated homeConversationId; fail fast with explicit error!
      throw new Error(msgText("error.unresolvedShellConversation", { commandId }))
    }
    const res = await this.env.rpc().readConversationBlob(
      create(ReadConversationBlobRequestSchema, {
        conversationId: ownerState.record.id,
        eventId: commandId,
        beforeOffset: options.before !== undefined ? BigInt(options.before) : undefined,
        afterOffset: options.after !== undefined ? BigInt(options.after) : undefined,
        maxBytes: options.limit ?? 65536,
      }),
      {
        signal: options.signal,
        headers: nodeHeaders(ownerState.record.machine),
      }
    )
    return {
      output: res.text,
      startOffset: Number(res.startOffset),
      endOffset: Number(res.endOffset),
      totalBytes: Number(res.totalBytes),
      hasEarlier: res.hasEarlier,
      hasMore: res.hasMore,
      source: "log",
    }
  }

  /** 运行中命令的实时输出：按事件里的进程 id 从终端插件的 AgentProcessService 读（偏移是进程输出的字节数）。 */
  private async readLiveProcessOutput(eventId: string, options: Parameters<ShellOutputReader>[1]) {
    const ownerState = this.resolveConversationOwningEvent(eventId)
    if (!ownerState) {
      throw new Error(msgText("error.unresolvedShellConversation", { commandId: eventId }))
    }
    const event = ownerState.eventPool.get(eventId)?.obj ?? ownerState.liveTailEvents.find((e) => e.id === eventId)
    const shellId = event?.shellMeta?.shellId
    if (!shellId) {
      throw new Error(msgText("error.unresolvedShellConversation", { commandId: eventId }))
    }
    const from = options.after ?? 0
    const res = await this.env.ctx.backend.transport.client(AgentProcessService).readAgentProcessOutput(
      create(ReadAgentProcessOutputRequestSchema, {
        conversationId: ownerState.record.id,
        shellId,
        fromOffset: BigInt(from),
        maxBytes: options.limit ?? 65536,
      }),
      { signal: options.signal, headers: nodeHeaders(ownerState.record.machine) }
    )
    const end = Number(res.nextOffset)
    return {
      output: res.output,
      startOffset: from,
      endOffset: end,
      totalBytes: end,
      hasEarlier: from > 0,
      hasMore: false,
      truncated: res.truncated,
      source: "live",
    }
  }
}
