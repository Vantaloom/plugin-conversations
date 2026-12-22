// 输入框插件扩展点：拖拽引用 token 落点属性与 WorkbenchDragPayload 载荷扩展。

import type { WorkbenchDropHit } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"

export const COMPOSER_DROP_ATTR = "data-vtl-drop-composer"
export const COMPOSER_DROP_TARGET_ID = "composer"

export interface ComposerDropData {
  composerId: string
}

export function isComposerDropHit(hit: WorkbenchDropHit, composerId: string): boolean {
  if (hit.targetId !== COMPOSER_DROP_TARGET_ID) return false
  const data = hit.data as ComposerDropData | null
  return Boolean(data && data.composerId === composerId)
}

declare module "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points" {
  interface WorkbenchDragPayload {
    /** 若提供，拖入输入框时插入此 token。 */
    composerToken?: string
  }
}
