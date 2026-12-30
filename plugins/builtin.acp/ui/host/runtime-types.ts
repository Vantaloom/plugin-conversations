export type AcpTrackMode = "official" | "direct" | "custom"

export interface AcpOfficialModel {
  id: string
  label: string
  description?: string
  isDefault?: boolean
  supportedEfforts?: readonly string[]
  defaultEffort?: string
  effortsReported?: boolean
}

export interface AcpQuotaWindow {
  key: string
  label: string
  usedPercent: number
  resetsAtUnixMs?: number
  windowDurationMins?: number
  status?: string
}

export interface AcpRuntimeQuotaSnapshot {
  runtimeId: string
  subscriptionType?: string
  windows: readonly AcpQuotaWindow[]
  fetchedAtUnixMs: number
  errorMessage?: string
}

export interface RuntimeDownloadResolution {
  available: boolean
  downloadUrl: string
  suggestedFilename: string
  expectedSha256?: string
  version?: string
  archiveFormat: string
  binarySubpath: string
  notes?: string
  source?: string
  channel?: string
  installedVersion?: string
  updateAvailable: boolean
  downloadDir?: string
  proxyId?: string
}

export interface RuntimeDownloadOptions {
  proxyId?: string
  source?: string
  channel?: string
  version?: string
  mirrorPrefix?: string
  forceRefresh?: boolean
}

export interface AgentInstallSourceInfo {
  id: string
  channels: readonly string[]
  defaultChannel?: string
  needsMirrorPrefix: boolean
  supportsVersionPin: boolean
}

export interface RuntimeInstallBlocker {
  kind:
    | "installing"
    | "sessions"
    | "file_in_use"
    | "disk_space"
    | "permission"
    | "leftovers"
    | string
  detail: string
  count: number
  paths: readonly string[]
  blocking: boolean
}

export interface RuntimeInstallCheck {
  ready: boolean
  blockers: readonly RuntimeInstallBlocker[]
  installDir: string
  pendingInstall: boolean
  lastInstallError?: string
  resolvedPath?: string
  installedVersion?: string
  versionError?: string
  managed: boolean
}

export interface RuntimeInstallResult {
  executablePath?: string
  version?: string
  deferred: boolean
}

export interface RuntimeInstallOptions {
  whenIdle?: boolean
  stopSessions?: boolean
  version?: string
  source?: string
}

export interface AgentRuntime {
  id: string
  name: string
  kind: "builtin" | "acp"
  installed: boolean
  adapterPluginId?: string
  governanceTier?: "L1" | "L2" | "L3"
  isCustomClient?: boolean
  resolvedExecutable?: string
  supportsOfficialSubscription?: boolean
  officialSubscriptionDetected?: boolean
  officialAuthHint?: string
  supportsDirectEndpoint?: boolean
  supportsGatewayOverride?: boolean
  nativeToolsLocked?: boolean
  hasNativeGoal?: boolean
  supportsSessionImport?: boolean
  defaultTrackMode?: AcpTrackMode
  activeLaunchAlias?: string
  aliasResolved?: boolean
  proxyId?: string
  officialModels?: readonly AcpOfficialModel[]
  enabledOfficialModels?: readonly string[]
  officialModelsFilterInitialized?: boolean
  composerVisibleOfficialModels?: readonly string[]
  composerOfficialFilterInitialized?: boolean
  directBaseUrl?: string
  directNormalizedUrl?: string
  directHasApiKey?: boolean
  directApiKeyMasked?: string
  directModels?: readonly AcpOfficialModel[]
  enabledDirectModels?: readonly string[]
  directModelsFilterInitialized?: boolean
  composerVisibleDirectModels?: readonly string[]
  composerDirectFilterInitialized?: boolean
  preserveNativeToolsInGateway?: boolean
  contextSyncDisabled?: boolean
  baseRuntimeId?: string
  isDerivedProfile?: boolean
  iconKey?: string
  customIconUrl?: string
  downloadable?: boolean
  installHint?: string
  installedVersion?: string
  minVersion?: string
  maxTestedVersion?: string
  installSources?: readonly AgentInstallSourceInfo[]
  binaryOrigin?: string
}

export interface AcpRuntimeOverride {
  runtimeId: string
  displayName?: string
  disabled?: boolean
  executablePath?: string
  launchAlias?: string
  defaultTrackMode?: AcpTrackMode
  allowUnsafeCustomConnection?: boolean
  proxyId?: string
  enabledOfficialModels?: readonly string[]
  officialModelsFilterInitialized?: boolean
  composerVisibleOfficialModels?: readonly string[]
  composerOfficialFilterInitialized?: boolean
  directBaseUrl?: string
  directApiKey?: string
  clearDirectApiKey?: boolean
  directHeaders?: Readonly<Record<string, string>>
  directModels?: readonly AcpOfficialModel[]
  enabledDirectModels?: readonly string[]
  directModelsFilterInitialized?: boolean
  composerVisibleDirectModels?: readonly string[]
  composerDirectFilterInitialized?: boolean
  preserveNativeToolsInGateway?: boolean
  disableContextSync?: boolean
  baseRuntimeId?: string
  iconKey?: string
  customIconUrl?: string
  extraArgs?: readonly string[]
  extraEnv?: Readonly<Record<string, string>>
  installSource?: string
  installChannel?: string
  installVersionPin?: string
  installMirrorPrefix?: string
  installProxyId?: string
  sessionStoreDir?: string
}

export interface AgentRuntimesService {
  readonly nodeId?: string
  forNode(nodeId: string): AgentRuntimesService
  list(machine?: { id: string; os?: string }): readonly AgentRuntime[]
  lastError?(nodeId?: string): string | null
  overrides(nodeId?: string): readonly AcpRuntimeOverride[]
  upsertOverride(patch: AcpRuntimeOverride, nodeId?: string): Promise<void>
  deleteOverride(runtimeId: string, nodeId?: string): Promise<void>
  probeModels(
    runtimeId: string,
    nodeId?: string,
    trackMode?: AcpTrackMode
  ): Promise<{ models: readonly AcpOfficialModel[]; warning?: string }>
  isProbingModels(runtimeId: string, nodeId?: string, trackMode?: AcpTrackMode): boolean
  resolveDownload(
    runtimeId: string,
    options?: RuntimeDownloadOptions,
    nodeId?: string
  ): Promise<RuntimeDownloadResolution>
  installDownloaded(
    runtimeId: string,
    downloadedFilePath: string,
    archiveFormat?: string,
    binarySubpath?: string,
    nodeId?: string,
    options?: RuntimeInstallOptions
  ): Promise<RuntimeInstallResult>
  checkInstall?(runtimeId: string, nodeId?: string): Promise<RuntimeInstallCheck>
  stopRuntimeSessions?(runtimeId: string, nodeId?: string): Promise<number>
  cancelPendingInstall?(runtimeId: string, nodeId?: string): Promise<void>
  setInstallRetryChoice?(
    taskId: string,
    choice: Pick<RuntimeInstallOptions, "whenIdle" | "stopSessions">
  ): void
  getDirectApiKey(runtimeId: string, nodeId?: string): Promise<string>
  queryQuota?(
    runtimeId: string,
    options?: {
      conversationId?: string
      launchConfigJson?: string
      forceRefresh?: boolean
      nodeId?: string
    }
  ): Promise<AcpRuntimeQuotaSnapshot>
  refresh(nodeId?: string): Promise<void>
  setNextTurnSettings?(
    conversationId: string,
    settings: { modelId: string; modeId: string; effort: string },
    nodeId?: string
  ): Promise<void>
  resolveInitialPoolLock?(
    runtimeId?: string,
    nodeId?: string
  ): { trackMode: AcpTrackMode; connectionPoolKey: string }
  captureLaunchSnapshotJson?(
    runtimeId?: string,
    nodeId?: string,
    trackOverride?: AcpTrackMode
  ): string
  getConversationTrackMode(conversationId: string, runtimeId: string): AcpTrackMode
  setConversationTrackMode(conversationId: string, mode: AcpTrackMode): void
  getLastPushedTurnSettings?(conversationId: string): string | undefined
  setLastPushedTurnSettings?(conversationId: string, key: string | null): void
  getForkDialogSourceId?(): string | null
  openForkDialog?(conversationId: string): void
  closeForkDialog?(): void
  subscribe?(listener: () => void): () => void
}

export interface ConversationLaunchSnapshot {
  version: number
  capturedAtUnixMs: number
  sourceKind: "derived_agent" | "global_adapter" | "builtin_vantaloom" | "custom_client"
  runtimeId: string
  baseRuntimeId: string
  adapterPluginId?: string
  sourceDisplayName: string
  trackMode: AcpTrackMode
  executablePath: string
  resolvedBinaryPath?: string
  launchAlias: string
  proxyId: string
  preserveNativeToolsInGateway: boolean
  directBaseUrl: string
  /** 适配器公开的直连选项。老快照缺省，空配置显式保存为 {}。 */
  directOptions?: Readonly<Record<string, string | number | boolean>>
  permissionModeId?: string
}
