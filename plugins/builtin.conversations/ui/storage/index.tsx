// 存储（builtin.storage）：「设置 → 存储」页。数据来自后端设置插件的存储汇总——它找到全部 storage.usage.* 提供方
// （会话记录、会话文件夹、智能体运行目录、浏览器…）逐个询问，再把没人认领的顶层目录按名字补上（L53）。

import { HardDriveIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { SETTINGS_DIALOG_IDS, SETTINGS_PAGE_GROUPS, settingsPagesList, type SettingsPageEntry } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { StorageClient } from "./storage-client"
import { StoragePage } from "./storage-page"

export const inject = ["ui", "backend", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  const client = new StorageClient(ctx)
  const page: SettingsPageEntry = {
    id: "storage",
    group: SETTINGS_PAGE_GROUPS.resources,
    order: 80,
    label: () => t(NS, "page.title"),
    icon: HardDriveIcon,
    description: () => t(NS, "page.description"),
    mode: "scroll",
    render: () => <StoragePage client={client} />,
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), page)
}
