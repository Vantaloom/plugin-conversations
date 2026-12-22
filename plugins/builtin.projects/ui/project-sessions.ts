// 工程里的会话：「+」新建时怎么套模板，删工程时怎么处理（L58）。纯函数 / 只靠传进来的依赖，单测直接加载。

import type {
  ConversationCreateOptions,
  ConversationRecord,
  ConversationTrackMode,
  RemoteWorkspaceMount,
} from "../../builtin.conversations/ui/modules/conversation-data/api"

import {
  formatMachineWorkspaceUri,
  parseMachineWorkspaceUri,
  type ProjectRecord,
  type ProjectSessionsChoice,
} from "./modules/projects/contract"

/** 新建菜单选定的智能体（sidebar 的 NewConversationTarget 里用得到的几项）。 */
export interface PickedAgent {
  machine?: string
  runtime: string
  runtimeName: string
  launchConfigJson?: string
}

export interface ProjectSessionNodeContext {
  normalizeNodeId?: (id?: string) => string
  localCanonicalNodeId?: string
}

/**
 * 在工程里新建一个会话的选项：工程本身 + 模板（只在这一刻套，之后改模板不影响它）。
 *   · 按会话宿主机器 `ownerNode = normalizeNodeId(agent.machine)` 切分工作文件夹：
 *       - 属于 `ownerNode` 本机的可写根（`!readOnly`） -> 以原生本地路径写入 `options.workspaceRoots`
 *         （`readOnly: true` 的本机根绝不越权升级为不受限可写本地 `workspaceRoots`）；
 *       - 属于其他机器的根 -> 以 `machine://<otherNode>/<path>` 写入 `options.workspaceRoots`，
 *         同步填入 `options.remoteWorkspaces`；仅可写（`!readOnly`）挂载隐含并入 `options.accessibleMachineIds`
 *         （只读挂载仅授予 `remoteWorkspaces` 只读访问，不越权升级为完整机器访问；当 `ownerNode !== "local"`
 *         且根属于本机 `"local"` 时，用 `localCanonicalNodeId` 作为可路由节点 ID；未配对未知时跳过不可路由的 `"local"`）；
 *   · 可用模型与子代理只套给网关档：官方订阅 / 专属直连的模型池跟着智能体，模板里的网关模型套不上。
 */
export function projectSessionOptions(
  project: Pick<ProjectRecord, "id" | "title" | "template">,
  agent: PickedAgent,
  pool: { trackMode: ConversationTrackMode; connectionPoolKey: string },
  nodeCtx?: ProjectSessionNodeContext
): ConversationCreateOptions {
  const t = project.template
  const norm = nodeCtx?.normalizeNodeId ?? ((id?: string) => id?.trim() || "local")
  const localCanonical = nodeCtx?.localCanonicalNodeId?.trim() || ""
  const ownerNode = norm(agent.machine)
  const sessionMachine = ownerNode !== "local" ? ownerNode : undefined

  const options: ConversationCreateOptions = {
    machine: sessionMachine,
    runtime: agent.runtime,
    runtimeName: agent.runtimeName,
    trackMode: pool.trackMode,
    connectionPoolKey: pool.connectionPoolKey,
    launchConfigJson: agent.launchConfigJson,
    projectId: project.id,
    projectTitle: project.title,
  }

  const resolveCrossMachineNodeId = (cleanNode: string): string => {
    if (!cleanNode || cleanNode === ownerNode) return ""
    if (cleanNode === "local") {
      return localCanonical && localCanonical !== "local" && localCanonical !== ownerNode
        ? localCanonical
        : ""
    }
    return cleanNode
  }

  const sessionRoots: string[] = []
  const seenSessionRoots = new Set<string>()
  const impliedMachines: string[] = []
  const remoteMounts: RemoteWorkspaceMount[] = []
  const seenRemoteMounts = new Set<string>()

  const pushSessionRoot = (entry: string) => {
    if (!entry || seenSessionRoots.has(entry)) return
    seenSessionRoots.add(entry)
    sessionRoots.push(entry)
  }

  for (const raw of t.workspaceRoots) {
    const parsed = parseMachineWorkspaceUri(raw)
    if (!parsed) continue
    const rootNode = parsed.isRemote ? norm(parsed.nodeId) : "local"
    const nativePath = parsed.path
    const canonicalFrontendUri =
      rootNode === "local" ? nativePath : formatMachineWorkspaceUri(rootNode, nativePath)
    const rawCanonicalUri = parsed.isRemote
      ? formatMachineWorkspaceUri(parsed.nodeId, nativePath)
      : nativePath
    const meta =
      t.machineWorkspaceMeta?.[canonicalFrontendUri] ??
      t.machineWorkspaceMeta?.[rawCanonicalUri] ??
      t.machineWorkspaceMeta?.[raw.trim()]

    const isReadOnly = Boolean(meta?.readOnly)
    if (rootNode === ownerNode) {
      if (!isReadOnly) {
        pushSessionRoot(nativePath)
      }
      continue
    }

    const wireNodeId = resolveCrossMachineNodeId(rootNode)
    if (!wireNodeId) continue

    pushSessionRoot(formatMachineWorkspaceUri(wireNodeId, nativePath))
    if (!isReadOnly) {
      impliedMachines.push(wireNodeId)
    }

    const mountKey = `${wireNodeId}\u0000${nativePath}`
    if (!seenRemoteMounts.has(mountKey)) {
      seenRemoteMounts.add(mountKey)
      remoteMounts.push({
        nodeId: wireNodeId,
        path: nativePath,
        ...(meta?.label ? { label: meta.label } : {}),
        ...(isReadOnly ? { readOnly: true } : {}),
      })
    }
  }

  if (sessionRoots.length > 0) {
    options.workspaceRoots = sessionRoots
  }

  if (remoteMounts.length > 0) {
    options.remoteWorkspaces = remoteMounts
  }

  if (t.accessibleMachineIds.length > 0 || impliedMachines.length > 0) {
    const extra: string[] = []
    const seenExtra = new Set<string>()
    for (const rawId of [...t.accessibleMachineIds, ...impliedMachines]) {
      const trimmed = rawId.trim()
      if (!trimmed) continue
      const wireId = resolveCrossMachineNodeId(norm(trimmed))
      if (wireId && !seenExtra.has(wireId)) {
        seenExtra.add(wireId)
        extra.push(wireId)
      }
    }
    if (extra.length > 0) options.accessibleMachineIds = extra
  }

  if (t.modelsSet && pool.trackMode === "custom") {
    options.allowedModelIds = [...t.allowedModelIds]
    options.subagentModelIds = t.subagentModelIds.filter((id) => t.allowedModelIds.includes(id))
    options.subagentInheritDisabled = t.subagentInheritDisabled
  }
  return options
}

/** 工程里的顶层会话（子代理跟着它的会话走），按最近活动排。 */
export function projectTopLevelSessions(records: ReadonlyArray<ConversationRecord>, projectId: string): ConversationRecord[] {
  return records
    .filter((r) => r.projectId === projectId && !r.parentConversationId)
    .sort((a, b) => (b.updatedAt ?? b.createdAt ?? 0) - (a.updatedAt ?? a.createdAt ?? 0))
}

export interface RemoveProjectDeps {
  /** 工程里现在的顶层会话 id。 */
  sessionIds: () => readonly string[]
  /** 按手动删除同一条路删一个会话（删前关卡照常）；删掉了 true。 */
  deleteConversation: (id: string) => Promise<boolean>
  /** 请后端删工程（带上会话怎么处理）。 */
  deleteProject: (choice: ProjectSessionsChoice) => Promise<void>
}

/**
 * 删工程。保留（普通 / 临时）由后端一次做完；删除时先逐个删会话（一个一个来：终端提示的弹窗不叠），有一个没删成就停下、
 * 工程保留（给 false），都删完再删工程。
 */
export async function removeProject(deps: RemoveProjectDeps, choice: ProjectSessionsChoice): Promise<boolean> {
  if (choice === "delete") {
    for (const id of deps.sessionIds()) {
      if (!(await deps.deleteConversation(id))) return false
    }
  }
  await deps.deleteProject(choice)
  return true
}
