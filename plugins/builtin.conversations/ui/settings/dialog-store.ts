// 会话设置弹窗开着没有、开的是哪个会话、翻到哪一页（只在这个插件里）。别的插件经 CONVERSATION_SETTINGS_EVENTS 开 / 关它。

import * as React from "react"

import type { ConversationSettingsSectionId } from "../modules/conversation-settings/api"

interface DialogState {
  open: boolean
  conversationId: string | null
  /** null = 左栏第一页。 */
  section: ConversationSettingsSectionId | null
}

let dialogState: DialogState = {
  open: false,
  conversationId: null,
  section: null,
}

const listeners = new Set<() => void>()

function emit(): void {
  for (const fn of listeners) fn()
}

/** 打开某个会话的设置；不给 section 就停在左栏第一页。 */
export function openConversationSettings(
  conversationId: string,
  section: ConversationSettingsSectionId | null = null
): void {
  const cleanId = conversationId.trim()
  if (!cleanId) return
  dialogState = {
    open: true,
    conversationId: cleanId,
    section,
  }
  emit()
}

export function setConversationSettingsSection(section: ConversationSettingsSectionId): void {
  if (dialogState.section === section) return
  dialogState = { ...dialogState, section }
  emit()
}

export function closeConversationSettings(): void {
  if (!dialogState.open) return
  dialogState = { ...dialogState, open: false }
  emit()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function getSnapshot(): DialogState {
  return dialogState
}

export function useConversationSettingsDialogState(): DialogState {
  return React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}
