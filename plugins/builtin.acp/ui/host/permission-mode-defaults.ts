// 输入框权限档的两件事（L75）：「自动」能不能选；一个会话没自己选过时默认哪一档。纯函数（不引 React）。
//
// 自动：官方订阅档且智能体自带自动模式 → 用它自己的；其余（含官方订阅里没有自带的）→ 宿主的自动审批，插件开着才有。
// 默认：新建会话在启动快照里记下 `permissionModeId`（新建时写「自动」）；草稿里用户自己选过的优先，快照里没有这一项的
// 老会话照旧用全局默认（审批），不批量改。

import type { AcpTrackMode } from "../modules/acp/api"

/** 新建会话写进启动快照的权限档。 */
export const NEW_CONVERSATION_PERMISSION_MODE = "auto"

/** 宿主的自动审批：开着的插件里有谁提供这项能力，「自动」档就能选。 */
export const AUTO_APPROVAL_CAPABILITY = "auto-approval"

export interface AutoModeCapability {
  supportsNativeAutoPermission?: boolean
  supportsHostAutoMode?: boolean
}

export function isAutoModeAvailable(
  trackMode: AcpTrackMode | undefined,
  kind: AutoModeCapability | undefined,
  hostAutoApproval: boolean
): boolean {
  if (trackMode === "official" && kind?.supportsNativeAutoPermission) return true
  return Boolean(kind?.supportsHostAutoMode) && hostAutoApproval
}

/**
 * 这个会话输入框当前的权限档：草稿里用户选过的 > 启动快照里记的 > 全局默认。
 * `explicit` 是草稿里存的（没选过为空），`fallback` 是全局默认（输入框没有草稿时给的那一档）。
 */
export function conversationPermissionMode(
  explicit: string | undefined,
  snapshotMode: string | undefined,
  fallback: string
): string {
  return (explicit ?? "").trim() || (snapshotMode ?? "").trim() || fallback
}
