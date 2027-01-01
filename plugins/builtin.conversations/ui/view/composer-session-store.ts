import * as React from "react"

import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"
import type { PromptCommandProviders } from "../modules/composer/api"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import { restoredPermissionMode, useComposerDraft, useSessionFiles } from "../../../builtin.session-files/ui/modules/session-files/api"
import { toast } from "@vantaloom/ui/components/sonner"
import { t, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type ComposerCommandSource,
  type ComposerOptionEntry,
  CONVERSATION_EVENTS,
  CONVERSATION_LISTS,
  type PermissionModeEntry,
} from "../modules/conversation/extension-points"
import { NS } from "./i18n"
import { composerAttachmentsOf } from "./restored-attachments"

/** 读位：对话流报上来的「正在读的那一轮」，浮层订阅它。 */
export function createReadingStore() {
  let current: string | undefined
  const listeners = new Set<() => void>()
  return {
    get: () => current,
    set: (next: string | undefined) => {
      if (next === current) return
      current = next
      for (const listener of listeners) listener()
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
  }
}

/** 贡献列表里的选项 → 输入框要的 { id, label, description }（列表没变时同一个数组）。模型的 description 是渠道名。 */
export function useComposerOptions(
  listId: string
): { id: string; label: string; description?: string }[] {
  const entries = useContributions<ComposerOptionEntry>(listId)
  const tl = useTranslateLabel()
  return React.useMemo(
    () =>
      entries.map(({ id, label, description }) =>
        description ? { id, label: tl(label), description } : { id, label: tl(label) }
      ),
    [entries, tl]
  )
}

export function useConversationComposerCatalog(conversationId: string) {
  const models = useComposerOptions(CONVERSATION_LISTS.models)
  const efforts = useComposerOptions(CONVERSATION_LISTS.efforts)
  const permissionEntries = useContributions<PermissionModeEntry>(
    CONVERSATION_LISTS.permissionModes
  )
  const translateLabel = useTranslateLabel()
  const permissionModes = React.useMemo(
    () =>
      permissionEntries.map(({ id: modeId, label, icon: Icon, tone }) => ({
        id: modeId,
        label: translateLabel(label),
        icon: Icon ? React.createElement(Icon) : undefined,
        tone,
      })),
    [permissionEntries, translateLabel]
  )

  const commandSources = useContributions<ComposerCommandSource>(
    CONVERSATION_LISTS.commandSources
  )
  const commandProviders = React.useMemo<PromptCommandProviders | undefined>(() => {
    if (commandSources.length === 0) return undefined
    const context = { conversationId }
    // 各来源互不牵连：一个来源出错，别的来源的候选照样出来，出错的那个报一次（同一来源 30 秒内不重复报）。
    const collect = async (
      trigger: ComposerCommandSource["trigger"],
      query: string
    ) =>
      (
        await Promise.all(
          commandSources
            .filter((source) => source.trigger === trigger)
            .map(async (source) => {
              try {
                return await source.search(query, context)
              } catch (err) {
                reportSourceError(source.id, err)
                return []
              }
            })
        )
      ).flat()
    const withArgs = commandSources.filter((source) => source.args)
    return {
      slash: commandSources.some((source) => source.trigger === "slash")
        ? (query) => collect("slash", query)
        : undefined,
      at: commandSources.some((source) => source.trigger === "at")
        ? (query) => collect("at", query)
        : undefined,
      slashArg: withArgs.length
        ? async (providerId, query) =>
            (
              await Promise.all(
                withArgs.map((source) => source.args!(providerId, query, context))
              )
            ).flat()
        : undefined,
    }
  }, [commandSources, conversationId])

  const defaultPermissionModeId =
    (permissionEntries.find((mode) => mode.isDefault) ?? permissionEntries[0])?.id ?? ""

  return {
    models,
    efforts,
    permissionModes,
    commandProviders,
    defaultPermissionModeId,
  }
}

export type ComposerState = {
  modelId: string
  permissionModeId: string
  effort: string
}

// 每个会话的输入框模型 / 权限 / 思考强度与未发出的草稿都落盘在会话文件夹（builtin.session-files）：切会话、
// 关浏览器、重启后端都还在。打字只写草稿，不触发整棵对话面板重渲染（输入框是非受控的，换内容靠 instance key）。

/**
 * 往输入框里加东西（CONVERSATION_EVENTS.insertIntoComposer）时那个会话的输入框没挂着——审查页在「信息」那一面、
 * 对话被铺满的标签页挡掉了……——就先攒着，输入框挂上时一次放进去（从前这种插入直接丢了）。
 */
const mountedComposers = new Map<string, number>()
const pendingInserts = new Map<string, string[]>()

export function queueComposerInsertIfUnmounted(groupId: string, text: string): void {
  if (mountedComposers.get(groupId)) return
  pendingInserts.set(groupId, [...(pendingInserts.get(groupId) ?? []), text])
}

export function clearComposerSessionEphemeral(): void {
  pendingInserts.clear()
  sourceErrorAt.clear()
}

/** 把一段接到草稿后面（隔一个空格）。 */
export function appendDraft(current: string, text: string): string {
  return `${current && !/\s$/.test(current) ? `${current} ` : current}${text} `
}

export function useComposerState(
  id: string,
  defaultModelId: string,
  defaultEffort: string,
  defaultPermissionModeId: string,
  appliedPermissionModeId: string
) {
  const sessionFiles = useSessionFiles()
  const draft = useComposerDraft(id)
  const options = draft?.options
  const state = React.useMemo<ComposerState>(
    () => ({
      modelId: options?.modelId || defaultModelId,
      permissionModeId: restoredPermissionMode(options, appliedPermissionModeId) || defaultPermissionModeId,
      effort: options?.effort || defaultEffort,
    }),
    [options, defaultModelId, defaultEffort, defaultPermissionModeId, appliedPermissionModeId]
  )
  const update = React.useCallback(
    (patch: Partial<ComposerState>) => sessionFiles.setDraftOptions(id, {
      ...patch,
      ...(patch.permissionModeId ? { permissionModePicked: true } : {}),
    }),
    [sessionFiles, id]
  )
  return [state, update] as const
}

export function useComposerDraftSync({
  id,
  composerTargetId,
  compact,
  rootRef,
}: {
  id: string
  composerTargetId: string
  compact?: boolean
  rootRef: React.RefObject<HTMLDivElement | null>
}) {
  const ctx = useWorkbench()
  const sessionFiles = useSessionFiles()
  const [draftRev, setDraftRev] = React.useState(0)

  const handleDraftChange = React.useCallback(
    (nextValue: string) => {
      sessionFiles.setDraftText(id, nextValue)
    },
    [id, sessionFiles]
  )

  const focusComposerEnd = React.useCallback(() => {
    window.requestAnimationFrame(() => {
      const editor = rootRef.current?.querySelector<HTMLElement>(
        '[contenteditable="true"]'
      )
      if (!editor) return
      editor.focus()
      const selection = window.getSelection()
      selection?.selectAllChildren(editor)
      selection?.collapseToEnd()
    })
  }, [rootRef])

  // 输入框里还有没有东西（字或附件）：回退前要先清空，回退的那条才不会盖掉它。
  const hasDraftContent = React.useCallback(() => {
    const draft = sessionFiles.draft(id)
    return Boolean(draft && (draft.text.trim() || draft.attachments.length > 0))
  }, [id, sessionFiles])

  // 回退时把那条消息（文字 + 附件）放回输入框，换掉原来的草稿（restored-attachments.ts）。
  const autoDraft = React.useRef<string | null>(null)
  const draftSignature = React.useCallback(() => {
    const d = sessionFiles.draft(id)
    return JSON.stringify([d?.text, d?.attachments.map((a) => [a.id, a.downloadName])])
  }, [id, sessionFiles])
  const removeAutoDraft = React.useCallback(() => {
    if (autoDraft.current && autoDraft.current === draftSignature()) {
      sessionFiles.clearDraft(id)
      setDraftRev((r) => r + 1)
    }
    autoDraft.current = null
  }, [id, sessionFiles, draftSignature])
  const restoreMessageAndFocus = React.useCallback(
    (message: { text: string; attachments?: AgentConversationFlowEvent["attachments"] }) => {
      void sessionFiles
        .restoreDraft(id, { text: message.text, attachments: composerAttachmentsOf(message.attachments) })
        .then(() => {
          autoDraft.current = draftSignature()
          setDraftRev((r) => r + 1)
          focusComposerEnd()
        })
    },
    [focusComposerEnd, id, sessionFiles, draftSignature]
  )

  React.useEffect(() => {
    if (compact) return
    const targetId = composerTargetId
    mountedComposers.set(targetId, (mountedComposers.get(targetId) ?? 0) + 1)
    const queued = pendingInserts.get(targetId)
    if (queued?.length) {
      pendingInserts.delete(targetId)
      let value = sessionFiles.draft(id)?.text ?? ""
      for (const text of queued) value = appendDraft(value, text)
      sessionFiles.setDraftText(id, value)
      setDraftRev((r) => r + 1)
      focusComposerEnd()
    }
    const off = ctx.on(CONVERSATION_EVENTS.insertIntoComposer, (target, text) => {
      if (target !== targetId || !text) return
      const value = appendDraft(sessionFiles.draft(id)?.text ?? "", text)
      sessionFiles.setDraftText(id, value)
      setDraftRev((r) => r + 1)
      focusComposerEnd()
    })
    return () => {
      off()
      const left = (mountedComposers.get(targetId) ?? 1) - 1
      if (left > 0) mountedComposers.set(targetId, left)
      else mountedComposers.delete(targetId)
    }
  }, [compact, composerTargetId, ctx, focusComposerEnd, id, sessionFiles])

  return {
    draftRev,
    handleDraftChange,
    focusComposerEnd,
    restoreMessageAndFocus,
    removeAutoDraft,
    hasDraftContent,
  }
}

const sourceErrorAt = new Map<string, number>()

function reportSourceError(sourceId: string, err: unknown): void {
  const now = Date.now()
  if (now - (sourceErrorAt.get(sourceId) ?? 0) < 30_000) return
  sourceErrorAt.set(sourceId, now)
  toast.error(t(NS, "composer.sourceFailed", { error: err instanceof Error ? err.message : String(err) }))
}
