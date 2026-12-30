// 新建对话菜单（缝 sidebar.new-conversation.runtimes）：
//   · 默认不再预设任何开箱智能体（vantaloom / claude-code / codex / antigravity 均仅作为底层适配器存在）；
//   · 仅展示用户亲手新建并命名的自定义智能体，并在底部提供一键跳转至「ACP 运行时」新建/管理智能体；
//   · 「新建对话」的菜单里智能体项可以右键（插槽 sidebar.new-conversation.runtime-item-menu，例如「新建临时会话」）。

import { PlusIcon, Settings2Icon } from "lucide-react"
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { Slot, useSlotCount, useWorkbench } from "@vantaloom/workbench-kernel"

import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { useNewConversationMenuPrimitives } from "../../../builtin.conversations/ui/modules/conversation-list/api"
import {
  type AgentRuntimeItemMenuContext,
  type AgentRuntimeItemsProps,
  CONVERSATION_LIST_SLOTS,
  type NewConversationTarget,
} from "../../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"

import {
  buildConversationLaunchSnapshot,
  resolveInitialConversationPool,
  RuntimeBrandIcon,
  serializeConversationLaunchSnapshot,
  useAgentRuntimeList,
} from "../modules/acp/api"
import { NS } from "./i18n"

export function AcpRuntimeItems({ machine, pick, runtimeItemMenu }: AgentRuntimeItemsProps) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const { Item: MenuItem, Separator: MenuSeparator } = useNewConversationMenuPrimitives()
  const runtimes = useAgentRuntimeList(machine)
  const itemMenus = useSlotCount(CONVERSATION_LIST_SLOTS.agentRuntimeItemMenu)
  const customAgents = runtimes.filter(
    (runtime) => Boolean(runtime.isDerivedProfile || runtime.isCustomClient) && runtime.installed
  )

  if (customAgents.length === 0) {
    return (
      <>
        <div className="px-2.5 py-1.5 text-caption text-muted-foreground">
          {_t("newMenu.emptyHint")}
        </div>
        <MenuItem
          onSelect={() => {
            ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, "acp")
          }}
        >
          <PlusIcon className="size-4 text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate">{_t("newMenu.createFirstAgent")}</span>
        </MenuItem>
      </>
    )
  }

  const remoteMachine = machine && !machine.isSelf ? machine : undefined
  const targetFor = (runtime: (typeof customAgents)[number]): NewConversationTarget => {
    const nodeId = remoteMachine?.id ?? machine?.id
    const pool = resolveInitialConversationPool(ctx, runtime.id, nodeId)
    const launchConfigJson = serializeConversationLaunchSnapshot(
      buildConversationLaunchSnapshot(ctx, runtime.id, nodeId, pool.trackMode)
    )
    return {
      runtime: runtime.id,
      runtimeName: runtime.name,
      trackMode: pool.trackMode,
      connectionPoolKey: pool.connectionPoolKey,
      launchConfigJson,
      ...(remoteMachine ? { machine: remoteMachine.id, machineName: remoteMachine.name } : {}),
    }
  }
  const item = (runtime: (typeof customAgents)[number]) => (
    <MenuItem key={runtime.id} onSelect={() => pick(targetFor(runtime))}>
      <RuntimeBrandIcon
        runtimeId={runtime.id}
        baseRuntimeId={runtime.baseRuntimeId}
        iconKey={runtime.iconKey}
        customIconUrl={runtime.customIconUrl}
      />
      <span className="min-w-0 flex-1 truncate">{runtime.name}</span>
    </MenuItem>
  )

  return (
    <>
      {customAgents.map((runtime) =>
        runtimeItemMenu && itemMenus > 0 ? (
          <ContextMenu key={runtime.id}>
            <ContextMenuTrigger asChild>{item(runtime)}</ContextMenuTrigger>
            <ContextMenuContent menuTarget={{ kind: "conversations.runtime", id: runtime.id, scope: machine?.id }} className={MENU_CONTENT_CLASS}>
              <Slot<AgentRuntimeItemMenuContext>
                id={CONVERSATION_LIST_SLOTS.agentRuntimeItemMenu}
                context={{
                  runtimeId: runtime.id,
                  runtimeName: runtime.name,
                  machine: remoteMachine,
                  pick: (extra) => pick({ ...targetFor(runtime), ...extra }),
                  Item: ContextMenuItem,
                }}
              />
            </ContextMenuContent>
          </ContextMenu>
        ) : (
          item(runtime)
        )
      )}
      <MenuSeparator />
      <MenuItem
        onSelect={() => {
          ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, "acp")
        }}
      >
        <Settings2Icon className="size-4 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate text-muted-foreground">
          {_t("newMenu.manageAgents")}
        </span>
      </MenuItem>
    </>
  )
}
