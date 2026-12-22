// 收件箱的已读与静音存在后端界面状态 builtin.inbox（L73），跟着用户走：
//   · read：已读的条目 id（最多 MAX_READ_IDS 条）；
//   · muted：静音的会话 id。
// 以前在本机 localStorage（vtl.inbox.read / vtl.inbox.muted），连上后端时迁一次。纯模块。

import { decodeStringList, definedEntries, parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

export const INBOX_READ_KEY = "read"
export const INBOX_MUTED_KEY = "muted"

const LEGACY_READ = "vtl.inbox.read"
const LEGACY_MUTED = "vtl.inbox.muted"

export const INBOX_UI_STATE: UiStateBinding = {
  namespace: "builtin.inbox",
  legacy: {
    keys: [LEGACY_READ, LEGACY_MUTED],
    read: (get) => {
      const read = parseLegacyJson(get(LEGACY_READ))
      const muted = parseLegacyJson(get(LEGACY_MUTED))
      return definedEntries({
        [INBOX_READ_KEY]: read === undefined ? undefined : decodeStringList(read),
        [INBOX_MUTED_KEY]: muted === undefined ? undefined : decodeStringList(muted),
      })
    },
  },
}
