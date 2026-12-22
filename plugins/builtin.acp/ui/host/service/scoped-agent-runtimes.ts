import type {
  AcpRuntimeOverride,
  AcpTrackMode,
  AgentRuntimesService,
  RuntimeDownloadOptions,
  RuntimeInstallOptions,
} from "../../modules/acp/api"

export function createScopedAgentRuntimesView(
  root: AgentRuntimesService,
  cleanNodeId: string
): AgentRuntimesService {
  return {
    nodeId: cleanNodeId,
    forNode: (id: string) => root.forNode(id),
    list: (machine?: { id: string; os?: string }) => root.list(machine ?? { id: cleanNodeId }),
    lastError: (nodeId?: string) => root.lastError?.(nodeId ?? cleanNodeId) ?? null,
    overrides: (nodeId?: string) => root.overrides(nodeId ?? cleanNodeId),
    upsertOverride: (patch: AcpRuntimeOverride, nodeId?: string) =>
      root.upsertOverride(patch, nodeId ?? cleanNodeId),
    deleteOverride: (runtimeId: string, nodeId?: string) =>
      root.deleteOverride(runtimeId, nodeId ?? cleanNodeId),
    probeModels: (runtimeId: string, nodeId?: string, trackMode?: AcpTrackMode) =>
      root.probeModels(runtimeId, nodeId ?? cleanNodeId, trackMode),
    isProbingModels: (runtimeId: string, nodeId?: string, trackMode?: AcpTrackMode) =>
      root.isProbingModels(runtimeId, nodeId ?? cleanNodeId, trackMode),
    resolveDownload: (runtimeId: string, options?: RuntimeDownloadOptions, nodeId?: string) =>
      root.resolveDownload(runtimeId, options, nodeId ?? cleanNodeId),
    installDownloaded: (
      runtimeId: string,
      downloadedFilePath: string,
      archiveFormat?: string,
      binarySubpath?: string,
      nodeId?: string,
      options?: RuntimeInstallOptions
    ) =>
      root.installDownloaded(
        runtimeId,
        downloadedFilePath,
        archiveFormat,
        binarySubpath,
        nodeId ?? cleanNodeId,
        options
      ),
    checkInstall: (runtimeId: string, nodeId?: string) =>
      root.checkInstall!(runtimeId, nodeId ?? cleanNodeId),
    stopRuntimeSessions: (runtimeId: string, nodeId?: string) =>
      root.stopRuntimeSessions!(runtimeId, nodeId ?? cleanNodeId),
    cancelPendingInstall: (runtimeId: string, nodeId?: string) =>
      root.cancelPendingInstall!(runtimeId, nodeId ?? cleanNodeId),
    setInstallRetryChoice: (taskId, choice) => root.setInstallRetryChoice?.(taskId, choice),
    getDirectApiKey: (runtimeId: string, nodeId?: string) =>
      root.getDirectApiKey(runtimeId, nodeId ?? cleanNodeId),
    queryQuota: (runtimeId: string, options) =>
      root.queryQuota!(runtimeId, {
        ...options,
        nodeId: options?.nodeId ?? cleanNodeId,
      }),
    refresh: (nodeId?: string) => root.refresh(nodeId ?? cleanNodeId),
    setNextTurnSettings: (conversationId, settings, nodeId?: string) =>
      root.setNextTurnSettings!(conversationId, settings, nodeId ?? cleanNodeId),
    resolveInitialPoolLock: (runtimeId?: string, nodeId?: string) =>
      root.resolveInitialPoolLock!(runtimeId, nodeId ?? cleanNodeId),
    captureLaunchSnapshotJson: (
      runtimeId?: string,
      nodeId?: string,
      trackOverride?: AcpTrackMode
    ) => root.captureLaunchSnapshotJson!(runtimeId, nodeId ?? cleanNodeId, trackOverride),
    getConversationTrackMode: (conversationId, runtimeId) =>
      root.getConversationTrackMode(conversationId, runtimeId),
    setConversationTrackMode: (conversationId, mode) =>
      root.setConversationTrackMode(conversationId, mode),
    getLastPushedTurnSettings: (conversationId) =>
      root.getLastPushedTurnSettings?.(conversationId),
    setLastPushedTurnSettings: (conversationId, key) =>
      root.setLastPushedTurnSettings?.(conversationId, key),
    getForkDialogSourceId: () => root.getForkDialogSourceId?.() ?? null,
    openForkDialog: (conversationId) => root.openForkDialog?.(conversationId),
    closeForkDialog: () => root.closeForkDialog?.(),
    subscribe: root.subscribe,
  }
}
