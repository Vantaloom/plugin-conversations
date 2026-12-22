// 自定义智能体：会话面板标题行的「新建自定义智能体」——和「新建对话」同一个菜单（哪台机器 ▸
// 哪个 agent 运行时），选完进主画布的预设页（/agents/new/<机器>/<运行时>，page.tsx），挑一个预设、详情里「应用」才开出会话。
// 预设今天是仿真（mock-presets.ts）。停用这个插件：标题行的按钮和预设页一起撤下。

import type { Context } from "@vantaloom/workbench-kernel"

import { STAGE_VIEWS, type StageViewEntry } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { NewConversationButton } from "../../../builtin.conversations/ui/modules/conversation-list/api"
import { CONVERSATION_LIST_SLOTS } from "../../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"
import { AgentsGlyph } from "../../../builtin.conversations/ui/modules/conversation-list/api"

import { MESSAGES, NS } from "./i18n"
import { PRESET_ROUTE_PREFIX, PresetGalleryPage, presetRoute } from "./page"

export const inject = ["ui", "shell", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.acp"))
  ctx.ui.contributeSlot(CONVERSATION_LIST_SLOTS.conversationsHeaderActions, {
    id: "agent-presets",
    order: 10,
    render: () => (
      <NewConversationButton
        label={t(NS, "action.new")}
        onPick={(target) => {
          ctx.shell.navigate(presetRoute(target.machine, target.runtime))
          ctx.shell.record("agents", `新建自定义智能体 -> ${target.machineName ?? "本机"} · ${target.runtimeName}`)
        }}
      >
        <AgentsGlyph />
      </NewConversationButton>
    ),
  })
  ctx.ui.contribute<StageViewEntry>(STAGE_VIEWS, {
    id: "agent-presets",
    match: (route) => route.startsWith(PRESET_ROUTE_PREFIX),
    render: (route) => <PresetGalleryPage route={route} />,
  })
}
