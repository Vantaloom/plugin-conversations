// 工程在线上的样子（ProjectsService 的 protobuf）与界面里的样子（ProjectRecord）之间的换算。纯函数，单测直接加载。

import { create, fromJson, type JsonValue } from "@bufbuild/protobuf"
import {
  ListProjectsResponseSchema,
  type MachinePath,
  MachinePathSchema,
  type Project,
  type ProjectTemplate as ProjectTemplateMessage,
  ProjectSessionsDisposition,
  ProjectTemplateSchema,
} from "@vantaloom/contracts"

import {
  formatMachineWorkspaceUri,
  parseMachineWorkspaceUri,
  type ProjectMachineRootMeta,
  type ProjectRecord,
  type ProjectSessionsChoice,
  type ProjectTemplate,
} from "./modules/projects/contract"

/** 全部工程的主题（载荷是 ListProjectsResponse 的 protojson；插件停了主题被撤）。 */
export const PROJECTS_TOPIC = "projects.list"

export interface TemplateWireOptions {
  normalizeNodeId?: (id?: string) => string
  localCanonicalNodeId?: string
}

export function templateFromWire(
  t: ProjectTemplateMessage | undefined,
  sourceNodeId?: string,
  normalizeNodeId?: (id?: string) => string
): ProjectTemplate {
  const norm = normalizeNodeId ?? ((id?: string) => id?.trim() || "local")
  const cleanSource = typeof sourceNodeId === "string" ? norm(sourceNodeId) : "local"

  const workspaceRoots: string[] = []
  const seen = new Set<string>()
  const metaMap: Record<string, ProjectMachineRootMeta> = {}

  const addRoot = (entry: string) => {
    if (!entry || seen.has(entry)) return
    seen.add(entry)
    workspaceRoots.push(entry)
  }

  for (const raw of t?.workspaceRoots ?? []) {
    const parsed = parseMachineWorkspaceUri(raw)
    if (!parsed) continue
    const effectiveNode = parsed.isRemote ? norm(parsed.nodeId) : cleanSource
    const uri = effectiveNode === "local" ? parsed.path : formatMachineWorkspaceUri(effectiveNode, parsed.path)
    addRoot(uri)
  }

  for (const m of t?.machineWorkspaceRoots ?? []) {
    const path = m.path?.trim() || ""
    if (!path) continue
    const rawNode = m.nodeId?.trim() || ""
    const effectiveNode = !rawNode || rawNode === "local" ? cleanSource : norm(rawNode)
    const uri = effectiveNode === "local" ? path : formatMachineWorkspaceUri(effectiveNode, path)
    addRoot(uri)
    const label = m.label?.trim() || ""
    if (label || m.readOnly) {
      metaMap[uri] = {
        ...(label ? { label } : {}),
        ...(m.readOnly ? { readOnly: true } : {}),
      }
    }
  }

  const rawMachine = t?.machineId?.trim() || ""
  const resolvedMachine = !rawMachine || rawMachine === "local" ? cleanSource : norm(rawMachine)
  const machineId = resolvedMachine === "local" ? "" : resolvedMachine

  const accessibleMachineIds: string[] = []
  const seenAccessible = new Set<string>()
  for (const rawId of t?.accessibleMachineIds ?? []) {
    const trimmed = rawId.trim()
    if (!trimmed) continue
    const resolved = trimmed === "local" ? cleanSource : norm(trimmed)
    if (!seenAccessible.has(resolved)) {
      seenAccessible.add(resolved)
      accessibleMachineIds.push(resolved)
    }
  }

  return {
    workspaceRoots,
    modelsSet: Boolean(t?.modelsSet),
    allowedModelIds: [...(t?.allowedModelIds ?? [])],
    subagentModelIds: [...(t?.subagentModelIds ?? [])],
    subagentInheritDisabled: Boolean(t?.subagentInheritDisabled),
    machineId,
    accessibleMachineIds,
    ...(Object.keys(metaMap).length > 0 ? { machineWorkspaceMeta: metaMap } : {}),
  }
}

export function templateToWire(
  t: ProjectTemplate,
  targetNodeId?: string,
  options?: TemplateWireOptions
): ProjectTemplateMessage {
  const norm = options?.normalizeNodeId ?? ((id?: string) => id?.trim() || "local")
  const cleanTarget = typeof targetNodeId === "string" ? norm(targetNodeId) : "local"
  const localCanonical = options?.localCanonicalNodeId?.trim() || ""

  const hostLocalRoots: string[] = []
  const seenHostLocal = new Set<string>()
  const machineRoots: MachinePath[] = []
  const seenMachine = new Map<string, number>()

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

    const upsertMachineRoot = (wireNodeId: string) => {
      const key = `${wireNodeId}\u0000${nativePath}`
      const existingIdx = seenMachine.get(key)
      if (existingIdx !== undefined) {
        const prev = machineRoots[existingIdx]!
        if (!prev.label && meta?.label) prev.label = meta.label
        if (meta?.readOnly) prev.readOnly = true
        return
      }
      seenMachine.set(key, machineRoots.length)
      machineRoots.push(
        create(MachinePathSchema, {
          nodeId: wireNodeId,
          path: nativePath,
          label: meta?.label ?? "",
          readOnly: Boolean(meta?.readOnly),
        })
      )
    }

    if (rootNode === cleanTarget) {
      if (meta?.readOnly || meta?.label) {
        upsertMachineRoot("")
      } else if (!seenHostLocal.has(nativePath)) {
        seenHostLocal.add(nativePath)
        hostLocalRoots.push(nativePath)
      }
      continue
    }

    const wireNodeId =
      rootNode === "local"
        ? localCanonical && localCanonical !== "local" && localCanonical !== cleanTarget
          ? localCanonical
          : ""
        : rootNode
    if (!wireNodeId) continue

    upsertMachineRoot(wireNodeId)
  }

  const rawTemplateMachine = t.machineId.trim()
  const cleanMachine = rawTemplateMachine ? norm(rawTemplateMachine) : "local"
  let wireMachineId: string
  if (cleanMachine === cleanTarget) {
    wireMachineId = ""
  } else if (cleanMachine === "local") {
    wireMachineId = localCanonical && localCanonical !== "local" ? localCanonical : ""
  } else {
    wireMachineId = cleanMachine
  }

  const wireAccessible: string[] = []
  const seenAccessible = new Set<string>()
  for (const rawId of t.accessibleMachineIds) {
    const trimmed = rawId.trim()
    if (!trimmed) continue
    const cleanId = norm(trimmed)
    const wireId =
      cleanId === "local"
        ? cleanTarget === "local"
          ? "local"
          : localCanonical && localCanonical !== "local"
            ? localCanonical
            : ""
        : cleanId
    if (wireId && !seenAccessible.has(wireId)) {
      seenAccessible.add(wireId)
      wireAccessible.push(wireId)
    }
  }

  return create(ProjectTemplateSchema, {
    workspaceRoots: hostLocalRoots,
    machineWorkspaceRoots: machineRoots,
    modelsSet: t.modelsSet,
    allowedModelIds: t.modelsSet ? [...t.allowedModelIds] : [],
    subagentModelIds: t.modelsSet ? [...t.subagentModelIds] : [],
    subagentInheritDisabled: t.modelsSet && t.subagentInheritDisabled,
    machineId: wireMachineId,
    accessibleMachineIds: wireAccessible,
  })
}

export function projectFromWire(
  p: Project,
  sourceNodeId?: string,
  normalizeNodeId?: (id?: string) => string
): ProjectRecord {
  const norm = normalizeNodeId ?? ((id?: string) => id?.trim() || "local")
  const cleanSource = typeof sourceNodeId === "string" ? norm(sourceNodeId) : "local"
  const rawOwner = p.ownerNodeId?.trim() || ""
  const candidateOwner = !rawOwner || rawOwner === "local" ? cleanSource : rawOwner
  const resolvedOwner = norm(candidateOwner)
  const ownerNodeId = resolvedOwner && resolvedOwner !== "local" ? resolvedOwner : undefined

  return {
    id: p.id,
    title: p.title,
    template: templateFromWire(p.template, resolvedOwner, norm),
    conversationIds: [...p.conversationIds],
    pinned: p.pinned,
    createdAt: Number(p.createdAtUnixMs),
    updatedAt: Number(p.updatedAtUnixMs),
    revision: Number(p.revision),
    ...(ownerNodeId ? { ownerNodeId } : {}),
  }
}

/** 主题载荷 → 工程列表；主题被撤（插件停了）为 null。载荷坏了抛错。 */
export function projectsFromTopic(
  data: unknown,
  sourceNodeId?: string,
  normalizeNodeId?: (id?: string) => string
): ProjectRecord[] | null {
  if (data === null || data === undefined) return null
  return fromJson(ListProjectsResponseSchema, data as JsonValue, { ignoreUnknownFields: true }).projects.map((p) =>
    projectFromWire(p, sourceNodeId, normalizeNodeId)
  )
}

export function dispositionOf(choice: ProjectSessionsChoice): ProjectSessionsDisposition {
  switch (choice) {
    case "keep":
      return ProjectSessionsDisposition.KEEP
    case "keep-temporary":
      return ProjectSessionsDisposition.KEEP_TEMPORARY
    case "delete":
      return ProjectSessionsDisposition.DELETE
  }
}
