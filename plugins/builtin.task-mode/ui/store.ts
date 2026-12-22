import * as React from "react"
import { create } from "@bufbuild/protobuf"
import {
  ArchiveShouldRequestSchema,
  CommandMetaSchema,
  GetTaskModeRequestSchema,
  NodeTargetSchema,
  QosTier,
  SetTaskModeRequestSchema,
  TaskModeService,
  type TaskModeState,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import { conversationRuntimeId, parseConversationLaunchSnapshot, type AgentRuntime } from "../../builtin.acp/ui/modules/acp/api"
import { isTaskModeApplicable, type ShouldItemView } from "./model"

const UPDATED_TOPIC = "task-mode.updated"

export interface TaskModeViewState {
  loaded: boolean
  conversationId: string
  status: string
  autoContinue: boolean
  objective: string
  framework: string
  decisionsAndNotes: string
  shouldItems: readonly ShouldItemView[]
  autoContinueCount: number
  consecutiveNoProgress: number
  lastHaltReason: string
  lastReflectionReason: string
}

function emptyState(conversationId: string): TaskModeViewState {
  return Object.freeze({
    loaded: false,
    conversationId,
    status: "inactive",
    autoContinue: true,
    objective: "",
    framework: "",
    decisionsAndNotes: "",
    shouldItems: Object.freeze([]),
    autoContinueCount: 0,
    consecutiveNoProgress: 0,
    lastHaltReason: "",
    lastReflectionReason: "",
  })
}

function mapProtoState(conversationId: string, st: TaskModeState | undefined): TaskModeViewState {
  if (!st) return { ...emptyState(conversationId), loaded: true }
  const shouldItems: ShouldItemView[] = st.shouldItems.map((it) => ({
    id: it.id,
    parentId: it.parentId,
    statement: it.statement,
    origin: it.origin,
    originNote: it.originNote,
    status: it.status,
    evidence: it.evidence,
    archived: it.archived,
    createdAtUnixMs: Number(it.createdAtUnixMs),
    updatedAtUnixMs: Number(it.updatedAtUnixMs),
    finishedAtUnixMs: Number(it.finishedAtUnixMs),
  }))
  return Object.freeze({
    loaded: true,
    conversationId: st.conversationId || conversationId,
    status: st.status || "inactive",
    autoContinue: st.autoContinue,
    objective: st.objective || "",
    framework: st.plan?.framework || "",
    decisionsAndNotes: st.plan?.decisionsAndNotes || "",
    shouldItems: Object.freeze(shouldItems),
    autoContinueCount: st.autoContinueCount,
    consecutiveNoProgress: st.consecutiveNoProgress,
    lastHaltReason: st.lastHaltReason || "",
    lastReflectionReason: st.lastReflectionReason || "",
  })
}

export class TaskModeStore {
  private readonly ctx: Context
  private readonly states = new Map<string, TaskModeViewState>()
  private readonly inflight = new Map<string, Promise<void>>()
  private readonly listeners = new Set<() => void>()
  private readonly topicUnsubs = new Map<string, () => void>()
  private started = false

  constructor(ctx: Context) {
    this.ctx = ctx
  }

  start(): () => void {
    this.started = true
    this.ensureNodeTopicSubscribed("local")
    for (const convId of this.states.keys()) {
      this.ensureNodeTopicSubscribed(this.nodeOf(convId))
    }
    const unsubConv = this.ctx.conversations?.subscribe?.(() => {
      if (!this.started) return
      for (const convId of this.states.keys()) {
        this.ensureNodeTopicSubscribed(this.nodeOf(convId))
      }
    })
    return () => {
      this.started = false
      unsubConv?.()
      for (const unsub of this.topicUnsubs.values()) unsub()
      this.topicUnsubs.clear()
    }
  }

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private ensureNodeTopicSubscribed(nodeId: string): void {
    if (!this.started) return
    const clean = this.normalizeNode(nodeId)
    if (this.topicUnsubs.has(clean)) return
    const scopedBackend = this.ctx.backend?.forNode ? this.ctx.backend.forNode(clean) : this.ctx.backend
    const unsub = scopedBackend.subscribeTopic<{ conversationId?: string }>(UPDATED_TOPIC, (ev) => {
      const convId = ev.data?.conversationId?.trim()
      if (convId && this.states.has(convId)) {
        void this.refresh(convId)
      }
    })
    this.topicUnsubs.set(clean, unsub)
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  private emit() {
    for (const fn of this.listeners) fn()
  }

  private nodeOf(conversationId: string): string {
    const raw =
      this.ctx.conversations?.list?.().find((c) => c.id === conversationId)?.machine ??
      this.ctx.conversations?.get(conversationId)?.record?.machine
    return this.normalizeNode(raw)
  }

  private callOpts(nodeId: string) {
    return nodeId !== "local" ? { headers: { "X-Vantaloom-Node-Id": nodeId } } : undefined
  }

  private clientFor(nodeId: string) {
    const scoped = this.ctx.backend?.forNode ? this.ctx.backend.forNode(nodeId) : this.ctx.backend
    return scoped.transport.client(TaskModeService)
  }

  get(conversationId: string): TaskModeViewState {
    const nodeId = this.nodeOf(conversationId)
    this.ensureNodeTopicSubscribed(nodeId)
    const hit = this.states.get(conversationId)
    if (hit) return hit
    const placeholder = emptyState(conversationId)
    this.states.set(conversationId, placeholder)
    void this.refresh(conversationId)
    return placeholder
  }

  async refresh(conversationId: string): Promise<void> {
    if (!conversationId) return
    const existing = this.inflight.get(conversationId)
    if (existing) return existing
    const nodeId = this.nodeOf(conversationId)
    this.ensureNodeTopicSubscribed(nodeId)
    const p = this.clientFor(nodeId)
      .getTaskMode(
        create(GetTaskModeRequestSchema, {
          target: create(NodeTargetSchema, { nodeId }),
          conversationId,
        }),
        this.callOpts(nodeId)
      )
      .then((res) => {
        this.states.set(conversationId, mapProtoState(conversationId, res.state))
        this.emit()
      })
      .catch(() => {
        if (!this.states.get(conversationId)?.loaded) {
          this.states.set(conversationId, { ...emptyState(conversationId), loaded: true })
          this.emit()
        }
      })
      .finally(() => {
        this.inflight.delete(conversationId)
      })
    this.inflight.set(conversationId, p)
    return p
  }

  async setTaskMode(
    conversationId: string,
    patch: { active?: boolean; autoContinue?: boolean }
  ): Promise<void> {
    if (!conversationId) return
    const nodeId = this.nodeOf(conversationId)
    this.ensureNodeTopicSubscribed(nodeId)
    const res = await this.clientFor(nodeId).setTaskMode(
      create(SetTaskModeRequestSchema, {
        meta: create(CommandMetaSchema, {
          commandId: `tm-set-${Date.now()}`,
          qos: QosTier.P1_CONTROL,
          targetNodeId: nodeId,
        }),
        conversationId,
        ...(patch.active !== undefined ? { active: patch.active } : {}),
        ...(patch.autoContinue !== undefined ? { autoContinue: patch.autoContinue } : {}),
      }),
      this.callOpts(nodeId)
    )
    this.states.set(conversationId, mapProtoState(conversationId, res.state))
    this.emit()
  }

  async setShouldArchived(conversationId: string, shouldId: string, archived: boolean): Promise<void> {
    if (!conversationId || !shouldId) return
    const nodeId = this.nodeOf(conversationId)
    this.ensureNodeTopicSubscribed(nodeId)
    const res = await this.clientFor(nodeId).archiveShould(
      create(ArchiveShouldRequestSchema, {
        meta: create(CommandMetaSchema, {
          commandId: `tm-arch-${Date.now()}`,
          qos: QosTier.P1_CONTROL,
          targetNodeId: nodeId,
        }),
        conversationId,
        shouldId,
        archived,
      }),
      this.callOpts(nodeId)
    )
    this.states.set(conversationId, mapProtoState(conversationId, res.state))
    this.emit()
  }
}

export function useTaskModeState(store: TaskModeStore, conversationId: string): TaskModeViewState {
  const getSnapshot = React.useCallback(() => store.get(conversationId), [store, conversationId])
  return React.useSyncExternalStore(store.subscribe, getSnapshot, getSnapshot)
}

export function checkConversationTaskModeApplicable(ctx: Context, conversationId: string): boolean {
  const record = ctx.conversations?.get(conversationId)?.record
  if (!record) return false
  const nodeId = ctx.backend?.normalizeNodeId
    ? ctx.backend.normalizeNodeId(record.machine)
    : (record.machine || "local")
  const runtimeId = conversationRuntimeId(record)
  const runtimeSvc = ctx.agentRuntimes?.forNode ? ctx.agentRuntimes.forNode(nodeId) : ctx.agentRuntimes
  const runtimes: readonly AgentRuntime[] = runtimeSvc?.list({ id: nodeId }) ?? []
  const snap = parseConversationLaunchSnapshot(record.launchConfigJson)
  const baseId = snap?.baseRuntimeId || runtimeId
  const rt = runtimes.find((r) => r.id === runtimeId)
  const baseRt = baseId !== runtimeId ? runtimes.find((r) => r.id === baseId) : undefined
  const trackMode =
    record.trackMode === "official" || record.trackMode === "direct" || record.trackMode === "custom"
      ? record.trackMode
      : snap?.trackMode ?? runtimeSvc?.getConversationTrackMode(conversationId, runtimeId) ?? "custom"
  const hasNativeGoal = Boolean(rt?.hasNativeGoal || baseRt?.hasNativeGoal)
  return isTaskModeApplicable({
    trackMode,
    preserveNativeToolsInDirect: true,
    hasNativeGoal,
  })
}
