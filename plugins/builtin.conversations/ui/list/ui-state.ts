// 会话 / 工程面板「…」视图（排序、筛选、外观、来源、标签）存在后端界面状态 core.sidebar（L73），跟着用户走。
// 以前在本机 localStorage，连上后端时迁一次（原样搬过去，读的时候按当前配置整理，见 plugins/sidebar/view-storage.ts 的 sanitizeView）。

import { definedEntries, parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

export const CONVERSATIONS_VIEW_KEY = "conversationsView"
export const PROJECTS_VIEW_KEY = "projectsView"

const LEGACY_CONVERSATIONS = "vtl.v3.conversations.view"
const LEGACY_PROJECTS = "vtl.v3.projects.view"

export const CONVERSATION_LIST_UI_STATE: UiStateBinding = {
  // 面板从 core.sidebar 里分出来之前就存在这个名字下，不改：改了用户存的筛选就没了。
  namespace: "core.sidebar",
  legacy: {
    keys: [LEGACY_CONVERSATIONS, LEGACY_PROJECTS],
    read: (get) =>
      definedEntries({
        [CONVERSATIONS_VIEW_KEY]: parseLegacyJson(get(LEGACY_CONVERSATIONS)),
        [PROJECTS_VIEW_KEY]: parseLegacyJson(get(LEGACY_PROJECTS)),
      }),
  },
}
