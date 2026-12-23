// 会话文件夹（builtin.session-files）：每个会话一个文件夹（后端同名插件）。这里提供 sessionFiles 服务——输入框附件的
// 分块上传（进度、取消即删）、输入框草稿随打随存（文字、附件、选项）。存储用量在「存储」插件（storage.usage.session-files）。

import { FileSlidersIcon, FolderArchiveIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { SETTINGS_DIALOG_IDS, SETTINGS_PAGE_GROUPS, settingsPagesList, type SettingsPageEntry } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { SESSION_FILES_SERVICE } from "./modules/session-files/api"
import { MESSAGES, NS } from "./i18n"
import { SnapshotRulesPage } from "./rules-page"
import { SessionFilesServiceImpl } from "./service/session-files-service"

export const inject = ["ui", "backend", "conversations"]
export const provides = [SESSION_FILES_SERVICE]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.session-files"))
  new SessionFilesServiceImpl(ctx)
  // 快照规则（哪些文件进命令快照与 diff）设置页。
  const rulesPage: SettingsPageEntry = {
    id: "snapshot-rules",
    group: SETTINGS_PAGE_GROUPS.resources,
    order: 81,
    label: () => t(NS, "rules.title"),
    icon: FileSlidersIcon,
    description: () => t(NS, "rules.description"),
    mode: "scroll",
    render: () => <SnapshotRulesPage />,
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), rulesPage)
}
