import * as React from "react"

import { useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

import type {
  ArtifactContentState,
  ConversationArtifact,
  ConversationFolder,
  ConversationLoadPhase,
  ConversationRecord,
  ConversationService,
  ConversationSnapshot,
  ConversationTimelineTick,
} from "../modules/conversation-data/api"

/** 会话数据服务（随服务插件换掉 / 停用而变）。 */
export function useConversations(): ConversationService {
  const ctx = useWorkbench()
  const plugins = useManagedPlugins()
  return React.useMemo(() => ctx.conversations, [ctx, plugins])
}

const NO_EVENTS: ConversationSnapshot["events"] = []

/** 会话的事件（id 为 null 时给空的，不为了一个 null 去创建会话）。 */
export function useConversationEvents(id: string | null): ConversationSnapshot["events"] {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => (id ? service.get(id).events : NO_EVENTS), [service, id])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversation(id: string): ConversationSnapshot {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.get(id), [service, id])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useHomeConversationId(): string {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.homeConversationId, [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationList(): ReadonlyArray<ConversationRecord> {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.list(), [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationListStatus(): ConversationLoadPhase {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.listStatus(), [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationFolders(): ReadonlyArray<ConversationFolder> {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.folders(), [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationTags(): ReadonlyArray<string> {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.tags(), [service])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationTimeline(id: string): ReadonlyArray<ConversationTimelineTick> | null {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => (service.timeline ? service.timeline(id) : null), [service, id])
  return React.useSyncExternalStore(subscribe, get, get)
}

export function useConversationArtifacts(conversationId?: string): ReadonlyArray<ConversationArtifact> {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(() => service.artifacts(conversationId), [service, conversationId])
  return React.useSyncExternalStore(subscribe, get, get)
}

/** 这个会话的产物拉回来过了吗。 */
export function useConversationArtifactsReady(conversationId: string | undefined): boolean {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(
    () => (conversationId ? (service.artifactsReady?.(conversationId) ?? true) : true),
    [service, conversationId]
  )
  return React.useSyncExternalStore(subscribe, get, get)
}

const NO_ARTIFACT_CONTENT: ArtifactContentState = Object.freeze({ loading: false })

/** 一个产物的内容（id 为空时不读）。 */
export function useArtifactContent(artifactId: string | undefined, conversationId?: string): ArtifactContentState {
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(
    () => (artifactId && service.artifactContent ? service.artifactContent(artifactId, conversationId) : NO_ARTIFACT_CONTENT),
    [service, artifactId, conversationId]
  )
  return React.useSyncExternalStore(subscribe, get, get)
}
