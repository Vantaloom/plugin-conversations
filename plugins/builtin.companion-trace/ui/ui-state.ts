// 「轨迹」底部详情区的高度（用户拖过就记住）存在后端界面状态 builtin.companion-trace / detailHeight（L73），跟着用户走；
// 以前在本机 localStorage（vtl.v3.trace.detailHeight），连上后端时迁一次。纯模块。

import { parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

export const DETAIL_HEIGHT_KEY = "detailHeight"
export const DETAIL_DEFAULT_HEIGHT = 300
export const DETAIL_MIN_HEIGHT = 120

const LEGACY_HEIGHT = "vtl.v3.trace.detailHeight"

export function decodeDetailHeight(raw: unknown): number {
  return typeof raw === "number" && Number.isFinite(raw) && raw >= DETAIL_MIN_HEIGHT ? raw : DETAIL_DEFAULT_HEIGHT
}

export const TRACE_UI_STATE: UiStateBinding = {
  namespace: "builtin.companion-trace",
  legacy: {
    keys: [LEGACY_HEIGHT],
    read: (get) => {
      const height = parseLegacyJson(get(LEGACY_HEIGHT))
      return typeof height === "number" && Number.isFinite(height) && height >= DETAIL_MIN_HEIGHT ? { [DETAIL_HEIGHT_KEY]: height } : {}
    },
  },
}
