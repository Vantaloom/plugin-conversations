// 「导入已有会话」（L45）对宿主的两次调用：列出智能体本机已有的会话（一页）、把一个导入成 Vantaloom 会话。
// 只在本机：别的机器上的会话库不经这里。

import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  CommandMetaSchema,
  type ExternalSessionSummary,
  ImportExternalSessionRequestSchema,
  ListExternalSessionsRequestSchema,
  NodeTargetSchema,
  QosTier,
  ScanExternalSessionsRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import {
  buildConversationLaunchSnapshot,
  resolveInitialConversationPool,
  serializeConversationLaunchSnapshot,
  type AcpTrackMode,
} from "../../modules/acp/api"
import type { ExternalSessionRow } from "./session-groups"

export const SESSION_PAGE_SIZE = 100

export interface ExternalSessionPage {
  rows: ExternalSessionRow[]
  total: number
  storeDirs: string[]
}

function rpc(ctx: Context) {
  return ctx.backend.transport.client(AcpHostService)
}

function activeNodeId(ctx: Context): string {
  return ctx.backend?.nodeId || "local"
}

function mapExternalSessionRow(s: ExternalSessionSummary): ExternalSessionRow {
  return {
    sessionId: s.sessionId,
    runtimeId: s.runtimeId,
    title: s.title,
    cwd: s.cwd,
    sourcePath: s.sourcePath,
    updatedAtMs: Number(s.updatedAtUnixMs),
    sizeBytes: Number(s.sizeBytes),
    importedConversationId: s.importedConversationId || undefined,
    importedRounds: s.importedRounds || undefined,
    totalSourceRounds: s.totalSourceRounds || undefined,
    partialImport: s.partialImport || undefined,
    cwdMissing: s.cwdMissing,
    legacyProjectId: s.legacyProjectId || undefined,
    legacyProjectName: s.legacyProjectName || undefined,
  }
}

export async function listExternalSessions(
  ctx: Context,
  request: { runtimeId: string; query: string; offset: number },
  signal?: AbortSignal
): Promise<ExternalSessionPage> {
  const targetNode = activeNodeId(ctx)
  const res = await rpc(ctx).listExternalSessions(
    create(ListExternalSessionsRequestSchema, {
      target: create(NodeTargetSchema, { nodeId: targetNode }),
      runtimeId: request.runtimeId,
      query: request.query.trim(),
      offset: request.offset,
      limit: SESSION_PAGE_SIZE,
    }),
    { signal }
  )
  return {
    rows: res.sessions.map(mapExternalSessionRow),
    total: res.total,
    storeDirs: [...res.storeDirs],
  }
}

export async function scanExternalSessionsStream(
  ctx: Context,
  request: { runtimeId: string; query: string; customStoreDir?: string },
  onProgress: (p: { scanned: number; total: number; label: string }) => void,
  signal?: AbortSignal
): Promise<ExternalSessionPage> {
  const targetNode = activeNodeId(ctx)
  const stream = rpc(ctx).scanExternalSessions(
    create(ScanExternalSessionsRequestSchema, {
      target: create(NodeTargetSchema, { nodeId: targetNode }),
      runtimeId: request.runtimeId,
      query: request.query.trim(),
      customStoreDir: request.customStoreDir ?? "",
    }),
    { signal }
  )
  let finalPage: ExternalSessionPage = { rows: [], total: 0, storeDirs: [] }
  for await (const frame of stream) {
    onProgress({ scanned: frame.scanned, total: frame.total, label: frame.currentLabel })
    if (frame.done) {
      finalPage = {
        rows: frame.sessions.map(mapExternalSessionRow),
        total: frame.sessions.length,
        storeDirs: [...frame.storeDirs],
      }
    }
  }
  return finalPage
}

export interface ImportedSession {
  conversationId: string
  alreadyImported: boolean
  cwd: string
  cwdBound: boolean
  trackMode: AcpTrackMode
  importedRounds: number
  totalSourceRounds: number
  partialImport: boolean
  previousConversationPreserved: boolean
  previousConversationId: string
}

/** 导入一个会话到这个智能体：连接模式、连接池与启动参数快照和在它上面「新建会话」时一样算。 */
export async function importExternalSession(
  ctx: Context,
  agent: { id: string; name: string },
  row: ExternalSessionRow,
  options?: { lastNRounds?: number | null; reimport?: boolean; importAssociatedProject?: boolean }
): Promise<ImportedSession> {
  const targetNode = activeNodeId(ctx)
  const pool = resolveInitialConversationPool(ctx, agent.id, targetNode)
  const launchConfigJson = serializeConversationLaunchSnapshot(
    buildConversationLaunchSnapshot(ctx, agent.id, targetNode, pool.trackMode)
  )
  const res = await rpc(ctx).importExternalSession(
    create(ImportExternalSessionRequestSchema, {
      meta: create(CommandMetaSchema, {
        commandId: `acp-import-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`,
        targetNodeId: targetNode,
        qos: QosTier.P0_INTERACTIVE,
      }),
      runtimeId: agent.id,
      externalSessionId: row.sessionId,
      sourcePath: row.sourcePath,
      runtimeName: agent.name,
      trackMode: pool.trackMode,
      connectionPoolKey: pool.connectionPoolKey,
      launchConfigJson,
      // 和新建会话一样：网关档的会话从空的可用模型清单开始（conversation-mutations.ts）。
      allowedModelsInitialized: pool.trackMode === "custom",
      ...(typeof options?.lastNRounds === "number" ? { lastNRounds: options.lastNRounds } : {}),
      reimport: Boolean(options?.reimport),
      importAssociatedProject: Boolean(options?.importAssociatedProject),
    })
  )
  return {
    conversationId: res.conversationId,
    alreadyImported: res.alreadyImported,
    cwd: res.cwd,
    cwdBound: res.cwdBound,
    trackMode: pool.trackMode,
    importedRounds: res.importedRounds,
    totalSourceRounds: res.totalSourceRounds,
    partialImport: res.partialImport,
    previousConversationPreserved: res.previousConversationPreserved,
    previousConversationId: res.previousConversationId,
  }
}
