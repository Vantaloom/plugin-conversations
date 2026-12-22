// 「新建对话」「新建自定义智能体」的下拉菜单：加号点开，先挑机器（多机互联在时），再挑那台机器上的 agent 运行时
// （ACP 插件在时；Vantaloom 自己永远是第一个），点完就建。能访问的别的机器、文件夹这些，建好以后在输入框上方再选。
// 内容是两条缝：newConversationMenu（默认 = 选机器 ▸ 它的运行时）与 agentRuntimeItems（默认 = 只有 Vantaloom）。

import * as React from "react"

import {
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { type Context, Seam } from "@vantaloom/workbench-kernel"

import { resolveInitialConversationPool } from "../../../builtin.acp/ui/modules/acp/api"
import { MachineMenuLabel, useMachineConnectPage, useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"

import {
  type AgentRuntimeItemsProps,
  CONVERSATION_LIST_SEAMS,
  type NewConversationMenuProps,
  type NewConversationTarget,
} from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { HeaderIconButton, RowHoverButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"

export interface NewConversationMenuPrimitives {
  Item: React.ComponentType<React.ComponentProps<typeof DropdownMenuItem>>
  Separator: React.ComponentType<React.ComponentProps<typeof DropdownMenuSeparator>>
  Sub: React.ComponentType<React.ComponentProps<typeof DropdownMenuSub>>
  SubTrigger: React.ComponentType<React.ComponentProps<typeof DropdownMenuSubTrigger>>
  SubContent: React.ComponentType<React.ComponentProps<typeof DropdownMenuSubContent>>
}

const DROPDOWN_NEW_CONVERSATION_PRIMITIVES: NewConversationMenuPrimitives = {
  Item: DropdownMenuItem,
  Separator: DropdownMenuSeparator,
  Sub: DropdownMenuSub,
  SubTrigger: DropdownMenuSubTrigger,
  SubContent: DropdownMenuSubContent,
}

const CONTEXT_NEW_CONVERSATION_PRIMITIVES: NewConversationMenuPrimitives = {
  Item: ContextMenuItem as NewConversationMenuPrimitives["Item"],
  Separator: ContextMenuSeparator as NewConversationMenuPrimitives["Separator"],
  Sub: ContextMenuSub as NewConversationMenuPrimitives["Sub"],
  SubTrigger: ContextMenuSubTrigger as NewConversationMenuPrimitives["SubTrigger"],
  SubContent: ContextMenuSubContent as NewConversationMenuPrimitives["SubContent"],
}

const NewConversationMenuPrimitivesContext =
  React.createContext<NewConversationMenuPrimitives>(DROPDOWN_NEW_CONVERSATION_PRIMITIVES)

export function useNewConversationMenuPrimitives(): NewConversationMenuPrimitives {
  return React.useContext(NewConversationMenuPrimitivesContext)
}

/** 按选定的智能体目标创建并打开新对话（顶栏「+」与空白处右键菜单共用，杜绝无智能体裸建）。 */
export function pickAndOpenNewConversation(ctx: Context, target: NewConversationTarget): void {
  const pool =
    target.trackMode && target.connectionPoolKey
      ? { trackMode: target.trackMode, connectionPoolKey: target.connectionPoolKey }
      : resolveInitialConversationPool(ctx, target.runtime, target.machine)
  let record
  try {
    record = ctx.conversations.create({
      machine: target.machine,
      runtime: target.runtime,
      runtimeName: target.runtimeName,
      trackMode: pool.trackMode,
      connectionPoolKey: pool.connectionPoolKey,
      launchConfigJson: target.launchConfigJson,
      temporary: target.temporary,
    })
  } catch {
    return
  }
  ctx.shell.navigate(`/conversations/${record.id}`)
  ctx.shell.record(
    "conversations",
    `${target.temporary ? "新建临时会话" : "新建对话"} -> ${target.machineName ?? "本机"} · ${target.runtimeName}`
  )
}

/** 缝 newConversationMenu 的默认实现：能连别的机器时先选机器（离线的灰着），二级菜单是它的运行时；否则直接列本机的。 */
export function DefaultNewConversationMenu({ pick, runtimeItemMenu }: NewConversationMenuProps) {
  const machines = useMachines()
  const multiMachine = useMachineConnectPage() !== undefined
  const { Sub, SubTrigger, SubContent } = useNewConversationMenuPrimitives()
  if (!multiMachine) {
    return <Seam<AgentRuntimeItemsProps> id={CONVERSATION_LIST_SEAMS.agentRuntimeItems} props={{ pick, runtimeItemMenu }} />
  }
  return machines.map((machine) => (
    <Sub key={machine.id}>
      <SubTrigger disabled={!machine.online}>
        <MachineMenuLabel machine={machine} />
      </SubTrigger>
      <SubContent className={MENU_CONTENT_CLASS}>
        <Seam<AgentRuntimeItemsProps>
          id={CONVERSATION_LIST_SEAMS.agentRuntimeItems}
          props={{ pick, runtimeItemMenu, machine: { id: machine.id, name: machine.name, os: machine.os, isSelf: machine.isSelf } }}
        />
      </SubContent>
    </Sub>
  ))
}

/** 缝 agentRuntimeItems 的默认实现：默认不预设任何开箱智能体（当 builtin.acp 停用时提示先启用并自建）。 */
export function DefaultAgentRuntimeItems(_props: AgentRuntimeItemsProps) {
  const _t = useT(NS)
  const { Item: MenuItem } = useNewConversationMenuPrimitives()
  return (
    <MenuItem disabled>
      <span className="text-muted-foreground">{_t("empty.acpDisabledHint")}</span>
    </MenuItem>
  )
}

/** 右键菜单内的「新建对话 ▸ 智能体列表」二级子菜单（使用 ContextMenu 原语，避免 Radix DropdownMenu Context 冲突）。 */
export function NewConversationContextSubMenu({
  icon,
  label,
  onPick,
}: {
  icon?: React.ReactNode
  label: string
  onPick: (target: NewConversationTarget) => void
}) {
  return (
    <ContextMenuSub>
      <ContextMenuSubTrigger>
        {icon}
        <span className="flex-1 truncate">{label}</span>
      </ContextMenuSubTrigger>
      <ContextMenuSubContent className={MENU_CONTENT_CLASS}>
        <NewConversationMenuPrimitivesContext.Provider value={CONTEXT_NEW_CONVERSATION_PRIMITIVES}>
          <Seam<NewConversationMenuProps>
            id={CONVERSATION_LIST_SEAMS.newConversationMenu}
            props={{ pick: onPick }}
          />
        </NewConversationMenuPrimitivesContext.Provider>
      </ContextMenuSubContent>
    </ContextMenuSub>
  )
}

/**
 * 标题行的加号（或别的图标）：点开新建菜单，选定了调 onPick（菜单收起，从智能体项的右键菜单里选的也一样）。
 * runtimeItemMenu：智能体项带右键菜单（插槽 agentRuntimeItemMenu），只有「新建对话」给。
 * trigger：标题行的图标按钮（默认），或行尾悬停才出现的小按钮（工程名右边的「+」）。
 * machine：只列这台机器的智能体（工程模板定了所在机器时）；不给 = 同「新建对话」（缝 newConversationMenu）。
 */
export function NewConversationButton({
  label,
  children,
  onPick,
  runtimeItemMenu,
  trigger = "header",
  machine,
  onOpenChange,
}: {
  label: string
  children: React.ReactNode
  onPick: (target: NewConversationTarget) => void
  runtimeItemMenu?: boolean
  trigger?: "header" | "row"
  machine?: AgentRuntimeItemsProps["machine"]
  /** 菜单开合（浮出的内侧栏里开着菜单时要挽留浮层）。 */
  onOpenChange?: (open: boolean) => void
}) {
  const [open, setOpen] = React.useState(false)
  const changeOpen = React.useCallback(
    (next: boolean) => {
      setOpen(next)
      onOpenChange?.(next)
    },
    [onOpenChange]
  )
  const pick = React.useCallback(
    (target: NewConversationTarget) => {
      changeOpen(false)
      onPick(target)
    },
    [changeOpen, onPick]
  )
  const Trigger = trigger === "row" ? RowHoverButton : HeaderIconButton
  return (
    <DropdownMenu open={open} onOpenChange={changeOpen}>
      <DropdownMenuTrigger asChild>
        <Trigger label={label}>{children}</Trigger>
      </DropdownMenuTrigger>
      <DropdownMenuContent align={trigger === "row" ? "start" : "end"} className={MENU_CONTENT_CLASS}>
        {machine ? (
          <Seam<AgentRuntimeItemsProps> id={CONVERSATION_LIST_SEAMS.agentRuntimeItems} props={{ pick, runtimeItemMenu, machine }} />
        ) : (
          <Seam<NewConversationMenuProps> id={CONVERSATION_LIST_SEAMS.newConversationMenu} props={{ pick, runtimeItemMenu }} />
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
