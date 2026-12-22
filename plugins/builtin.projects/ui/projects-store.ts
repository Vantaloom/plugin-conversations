// 工程数据服务（Cordis 服务 `projects`）：跨本机与所有在线远端机器订阅主题 `projects.list` 并追加合并，
// 新建 / 改名 / 换模板 / 置顶 / 删除按工程宿主机器（`ownerNodeId || "local"`）路由到对应节点。

import { create } from "@bufbuild/protobuf"
import {
  CommandMetaSchema,
  CreateProjectRequestSchema,
  DeleteProjectRequestSchema,
  ProjectsService as ProjectsRpc,
  QosTier,
  UpdateProjectRequestSchema,
} from "@vantaloom/contracts"
import { type Context, Service } from "@vantaloom/workbench-kernel"


import {
  PROJECTS_SERVICE,
  type ProjectPatch,
  type ProjectRecord,
  type ProjectsService,
  type ProjectSessionsChoice,
} from "./modules/projects/api"
import { projectTopLevelSessions, removeProject } from "./project-sessions"
import { dispositionOf, projectFromWire, PROJECTS_TOPIC, projectsFromTopic, templateToWire } from "./project-wire"

const NO_PROJECTS: readonly ProjectRecord[] = Object.freeze([])

function meta(targetNodeId = "local") {
  return create(CommandMetaSchema, {
    commandId: crypto.randomUUID(),
    qos: QosTier.P1_CONTROL,
    targetNodeId,
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

export class ProjectsStore extends Service implements ProjectsService {
  static provide = PROJECTS_SERVICE

  private readonly byNode = new Map<string, readonly ProjectRecord[]>()
  private readonly topicUnsubs = new Map<string, () => void>()
  /** 本地先生效、后端还没确认的改动（按工程）。 */
  private readonly pending = new Map<string, ProjectRecord>()
  private merged: readonly ProjectRecord[] = NO_PROJECTS
  private readonly chains = new Map<string, Promise<unknown>>()
  private readonly listeners = new Set<() => void>()

  constructor(ctx: Context) {
    super(ctx, PROJECTS_SERVICE)

    const syncNodeTopics = () => {
      const desired = new Set(["local", ...ctx.machines.onlineRemoteNodeIds()])
      let prunedRemote = false
      for (const [nodeId, unsub] of this.topicUnsubs) {
        if (!desired.has(nodeId)) {
          unsub()
          this.topicUnsubs.delete(nodeId)
          if (this.byNode.delete(nodeId)) prunedRemote = true
        }
      }
      if (prunedRemote) this.remerge()

      for (const nodeId of desired) {
        if (this.topicUnsubs.has(nodeId)) continue
        const scopedBackend = ctx.backend.forNode(nodeId)
        const cached = scopedBackend.getTopic<unknown>(PROJECTS_TOPIC, undefined)
        if (cached !== undefined) {
          this.applyNodeTopic(nodeId, cached)
        }
        const unsub = scopedBackend.subscribeTopic<unknown>(PROJECTS_TOPIC, (ev) => {
          if (ev.kind === "delta") return
          this.applyNodeTopic(nodeId, ev.data)
        })
        this.topicUnsubs.set(nodeId, unsub)
      }
    }

    ctx.on?.("backend/account-switched", () => {
      for (const unsub of this.topicUnsubs.values()) unsub()
      this.topicUnsubs.clear()
      this.byNode.clear()
      this.pending.clear()
      this.chains.clear()
      this.merged = NO_PROJECTS
      this.emit()
      syncNodeTopics()
    })

    ctx.effect(() => {
      syncNodeTopics()
      const unsubMachines = ctx.machines.subscribe(syncNodeTopics)
      return () => {
        unsubMachines()
        for (const unsub of this.topicUnsubs.values()) unsub()
        this.topicUnsubs.clear()
      }
    }, "projects.topic")
  }

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private localCanonicalNodeId(): string | undefined {
    const fromSnap = this.ctx.backend?.getConnectionSnapshot?.().canonicalNodeId?.trim()
    if (fromSnap && fromSnap !== "local") return fromSnap
    const selfId = this.ctx.machines.list().find((m) => m.isSelf && m.id && m.id !== "local")?.id?.trim()
    return selfId || undefined
  }

  private hostNodeOf(project: Pick<ProjectRecord, "ownerNodeId" | "template">): string {
    return this.normalizeNode(project.ownerNodeId)
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private emit(): void {
    for (const fn of [...this.listeners]) fn()
  }

  private applyNodeTopic(nodeId: string, data: unknown): void {
    let next: ProjectRecord[] | null
    try {
      next = projectsFromTopic(data, nodeId, (id) => this.normalizeNode(id))
    } catch (err) {
      console.error(`[projects] bad projects.list payload (${nodeId})`, err)
      return
    }
    this.byNode.set(nodeId, next ?? NO_PROJECTS)
    this.remerge()
  }

  private remerge(): void {
    const combined: ProjectRecord[] = []
    const seen = new Set<string>()
    const appendList = (items: readonly ProjectRecord[] | undefined) => {
      if (!items) return
      for (const item of items) {
        if (seen.has(item.id)) continue
        seen.add(item.id)
        combined.push(this.pending.get(item.id) ?? item)
      }
    }
    appendList(this.byNode.get("local"))
    for (const [nodeId, items] of this.byNode) {
      if (nodeId === "local") continue
      appendList(items)
    }
    this.merged = combined.length === 0 ? NO_PROJECTS : Object.freeze(combined)
    this.emit()
  }

  private rpc(nodeId = "local") {
    return this.ctx.backend.forNode(this.normalizeNode(nodeId)).transport.client(ProjectsRpc)
  }

  list = (): readonly ProjectRecord[] => this.merged

  get = (id: string): ProjectRecord | undefined => this.merged.find((p) => p.id === id)

  create = async (title: string, hostMachine?: string): Promise<ProjectRecord> => {
    const nodeId = this.normalizeNode(hostMachine)
    const res = await this.rpc(nodeId).createProject(
      create(CreateProjectRequestSchema, { meta: meta(nodeId), title })
    )
    if (!res.project) throw new Error("no project")
    const project = projectFromWire(res.project, nodeId, (id) => this.normalizeNode(id))
    const current = this.byNode.get(nodeId) ?? NO_PROJECTS
    if (!current.some((p) => p.id === project.id)) {
      this.byNode.set(nodeId, [...current, project])
      this.remerge()
    }
    return project
  }

  update = (id: string, patch: ProjectPatch): Promise<ProjectRecord> => {
    const before = this.get(id)
    if (!before) return Promise.reject(new Error(`no project ${id}`))
    const hostNode = this.hostNodeOf(before)
    this.pending.set(id, { ...before, ...patch })
    this.remerge()
    const run = async () => {
      try {
        const res = await this.rpc(hostNode).updateProject(
          create(UpdateProjectRequestSchema, {
            meta: meta(hostNode),
            projectId: id,
            title: patch.title,
            pinned: patch.pinned,
            template: patch.template
              ? templateToWire(patch.template, hostNode, {
                  normalizeNodeId: (n) => this.normalizeNode(n),
                  localCanonicalNodeId: this.localCanonicalNodeId(),
                })
              : undefined,
          })
        )
        if (!res.project) throw new Error("no project")
        const saved = projectFromWire(res.project, hostNode, (n) => this.normalizeNode(n))
        const current = this.byNode.get(hostNode) ?? NO_PROJECTS
        this.byNode.set(
          hostNode,
          current.some((p) => p.id === id) ? current.map((p) => (p.id === id ? saved : p)) : [...current, saved]
        )
        return saved
      } finally {
        if (this.chains.get(id) === chained) {
          this.chains.delete(id)
          this.pending.delete(id)
        }
        this.remerge()
      }
    }
    const chained: Promise<ProjectRecord> = (this.chains.get(id) ?? Promise.resolve()).catch(() => {}).then(run)
    this.chains.set(id, chained)
    return chained
  }

  remove = (id: string, sessions: ProjectSessionsChoice): Promise<boolean> => {
    const target = this.get(id)
    const hostNode = target ? this.hostNodeOf(target) : "local"
    return removeProject(
      {
        sessionIds: () => projectTopLevelSessions(this.ctx.conversations.list(), id).map((r) => r.id),
        deleteConversation: (cid) => this.ctx.conversations.deleteConversation(cid),
        deleteProject: async (choice) => {
          await this.rpc(hostNode).deleteProject(
            create(DeleteProjectRequestSchema, {
              meta: meta(hostNode),
              projectId: id,
              sessions: dispositionOf(choice),
            })
          )
          const current = this.byNode.get(hostNode) ?? NO_PROJECTS
          this.byNode.set(
            hostNode,
            current.filter((p) => p.id !== id)
          )
          this.pending.delete(id)
          this.remerge()
        },
      },
      sessions
    )
  }
}
