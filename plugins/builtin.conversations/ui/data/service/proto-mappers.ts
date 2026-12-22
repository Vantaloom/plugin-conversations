import { create } from "@bufbuild/protobuf"
import {
  ConversationAttachmentSchema,
  ImageDimensionsSchema,
  MachinePathSchema,
  PromptAttachmentSchema,
  QueuedPromptItemSchema,
  SendTriggerSchema,
  type ConversationArtifactItem,
  type ConversationAttachment,
  type ConversationEventItem,
  type ConversationFolderItem,
  type ConversationItem,
  type MachinePath,
  type QueuedPromptItem,
} from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

import type {
  ConversationArtifact,
  ConversationFolder,
  ConversationForkStatus,
  ConversationRecord,
  ConversationTrackMode,
  QueuedMessage,
  RemoteWorkspaceMount,
  SendAttachment,
  SendTrigger,
} from "../../modules/conversation-data/api"
import { LIVE_OUTPUT_SUFFIX, msgText } from "./service-types"

export * from "./service-types"

export function mapAttachment(
  a: ConversationAttachment
): NonNullable<AgentConversationFlowEvent["attachments"]>[number] {
  const mime = a.mimeType || "application/octet-stream"
  const isImage = mime.startsWith("image/") || Boolean(a.imageDimensions?.width)
  return {
    kind: isImage ? "image" : "file",
    name: a.name,
    mimeType: mime,
    ref: a.blobRef?.blobId || a.localPath || undefined,
    width: a.imageDimensions?.width || undefined,
    height: a.imageDimensions?.height || undefined,
    ...(a.label ? { label: a.label } : {}),
    ...(a.localPath ? { path: a.localPath } : {}),
    ...(a.byteLength ? { totalBytes: Number(a.byteLength) } : {}),
  }
}

export function mapFolder(f: ConversationFolderItem): ConversationFolder {
  return {
    id: f.id,
    name: f.name,
    parentFolderId: f.parentFolderId || undefined,
    sortOrder: Number(f.sortOrder),
  }
}

export function mapRemoteWorkspace(rw: MachinePath): RemoteWorkspaceMount {
  return {
    nodeId: rw.nodeId,
    path: rw.path,
    ...(rw.label ? { label: rw.label } : {}),
    ...(rw.readOnly ? { readOnly: true } : {}),
  }
}

export function toProtoRemoteWorkspace(rw: RemoteWorkspaceMount): MachinePath {
  return create(MachinePathSchema, {
    nodeId: rw.nodeId,
    path: rw.path,
    label: rw.label ?? "",
    readOnly: Boolean(rw.readOnly),
  })
}

export function mapRecord(
  item: ConversationItem,
  sourceNodeId?: string,
  normalizeNodeId?: (id?: string) => string
): ConversationRecord {
  const rawAutomation = item.automation as boolean | string | undefined
  const automation =
    typeof rawAutomation === "string"
      ? rawAutomation || undefined
      : rawAutomation
        ? item.preset || "scheduled"
        : undefined
  const norm = normalizeNodeId ?? ((id?: string) => id?.trim() || "local")
  const cleanSource = typeof sourceNodeId === "string" ? norm(sourceNodeId) : "local"
  const rawNode = item.nodeId?.trim() || ""
  const candidateNode = !rawNode || rawNode === "local" ? cleanSource : rawNode
  const resolvedNode = norm(candidateNode)
  const machine = resolvedNode && resolvedNode !== "local" ? resolvedNode : undefined

  return {
    id: item.id,
    title: item.title || msgText("default.newTitle"),
    projectId: item.projectId || undefined,
    projectTitle: item.projectTitle || undefined,
    preset: item.preset || undefined,
    runtime: item.runtime || undefined,
    runtimeName: item.runtimeName || undefined,
    pullRequests: item.pullRequests.length > 0 ? [...item.pullRequests] : undefined,
    branch: item.branch || undefined,
    machine,
    ...(item.accessibleMachineIds.length > 0
      ? { accessibleMachineIds: [...item.accessibleMachineIds] }
      : {}),
    ...(item.remoteWorkspaces.length > 0
      ? { remoteWorkspaces: item.remoteWorkspaces.map(mapRemoteWorkspace) }
      : {}),
    ...(item.parentNodeId ? { parentNodeId: item.parentNodeId } : {}),
    done: Boolean(item.done),
    pinned: Boolean(item.pinned),
    archived: Boolean(item.archived),
    unread: Boolean(item.unread),
    running: Boolean(item.running),
    pendingApproval: Boolean(item.pendingApproval),
    automation,
    peer: item.peer || undefined,
    parentConversationId: item.parentConversationId || undefined,
    parentEventId: item.parentEventId || undefined,
    readOnly: item.readOnly || undefined,
    subagentStatus: subagentStatusOf(item.subagentStatus),
    workspaceRoots: item.workspaceRoots.length > 0 ? [...item.workspaceRoots] : undefined,
    folderId: item.folderId || undefined,
    sortOrder: Number(item.sortOrder),
    tags: [...item.tags],
    createdBy: item.createdBy || undefined,
    createdAt: item.createdAtUnixMs !== 0n ? Number(item.createdAtUnixMs) : undefined,
    updatedAt: item.updatedAtUnixMs !== 0n ? Number(item.updatedAtUnixMs) : undefined,
    roundCount: item.roundCount,
    eventCount: Number(item.eventCount),
    totalVolume: Number(item.totalVolume),
    subscribers: [...item.subscribers],
    trackMode:
      item.trackMode === "official" || item.trackMode === "direct" || item.trackMode === "custom"
        ? (item.trackMode as ConversationTrackMode)
        : undefined,
    connectionPoolKey: item.connectionPoolKey || undefined,
    allowedModelIds:
      item.allowedModelsInitialized || item.allowedModelIds.length > 0 ? [...item.allowedModelIds] : undefined,
    allowedModelsInitialized: item.allowedModelsInitialized || undefined,
    subagentModelIds: item.subagentModelIds.length > 0 ? [...item.subagentModelIds] : undefined,
    subagentInheritDisabled: item.subagentInheritDisabled || undefined,
    subagentModelSlots:
      Object.keys(item.subagentModelSlots).length > 0 ? { ...item.subagentModelSlots } : undefined,
    activeModelId: item.activeModelId || undefined,
    activeEffort: item.activeEffort || undefined,
    activeModeId: item.activeModeId || undefined,
    forkStatus:
      item.forkStatus === "running" || item.forkStatus === "failed" || item.forkStatus === "corrupted"
        ? (item.forkStatus as ConversationForkStatus)
        : undefined,
    forkProgressPct: Number(item.forkProgressPct),
    forkStageLabel: item.forkStageLabel || undefined,
    forkErrorMessage: item.forkErrorMessage || undefined,
    forkSpecJson: item.forkSpecJson || undefined,
    launchConfigJson: item.launchConfigJson || undefined,
    contextUsedTokens:
      item.contextUsedTokens !== 0n ? Number(item.contextUsedTokens) : undefined,
    contextWindowTokens:
      item.contextWindowTokens !== 0n ? Number(item.contextWindowTokens) : undefined,
    contextSegmentsJson: item.contextSegmentsJson || undefined,
    temporary: item.temporary || undefined,
    lastUserPromptAt: item.lastUserPromptAtUnixMs !== 0n ? Number(item.lastUserPromptAtUnixMs) : undefined,
    temporarySince: item.temporarySinceUnixMs !== 0n ? Number(item.temporarySinceUnixMs) : undefined,
    temporaryCleanupError: item.temporaryCleanupError || undefined,
  }
}

const ARTIFACT_KINDS: ReadonlySet<string> = new Set(["report", "image", "html", "code", "table", "text", "video", "file"])

export function mapArtifact(a: ConversationArtifactItem): ConversationArtifact {
  const rawKind = a.kind === "screenshot" ? "image" : a.kind
  const kind = (ARTIFACT_KINDS.has(rawKind) ? rawKind : "file") as ConversationArtifact["kind"]
  const dims = a.imageDimensions
  return {
    id: a.id,
    conversationId: a.conversationId,
    name: a.name,
    kind,
    summary: a.summary,
    mimeType: a.mimeType || undefined,
    roundId: a.roundId || undefined,
    version: a.version || 1,
    sourcePath: a.sourcePath || undefined,
    ...(a.sourceNodeId ? { sourceNodeId: a.sourceNodeId } : {}),
    byteLength: Number(a.blobRef?.byteLength ?? 0n),
    width: dims && dims.width > 0 && dims.height > 0 ? dims.width : undefined,
    height: dims && dims.width > 0 && dims.height > 0 ? dims.height : undefined,
    createdAt: Number(a.createdAtUnixMs),
    updatedAt: Number(a.updatedAtUnixMs),
  }
}

export function mapProtoEvent(item: ConversationEventItem): AgentConversationFlowEvent {
  let extra: Record<string, unknown> = {}
  if (item.payloadJson) {
    try {
      const parsed = JSON.parse(item.payloadJson)
      if (parsed && typeof parsed === "object") extra = parsed as Record<string, unknown>
    } catch {
      // Ignore malformed payloadJson
    }
  }
  const isRedundantAssistantDetail =
    item.kind === "assistant" &&
    Boolean(item.title) &&
    (item.detail === item.title ||
      (Boolean(item.detailBlob?.inlinePreview) &&
        Number(item.detailBlob?.byteLength ?? 0n) === new TextEncoder().encode(item.title).length &&
        item.title.startsWith(item.detailBlob!.inlinePreview)))
  const hasBlob = Boolean((!isRedundantAssistantDetail && item.detailBlob?.blobId) || item.rawOutputBlob?.blobId)
  const detailText = isRedundantAssistantDetail
    ? undefined
    : item.detail || item.detailBlob?.inlinePreview || undefined
  const resolvedDurationMs =
    item.durationMs !== 0n
      ? Number(item.durationMs)
      : typeof extra.durationMs === "number"
        ? extra.durationMs
        : Number(item.durationMs)
  const base: AgentConversationFlowEvent = {
    ...(extra as Partial<AgentConversationFlowEvent>),
    id: item.id,
    kind: (item.kind || "tool") as AgentConversationFlowEvent["kind"],
    title: item.title ?? "",
    detail: detailText,
    status: (item.status || undefined) as AgentConversationFlowEvent["status"],
    toolPhase: (item.toolPhase || undefined) as AgentConversationFlowEvent["toolPhase"],
    actionLabel: item.actionLabel || undefined,
    meta: item.meta || undefined,
    modelLabel: item.modelLabel || undefined,
    isStreaming: Boolean(item.isStreaming),
    wakeAnchor: item.wakeAnchor || undefined,
    createdAt: item.createdAtUnixMs !== 0n ? Number(item.createdAtUnixMs) : undefined,
    durationMs: resolvedDurationMs,
    roundId: item.roundId || undefined,
    runId: item.runId || undefined,
    attachments: item.attachments.length > 0 ? item.attachments.map(mapAttachment) : undefined,
  }
  const toolDiagnostics = extra.toolDiagnostics as AgentConversationFlowEvent["diagnostics"] | undefined
  const toolMeta = extra.toolMeta as { runtimeId?: string; trackMode?: string } | undefined
  if (toolDiagnostics || toolMeta) {
    const createdAt = base.createdAt
    const outputBytes = item.rawOutputBlob?.byteLength ?? item.detailBlob?.byteLength
    base.diagnostics = {
      ...toolDiagnostics,
      ...(base.diagnostics ?? {}),
      rawOutputBytes: outputBytes !== undefined ? Number(outputBytes) : undefined,
      outputTruncated: hasBlob || undefined,
      timing: {
        executionStartedAt: base.shellMeta?.startedAtMs || createdAt,
        completedAt:
          createdAt !== undefined && typeof resolvedDurationMs === "number" && resolvedDurationMs > 0
            ? createdAt + resolvedDurationMs
            : undefined,
        ...(toolDiagnostics?.timing ?? {}),
      },
      environment: {
        ...(toolMeta?.runtimeId ? { runtime: toolMeta.runtimeId } : {}),
        ...(toolMeta?.trackMode ? { track: toolMeta.trackMode } : {}),
        ...(base.shellMeta?.cwd ? { cwd: base.shellMeta.cwd } : {}),
        ...(toolDiagnostics?.environment ?? {}),
      },
    }
  }
  if (!hasBlob && base.kind === "tool" && base.shellMeta?.shellId && (base.status === "running" || base.shellMeta.status === "running")) {
    base.shellMeta = { ...base.shellMeta, commandId: `${item.id}${LIVE_OUTPUT_SUFFIX}` }
  }
  if (hasBlob && base.kind === "tool" && base.shellMeta) {
    base.shellMeta = {
      command: base.shellMeta.command ?? base.title,
      status: base.status === "running" ? "running" : "completed",
      ...base.shellMeta,
      commandId: item.id,
    }
  }
  return base
}

/** 收件箱条目：proto → 前端（旧数据没有 kind，按 scheduled）。 */
export function mapQueuedItem(q: QueuedPromptItem): QueuedMessage {
  const kind: QueuedMessage["kind"] = q.kind === "interjection" || q.kind === "notice" ? q.kind : "scheduled"
  const t = q.trigger
  const trigger: SendTrigger | undefined =
    t && (t.kind === "delay" || t.kind === "output_match")
      ? {
          kind: t.kind,
          ...(t.delayMs ? { delayMs: Number(t.delayMs) } : {}),
          ...(t.anchor === "set" || t.anchor === "last_sent" || t.anchor === "agent_done" ? { anchor: t.anchor } : {}),
          ...(t.pattern ? { pattern: t.pattern } : {}),
          ...(t.armedAtUnixMs ? { armedAt: Number(t.armedAtUnixMs) } : {}),
        }
      : undefined
  const attachments = q.attachments.map(mapAttachment)
  return {
    id: q.id,
    content: q.content,
    ...(attachments.length > 0 ? { attachments } : {}),
    kind,
    ...(trigger ? { trigger } : {}),
    ...(q.source ? { source: q.source } : {}),
    ...(q.sourceLabel ? { sourceLabel: q.sourceLabel } : {}),
    ...(q.createdAtUnixMs ? { createdAt: Number(q.createdAtUnixMs) } : {}),
  }
}

/** 收件箱条目：前端 → proto（整体改写时原样带回，不丢条件与来源）。 */
export function toProtoQueued(q: QueuedMessage): QueuedPromptItem {
  return create(QueuedPromptItemSchema, {
    id: q.id,
    content: q.content,
    kind: q.kind,
    trigger: q.trigger ? toProtoTrigger(q.trigger) : undefined,
    source: q.source ?? "",
    sourceLabel: q.sourceLabel ?? "",
    createdAtUnixMs: q.createdAt ? BigInt(q.createdAt) : 0n,
  })
}

export function toProtoTrigger(t: SendTrigger) {
  return create(SendTriggerSchema, {
    kind: t.kind,
    delayMs: BigInt(Math.max(0, Math.round(t.delayMs ?? 0))),
    anchor: t.anchor ?? "",
    pattern: t.pattern ?? "",
    armedAtUnixMs: BigInt(t.armedAt ?? 0),
  })
}

export function toProtoAttachment(a: SendAttachment) {
  return create(ConversationAttachmentSchema, {
    id: a.id,
    name: a.name,
    mimeType: a.mimeType,
    byteLength: BigInt(Math.max(0, Math.round(a.size))),
    localPath: a.path,
    label: a.label ?? "",
    imageDimensions: a.width && a.height ? create(ImageDimensionsSchema, { width: a.width, height: a.height }) : undefined,
  })
}

export function sendAttachmentOf(a: ConversationAttachment): SendAttachment {
  return {
    id: a.id,
    name: a.name,
    mimeType: a.mimeType || "application/octet-stream",
    size: Number(a.byteLength),
    path: a.localPath,
    ...(a.label ? { label: a.label } : {}),
    ...(a.imageDimensions?.width ? { width: a.imageDimensions.width, height: a.imageDimensions.height } : {}),
  }
}

export function toPromptAttachment(a: SendAttachment) {
  return create(PromptAttachmentSchema, {
    label: a.label ?? "",
    name: a.name,
    mimeType: a.mimeType,
    path: a.path,
    size: BigInt(Math.max(0, Math.round(a.size))),
    width: a.width ?? 0,
    height: a.height ?? 0,
  })
}

export function toFlowAttachment(a: SendAttachment): NonNullable<AgentConversationFlowEvent["attachments"]>[number] {
  const isImage = a.mimeType.startsWith("image/")
  return {
    kind: isImage ? "image" : "file",
    name: a.name,
    mimeType: a.mimeType,
    ...(a.previewUrl ? { url: a.previewUrl } : {}),
    ref: a.path,
    ...(a.label ? { label: a.label } : {}),
    path: a.path,
    totalBytes: a.size,
    ...(a.width ? { width: a.width, height: a.height } : {}),
  }
}

const SUBAGENT_STATUSES: ReadonlySet<string> = new Set(["running", "waiting", "finished", "failed", "stopped"])

function subagentStatusOf(raw: string): ConversationRecord["subagentStatus"] {
  return SUBAGENT_STATUSES.has(raw) ? (raw as ConversationRecord["subagentStatus"]) : undefined
}
