// ACP 运行时统筹插件（builtin.acp）：
//   · 提供 `agentRuntimes` 服务、新建对话智能体菜单、输入框模型门控与「定制与扩展 → ACP 运行时」统筹页；
//   · 本插件保持完全厂商中立；各具体智能体（Vantaloom / Claude Code / Codex / Antigravity 等）由独立前端插件
//     `plugins/acp-*` 经 `ACP_AGENT_KINDS` 扩展点自行登记。

import { BotIcon, DatabaseIcon, GitForkIcon, SlidersHorizontalIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import type { AgentInputComposerProps } from "../../../builtin.conversations/ui/modules/composer/api"
import {
  CONVERSATION_LISTS,
  CONVERSATION_SEAMS,
  SESSION_SECTIONS,
  type ComposerCommandSource,
  type SessionActionEntry,
} from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import {
  CONVERSATION_SETTINGS_PAGES,
  type ConversationSettingsPageEntry,
} from "../../../builtin.conversations/ui/modules/conversation-settings/extension-points"
import {
  SETTINGS_DIALOG_IDS,
  SETTINGS_PAGE_GROUPS,
  settingsPagesList,
  type SettingsPageEntry,
} from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { SHELL_SLOTS } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import {
  type AgentRuntimeItemsProps,
  CONVERSATION_LIST_SEAMS,
  CONVERSATION_LIST_SLOTS,
  type ConversationMenuContext,
} from "../../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { registerMessages, t, useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { agentCommandSource } from "./agent-command-source"
import { AGENT_RUNTIMES_SERVICE, useAgentRuntimes } from "../modules/acp/api"
import { wrapAcpComposer } from "./composer-bridge"
import { ForkConversationDialogHost } from "./fork-conversation-dialog"
import { MESSAGES as FORK_MESSAGES, NS as FORK_NS } from "./fork-dialog/i18n"
import { MESSAGES, NS } from "./i18n"
import { AdapterMountPage } from "./launch-params/adapter-mount-page"
import { EffectiveParamsPage } from "./launch-params/effective-params-page"
import { MESSAGES as IMPORT_SESSIONS_MESSAGES, NS as IMPORT_SESSIONS_NS } from "./import-sessions/i18n"
import { MESSAGES as LAUNCH_PARAMS_MESSAGES, NS as LAUNCH_PARAMS_NS } from "./launch-params/i18n"
import { AcpRuntimeItems } from "./runtime-items"
import { AGENT_PLUGIN_KIT_SERVICE, AgentPluginKitService } from "./service/agent-plugin-kit-service"
import { LiveAgentRuntimesService } from "./service/agent-runtimes-service"
import { SessionDataPage } from "./session-data-page"
import { AcpSettingsPage } from "./settings-page"

function ForkConversationMenuSlot({ conversation, Item, Separator }: ConversationMenuContext) {
  const _t = useT(NS)
  const service = useAgentRuntimes()
  const disabled =
    conversation.forkStatus === "running" ||
    conversation.forkStatus === "failed" ||
    conversation.forkStatus === "corrupted"
  return (
    <>
      <Item
        disabled={disabled}
        onSelect={() => {
          if (!disabled) {
            service?.openForkDialog?.(conversation.id)
          }
        }}
      >
        <GitForkIcon />
        <span className="flex-1">{_t("fork.menuItem")}</span>
      </Item>
      <Separator />
    </>
  )
}

export const inject = ["ui", "backend", "conversations", "machines"]
export const provides = [AGENT_RUNTIMES_SERVICE, AGENT_PLUGIN_KIT_SERVICE]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.acp"))
  ctx.effect(() => registerMessages(FORK_NS, FORK_MESSAGES, "builtin.acp"))
  ctx.effect(() => registerMessages(LAUNCH_PARAMS_NS, LAUNCH_PARAMS_MESSAGES, "builtin.acp"))
  ctx.effect(() => registerMessages(IMPORT_SESSIONS_NS, IMPORT_SESSIONS_MESSAGES, "builtin.acp"))
  new LiveAgentRuntimesService(ctx)
  new AgentPluginKitService(ctx)
  ctx.ui.override<AgentRuntimeItemsProps>(CONVERSATION_LIST_SEAMS.agentRuntimeItems, AcpRuntimeItems)
  ctx.ui.wrap<AgentInputComposerProps>(CONVERSATION_SEAMS.composer, wrapAcpComposer)
  ctx.ui.contributeSlot<ConversationMenuContext>(CONVERSATION_LIST_SLOTS.conversationMenu, {
    id: "acp.fork-conversation-menu",
    order: 5,
    render: (menuCtx) => <ForkConversationMenuSlot {...menuCtx} />,
  })
  ctx.ui.contribute<ConversationSettingsPageEntry>(CONVERSATION_SETTINGS_PAGES, {
    id: "effective-params",
    group: "main",
    order: 10,
    label: () => t(LAUNCH_PARAMS_NS, "nav.effectiveParams"),
    icon: SlidersHorizontalIcon,
    description: () => t(LAUNCH_PARAMS_NS, "nav.effectiveParamsDesc"),
    render: ({ conversationId }) => <EffectiveParamsPage conversationId={conversationId} />,
  })
  ctx.ui.contribute<ConversationSettingsPageEntry>(CONVERSATION_SETTINGS_PAGES, {
    id: "acp-runtime",
    group: "main",
    order: 20,
    label: () => t(LAUNCH_PARAMS_NS, "nav.acpRuntime"),
    icon: BotIcon,
    description: () => t(LAUNCH_PARAMS_NS, "nav.acpRuntimeDesc"),
    render: ({ conversationId }) => <AdapterMountPage conversationId={conversationId} />,
  })
  ctx.ui.contribute<ConversationSettingsPageEntry>(CONVERSATION_SETTINGS_PAGES, {
    id: "session-data",
    order: 10,
    label: () => t(NS, "sessionData.title"),
    icon: DatabaseIcon,
    description: () => t(NS, "sessionData.description"),
    render: ({ conversationId }) => <SessionDataPage conversationId={conversationId} />,
  })
  ctx.ui.contribute<ComposerCommandSource>(CONVERSATION_LISTS.commandSources, agentCommandSource(ctx))
  ctx.ui.contribute<SessionActionEntry>(CONVERSATION_LISTS.sessionActions, {
    id: "fork",
    section: SESSION_SECTIONS.more,
    order: 10,
    label: t(NS, "fork.menuItem"),
    icon: <GitForkIcon />,
    disabled: (c) =>
      Boolean(c.snapshot.record.forkStatus) ||
      ((c.snapshot.totalRounds ?? 0) === 0 && c.snapshot.events.length === 0),
    run: (c) => ctx.agentRuntimes.openForkDialog?.(c.snapshot.record.id),
  })
  ctx.ui.contributeSlot(SHELL_SLOTS.stageOverlay, {
    id: "acp.fork-conversation-dialog-host",
    order: 30,
    render: () => <ForkConversationDialogHost />,
  })

  const acpPageSpec: SettingsPageEntry = {
    id: "acp",
    group: "extensions",
    order: 15,
    label: () => t(NS, "plugin.name"),
    icon: BotIcon,
    description: () => t(NS, "settings.description"),
    mode: "scroll",
    render: () => <AcpSettingsPage />,
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.extensions), acpPageSpec)
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), {
    ...acpPageSpec,
    group: SETTINGS_PAGE_GROUPS.agent,
    requiresPin: true,
  })
}
