import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  ListAgentRuntimesRequestSchema,
  NodeTargetSchema,
} from "@vantaloom/contracts"
import { KERNEL_TOPICS, type Context, Service } from "@vantaloom/workbench-kernel"

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  AGENT_RUNTIMES_SERVICE,
  type AcpOfficialModel,
  type AcpRuntimeOverride,
  type AcpRuntimeQuotaSnapshot,
  type AcpTrackMode,
  type AgentRuntime,
  type AgentRuntimesService,
  buildConversationLaunchSnapshot,
  type RuntimeDownloadOptions,
  type RuntimeDownloadResolution,
  type RuntimeInstallCheck,
  type RuntimeInstallOptions,
  type RuntimeInstallResult,
  serializeConversationLaunchSnapshot,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
} from "../../modules/acp/extension-points"
import { NS } from "../i18n"
import {
  type FilteredRuntimeCacheEntry,
  filterRuntimesByEnabledAdapters,
  hasMatchingProbingKey,
  resolveRuntimePoolLock,
  resolveStoredConversationTrackMode,
} from "./runtime-adapter-filter"
import { EMPTY_RUNTIMES, mapRuntimeDescriptor } from "./runtime-descriptor-mapper"
import { bindRuntimeDownloadInstaller } from "./runtime-download-installer"
import { RuntimeOverridesClient } from "./runtime-overrides-client"
import {
  rpcCancelRuntimeInstall,
  rpcCheckRuntimeInstall,
  rpcInstallDownloadedRuntime,
  rpcProbeRuntimeModels,
  rpcQueryRuntimeQuota,
  rpcResolveRuntimeDownload,
  rpcSetNextTurnSettings,
  rpcStopRuntimeSessions,
} from "./runtime-rpc-actions"
import { createScopedAgentRuntimesView } from "./scoped-agent-runtimes"

export class LiveAgentRuntimesService extends Service implements AgentRuntimesService {
  static provide = AGENT_RUNTIMES_SERVICE

  readonly nodeId = "local"
  private readonly listeners = new Set<() => void>()
  private readonly byNode = new Map<string, readonly AgentRuntime[]>()
  private readonly filteredCache = new Map<string, FilteredRuntimeCacheEntry>()
  private readonly nodeErrors = new Map<string, string>()
  private readonly inflight = new Set<string>()
  private onlineNodes: ReadonlySet<string> = new Set()
  private readonly fetchSeq = new Map<string, number>()
  private readonly retryChoices = new Map<
    string,
    Pick<RuntimeInstallOptions, "whenIdle" | "stopSessions">
  >()
  private readonly probingSet = new Set<string>()
  private readonly convTrackModes = new Map<string, AcpTrackMode>()
  private readonly lastPushedTurnSettings = new Map<string, string>()
  private forkDialogSourceId: string | null = null
  private readonly overridesByNode = new Map<string, RuntimeOverridesClient>()
  private readonly scopedViews = new Map<string, AgentRuntimesService>()
  private syncedKey: string | null = null
  private accountEpoch = 0

  constructor(ctx: Context) {
    super(ctx, AGENT_RUNTIMES_SERVICE)

    const clearNodeState = (clearProbing: boolean) => {
      this.byNode.clear()
      this.filteredCache.clear()
      this.nodeErrors.clear()
      this.inflight.clear()
      if (clearProbing) this.probingSet.clear()
      this.lastPushedTurnSettings.clear()
      for (const oc of this.overridesByNode.values()) oc.reset()
    }

    const syncConn = () => {
      const conn = this.ctx.backend.getConnectionSnapshot()
      if (!conn.connected || conn.wireMode !== "connect-v1") {
        if (this.syncedKey !== null) {
          this.syncedKey = null
          clearNodeState(true)
          this.emit()
        }
        return
      }
      const key = `${conn.bootId ?? "v3"}:${conn.lastConnectedAtMs ?? 0}`
      if (this.syncedKey === key) return
      this.syncedKey = key
      clearNodeState(false)
      void this.ensureOverridesClient("local").fetchOverrides()
      void this.fetchNode("local")
    }

    const unsubConn = this.ctx.backend.subscribeConnection(syncConn)
    const unsubPluginTopic = this.ctx.backend.subscribeTopic(KERNEL_TOPICS.plugins, () => {
      if (!this.isConnectV1()) return
      void this.fetchNode("local", true)
    })
    const unsubLocalPlugins = this.ctx.plugins.subscribe(() => {
      this.filteredCache.delete("local")
      this.emit()
    })
    const unsubUiKinds = this.ctx.ui.subscribe(() => {
      this.filteredCache.clear()
      this.emit()
    })
    const unsubDownloadInstaller = bindRuntimeDownloadInstaller(
      ctx,
      this.installDownloaded,
      (taskId) => {
        const choice = this.retryChoices.get(taskId)
        this.retryChoices.delete(taskId)
        return choice
      }
    )
    const unsubMachines = this.ctx.machines.subscribe(() => this.syncMachines())
    syncConn()

    this.ctx.on?.("backend/account-switched", () => {
      this.accountEpoch++
      this.syncedKey = null
      clearNodeState(true)
      this.retryChoices.clear()
      this.convTrackModes.clear()
      this.overridesByNode.clear()
      this.scopedViews.clear()
      this.onlineNodes = new Set()
      this.forkDialogSourceId = null
      this.emit()
      syncConn()
    })

    this.ctx.effect(
      () => () => {
        unsubDownloadInstaller()
        unsubUiKinds()
        unsubLocalPlugins()
        unsubPluginTopic()
        unsubMachines()
        unsubConn()
        this.lastPushedTurnSettings.clear()
        this.scopedViews.clear()
        this.forkDialogSourceId = null
      },
      "acp.live-runtimes"
    )
  }

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId ?? "").trim() || "local"
  }

  private ensureOverridesClient(cleanNode: string): RuntimeOverridesClient {
    let client = this.overridesByNode.get(cleanNode)
    if (!client) {
      client = new RuntimeOverridesClient(this.ctx, () => this.emit(), cleanNode)
      this.overridesByNode.set(cleanNode, client)
    }
    return client
  }

  forNode = (nodeId: string): AgentRuntimesService => {
    const clean = this.normalizeNode(nodeId)
    if (clean === "local") return this
    let view = this.scopedViews.get(clean)
    if (!view) {
      view = createScopedAgentRuntimesView(this, clean)
      this.scopedViews.set(clean, view)
    }
    return view
  }

  private isConnectV1(): boolean {
    const conn = this.ctx.backend.getConnectionSnapshot()
    return conn.connected && conn.wireMode === "connect-v1"
  }

  private requireConnectV1(): void {
    if (!this.isConnectV1()) {
      throw new Error(t(NS, "error.disconnected"))
    }
  }

  private probingKey(
    runtimeId: string,
    nodeId = "local",
    trackMode: AcpTrackMode = "official"
  ): string {
    return `${this.normalizeNode(nodeId)}:${runtimeId.trim()}:${trackMode}`
  }

  private emit(): void {
    for (const fn of this.listeners) fn()
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  getLastPushedTurnSettings = (conversationId: string): string | undefined =>
    this.lastPushedTurnSettings.get(conversationId)

  setLastPushedTurnSettings = (conversationId: string, key: string | null): void => {
    if (!conversationId) return
    if (key === null) this.lastPushedTurnSettings.delete(conversationId)
    else this.lastPushedTurnSettings.set(conversationId, key)
  }

  getForkDialogSourceId = (): string | null => this.forkDialogSourceId

  openForkDialog = (conversationId: string): void => {
    const clean = conversationId.trim()
    if (!clean || this.forkDialogSourceId === clean) return
    this.forkDialogSourceId = clean
    this.emit()
  }

  closeForkDialog = (): void => {
    if (this.forkDialogSourceId === null) return
    this.forkDialogSourceId = null
    this.emit()
  }

  /** 机器回来了：上次的错误作废，重新取。机器不在了：它的一切都忘掉。离线的留着，会话还要显示智能体的名字。 */
  private syncMachines(): void {
    const online = new Set(this.ctx.machines.onlineRemoteNodeIds())
    let forgot = false
    for (const nodeId of new Set([...this.byNode.keys(), ...this.nodeErrors.keys(), ...this.inflight])) {
      if (!this.ctx.machines.gone(nodeId)) continue
      this.fetchSeq.set(nodeId, (this.fetchSeq.get(nodeId) ?? 0) + 1)
      this.byNode.delete(nodeId)
      this.filteredCache.delete(nodeId)
      this.nodeErrors.delete(nodeId)
      this.overridesByNode.delete(nodeId)
      forgot = true
    }
    for (const nodeId of online) {
      if (this.onlineNodes.has(nodeId)) continue
      if (this.nodeErrors.delete(nodeId) || this.byNode.has(nodeId)) void this.fetchNode(nodeId)
    }
    this.onlineNodes = online
    if (forgot) this.emit()
  }

  /** 失败已经记在 nodeErrors 里并写进日志。 */
  private fetchNode(nodeId: string, force = false): Promise<void> {
    return this.loadNode(nodeId, force).catch(() => undefined)
  }

  private async loadNode(nodeId: string, force: boolean): Promise<void> {
    if (!this.isConnectV1()) return
    const cleanNode = this.normalizeNode(nodeId)
    if (!force && this.inflight.has(cleanNode)) return
    this.inflight.add(cleanNode)
    const epoch = this.accountEpoch
    const seq = (this.fetchSeq.get(cleanNode) ?? 0) + 1
    this.fetchSeq.set(cleanNode, seq)
    try {
      const client = this.ctx.backend.forNode(cleanNode).transport.client(AcpHostService)
      const res = await client.listAgentRuntimes(
        create(ListAgentRuntimesRequestSchema, {
          target: create(NodeTargetSchema, { nodeId: cleanNode }),
          forceRefresh: force,
        })
      )
      if (this.accountEpoch !== epoch || this.fetchSeq.get(cleanNode) !== seq) return
      const agentKinds = this.ctx.ui.getContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
      const mapped = Object.freeze(res.runtimes.map((r) => mapRuntimeDescriptor(r, agentKinds)))
      this.byNode.set(cleanNode, mapped)
      this.filteredCache.delete(cleanNode)
      this.nodeErrors.delete(cleanNode)
      this.emit()
    } catch (err) {
      if (this.accountEpoch === epoch && this.fetchSeq.get(cleanNode) === seq) {
        this.nodeErrors.set(cleanNode, err instanceof Error ? err.message : String(err))
        console.error(`[acp] listAgentRuntimes(${cleanNode}) failed:`, err)
        this.emit()
      }
      throw err
    } finally {
      this.inflight.delete(cleanNode)
    }
  }

  list = (machine?: { id: string; os?: string }): readonly AgentRuntime[] => {
    if (!this.isConnectV1()) return EMPTY_RUNTIMES
    const cleanNode = this.normalizeNode(machine?.id)
    const hit = this.byNode.get(cleanNode)
    if (hit) {
      return filterRuntimesByEnabledAdapters(this.ctx, cleanNode, hit, this.filteredCache)
    }
    if (!this.inflight.has(cleanNode) && !this.nodeErrors.has(cleanNode)) {
      void this.fetchNode(cleanNode)
    }
    return EMPTY_RUNTIMES
  }

  lastError = (nodeId = "local"): string | null => {
    if (!this.isConnectV1()) return null
    return this.nodeErrors.get(this.normalizeNode(nodeId)) ?? null
  }

  overrides = (nodeId = "local"): readonly AcpRuntimeOverride[] => {
    const clean = this.normalizeNode(nodeId)
    const client = this.ensureOverridesClient(clean)
    if (!client.isLoaded() && !client.isLoading() && this.isConnectV1()) {
      void client.fetchOverrides()
    }
    return client.overrides()
  }

  refresh = async (nodeId = "local"): Promise<void> => {
    this.requireConnectV1()
    const clean = this.normalizeNode(nodeId)
    this.nodeErrors.delete(clean)
    await Promise.all([
      this.ensureOverridesClient(clean).fetchOverrides({ force: true, throwOnError: true }),
      this.loadNode(clean, true),
    ])
  }

  upsertOverride = async (patch: AcpRuntimeOverride, nodeId = "local"): Promise<void> => {
    const clean = this.normalizeNode(nodeId)
    await this.ensureOverridesClient(clean).upsertOverride(patch)
    await this.refresh(clean)
  }

  deleteOverride = async (runtimeId: string, nodeId = "local"): Promise<void> => {
    const clean = this.normalizeNode(nodeId)
    await this.ensureOverridesClient(clean).deleteOverride(runtimeId)
    this.dropRuntimeLocally(runtimeId, clean)
    await this.refresh(clean)
  }

  private dropRuntimeLocally(runtimeId: string, cleanNode: string): void {
    const id = runtimeId.trim()
    const list = this.byNode.get(cleanNode)
    if (list?.some((r) => r.id === id)) {
      this.byNode.set(cleanNode, Object.freeze(list.filter((r) => r.id !== id)))
      this.filteredCache.delete(cleanNode)
    }
    this.ensureOverridesClient(cleanNode).dropLocally(id)
    this.emit()
  }

  isProbingModels = (runtimeId: string, nodeId?: string, trackMode?: AcpTrackMode): boolean =>
    hasMatchingProbingKey(
      this.probingSet,
      runtimeId.trim(),
      nodeId !== undefined ? this.normalizeNode(nodeId) : undefined,
      trackMode
    )

  probeModels = async (
    runtimeId: string,
    nodeId = "local",
    trackMode: AcpTrackMode = "official"
  ): Promise<{ models: readonly AcpOfficialModel[]; warning?: string }> => {
    this.requireConnectV1()
    const rtId = runtimeId.trim()
    const cleanNode = this.normalizeNode(nodeId)
    if (!rtId) return { models: [] }
    const key = this.probingKey(rtId, cleanNode, trackMode)
    if (this.probingSet.has(key)) {
      const cur = this.byNode.get(cleanNode)?.find((r) => r.id === rtId)
      const list = trackMode === "direct" ? (cur?.directModels ?? []) : (cur?.officialModels ?? [])
      return { models: list }
    }
    this.probingSet.add(key)
    this.emit()
    try {
      const out = await rpcProbeRuntimeModels(this.ctx, cleanNode, rtId, trackMode)
      await this.refresh(cleanNode)
      return out
    } finally {
      this.probingSet.delete(key)
      this.emit()
    }
  }

  resolveDownload = async (runtimeId: string, options?: RuntimeDownloadOptions, nodeId = "local"): Promise<RuntimeDownloadResolution> => {
    this.requireConnectV1()
    return rpcResolveRuntimeDownload(this.ctx, this.normalizeNode(nodeId), runtimeId, options)
  }

  checkInstall = async (runtimeId: string, nodeId = "local"): Promise<RuntimeInstallCheck> => {
    this.requireConnectV1()
    return rpcCheckRuntimeInstall(this.ctx, this.normalizeNode(nodeId), runtimeId)
  }

  stopRuntimeSessions = async (runtimeId: string, nodeId = "local"): Promise<number> => {
    this.requireConnectV1()
    return rpcStopRuntimeSessions(this.ctx, this.normalizeNode(nodeId), runtimeId)
  }

  setInstallRetryChoice = (taskId: string, choice: Pick<RuntimeInstallOptions, "whenIdle" | "stopSessions">): void => {
    this.retryChoices.set(taskId, choice)
  }

  cancelPendingInstall = async (runtimeId: string, nodeId = "local"): Promise<void> => {
    this.requireConnectV1()
    return rpcCancelRuntimeInstall(this.ctx, this.normalizeNode(nodeId), runtimeId)
  }

  installDownloaded = async (
    runtimeId: string,
    downloadedFilePath: string,
    archiveFormat?: string,
    binarySubpath?: string,
    nodeId = "local",
    options?: RuntimeInstallOptions
  ): Promise<RuntimeInstallResult> => {
    this.requireConnectV1()
    const cleanNode = this.normalizeNode(nodeId)
    return rpcInstallDownloadedRuntime(
      this.ctx,
      cleanNode,
      runtimeId,
      downloadedFilePath,
      archiveFormat,
      binarySubpath,
      options,
      () => this.refresh(cleanNode),
      () => this.emit()
    )
  }

  getDirectApiKey = async (runtimeId: string, nodeId = "local"): Promise<string> =>
    this.ensureOverridesClient(this.normalizeNode(nodeId)).getDirectApiKey(runtimeId)

  setNextTurnSettings = async (
    conversationId: string,
    settings: { modelId: string; modeId: string; effort: string },
    nodeId = "local"
  ): Promise<void> => {
    this.requireConnectV1()
    return rpcSetNextTurnSettings(this.ctx, this.normalizeNode(nodeId), conversationId, settings)
  }

  queryQuota = async (
    runtimeId: string,
    options?: {
      conversationId?: string
      launchConfigJson?: string
      forceRefresh?: boolean
      nodeId?: string
    }
  ): Promise<AcpRuntimeQuotaSnapshot> => {
    this.requireConnectV1()
    return rpcQueryRuntimeQuota(this.ctx, this.normalizeNode(options?.nodeId), runtimeId, options)
  }

  resolveInitialPoolLock = (
    runtimeId: string,
    nodeId = "local"
  ): { trackMode: AcpTrackMode; connectionPoolKey: string } => {
    const rtId = runtimeId.trim()
    const cleanNode = this.normalizeNode(nodeId)
    const nodeList = this.byNode.get(cleanNode) ?? this.byNode.get("local")
    if (
      !this.byNode.has(cleanNode) &&
      this.isConnectV1() &&
      !this.inflight.has(cleanNode) &&
      !this.nodeErrors.has(cleanNode)
    ) {
      void this.fetchNode(cleanNode)
    }
    return resolveRuntimePoolLock({
      ctx: this.ctx,
      rtId,
      nodeList,
      overrides: this.overrides(cleanNode),
    })
  }

  captureLaunchSnapshotJson = (
    runtimeId: string,
    nodeId = "local",
    trackOverride?: AcpTrackMode
  ): string => {
    const cleanNode = this.normalizeNode(nodeId)
    const snap = buildConversationLaunchSnapshot(this.ctx, runtimeId, cleanNode, trackOverride)
    return serializeConversationLaunchSnapshot(snap)
  }

  getConversationTrackMode = (conversationId: string, runtimeId: string): AcpTrackMode =>
    resolveStoredConversationTrackMode({
      ctx: this.ctx,
      conversationId,
      runtimeId,
      convTrackModes: this.convTrackModes,
      normalizeNode: (n) => this.normalizeNode(n),
      resolveInitialPoolLock: this.resolveInitialPoolLock,
    })

  setConversationTrackMode = (conversationId: string, mode: AcpTrackMode): void => {
    if (!conversationId || this.convTrackModes.get(conversationId) === mode) return
    this.convTrackModes.set(conversationId, mode)
    this.emit()
  }
}
