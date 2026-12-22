// 这个包里没有界面的几个插件：名字和一句话在这里登记，已安装插件页按语言显示。

import type { Context } from "@vantaloom/workbench-kernel"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

const NAMES = {
  "core.harness": {
    zh: { "plugin.name": "工具总线", "plugin.summary": "把各插件的工具交给智能体" },
    en: { "plugin.name": "Tool bus", "plugin.summary": "Hands the tools of all plugins to agents" },
  },
  "core.orchestration": {
    zh: { "plugin.name": "会话调度", "plugin.summary": "会话之间派活与协作" },
    en: { "plugin.name": "Orchestration", "plugin.summary": "Conversations hand work to each other" },
  },
  "builtin.artifacts": {
    zh: { "plugin.name": "产物", "plugin.summary": "智能体交付的文件" },
    en: { "plugin.name": "Artifacts", "plugin.summary": "Files agents deliver" },
  },
}

export function apply(ctx: Context): void {
  for (const [id, messages] of Object.entries(NAMES)) ctx.effect(() => registerMessages(`names:${id}`, messages, id))
}
