// 工程插件的弹窗开着哪个（只在这个插件里）：新建工程、工程设置（哪个工程、哪一页）、删工程。

import * as React from "react"

export type ProjectDialog =
  | { kind: "create" }
  | { kind: "settings"; projectId: string; section: string | null }
  | { kind: "delete"; projectId: string }
  | null

let state: ProjectDialog = null
/** 最后一次打开设置的工程：设置窗退场动画期间还要它。 */
let lastSettingsProject: string | null = null
const listeners = new Set<() => void>()

function set(next: ProjectDialog): void {
  state = next
  if (next?.kind === "settings") lastSettingsProject = next.projectId
  for (const fn of [...listeners]) fn()
}

export function openCreateProject(): void {
  set({ kind: "create" })
}

export function openProjectSettings(projectId: string, section: string | null = null): void {
  set({ kind: "settings", projectId, section })
}

export function setProjectSettingsSection(section: string): void {
  if (state?.kind === "settings" && state.section !== section) set({ ...state, section })
}

export function openDeleteProject(projectId: string): void {
  set({ kind: "delete", projectId })
}

export function closeProjectDialogs(): void {
  if (state) set(null)
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useProjectDialog(): ProjectDialog {
  return React.useSyncExternalStore(subscribe, () => state, () => null)
}

export function lastSettingsProjectId(): string | null {
  return lastSettingsProject
}
