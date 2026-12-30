// 单个工程行（含折叠子树：会话 → 子代理）及工程筛选 / 排序辅助函数。工程里的会话行与会话面板同一个行（缝 conversationRow）、
// 同一套动作；工程名右边悬停出现的按钮（「+」）与「…」/ 右键菜单的项由插件经插槽给（builtin.projects）。

import * as React from "react"
import {
  ChevronDownIcon,
  CopyIcon,
  EllipsisIcon,
  PinIcon,
  PinOffIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { MarqueeText } from "@vantaloom/ui/components/marquee-text"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Slot, useWorkbench } from "@vantaloom/workbench-kernel"
import { compareText } from "@vantaloom/plugin-sdk/shared/collate"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { projectStats, type SidebarConversation, type SidebarProject } from "../modules/conversation-list/contract"

import { conversationRoute } from "./conversation-tree-query"
import {
  CONVERSATION_LIST_SLOTS,
  type ConversationRowActions,
  type ConversationRowAppearance,
  type MenuItemComponent,
  type ProjectContext,
  type ProjectMenuContext,
} from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { conversationTreeNodes } from "./conversation-row"
import { RowHoverButton, TreeList, type TreeNode, useFlyoutRetain, type ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { RowMachine } from "./status-indicators"

/** 工程行折叠箭头的中心 x（按钮左内边距 8 + 图标半宽 8）：工程的主干从这里往下。 */
const PROJECT_TRUNK_X = 16

const PROJECT_FILTERS: Record<
  string,
  (p: SidebarProject, value: string) => boolean
> = {
  origin: (p, v) => (v === "local" ? !p.machine : p.machine === v),
  status: (p, v) => {
    const stats = projectStats(p)
    return v === "approval"
      ? stats.approvals > 0
      : v === "running"
        ? stats.running
        : stats.unread
  },
}

export function passesProjectFilters(
  project: SidebarProject,
  filters: ViewState["filters"]
): boolean {
  return Object.entries(PROJECT_FILTERS).every(([key, test]) => {
    const values = filters[key] ?? []
    return values.length === 0 || values.some((value) => test(project, value))
  })
}

export function sortProjects(projects: SidebarProject[], sort: string): SidebarProject[] {
  const copy = [...projects]
  if (sort === "title")
    copy.sort((a, b) => compareText(a.title, b.title))
  else
    copy.sort((a, b) => projectStats(a).minutesAgo - projectStats(b).minutesAgo)
  return copy
}

const DROPDOWN_PARTS = {
  Item: DropdownMenuItem as MenuItemComponent,
  Separator: DropdownMenuSeparator,
}
const CONTEXT_PARTS = {
  Item: ContextMenuItem as MenuItemComponent,
  Separator: ContextMenuSeparator,
}

/** 工程菜单的内容（··· 与右键共用）：置顶、复制工程名 + 插件贡献的项。 */
function ProjectMenuItems({
  context,
  onTogglePin,
  parts,
}: {
  context: ProjectContext
  onTogglePin?: () => void
  parts: typeof DROPDOWN_PARTS
}) {
  const _t = useT(NS)
  const { Item, Separator } = parts
  const pinned = Boolean(context.project.pinned)
  return (
    <>
      <Item disabled={!onTogglePin} onSelect={onTogglePin}>
        {pinned ? <PinOffIcon /> : <PinIcon />}
        <span className="flex-1">{pinned ? _t("action.unpin") : _t("group.pinned")}</span>
      </Item>
      <Item
        onSelect={() =>
          void copyTextToClipboard(context.project.title).then((ok) =>
            ok ? toast(_t("copy.copiedProjectName")) : toast.error(_t("copy.failed"))
          )
        }
      >
        <CopyIcon />
        <span className="flex-1">{_t("copy.projectName")}</span>
      </Item>
      <Separator />
      <Slot<ProjectMenuContext>
        id={CONVERSATION_LIST_SLOTS.projectMenu}
        context={{ ...context, Item, Separator }}
      />
    </>
  )
}

export function ProjectGroup({
  project,
  open,
  onToggle,
  activeRoute,
  activeConversationId,
  appearance,
  showApprovals,
  revealChildren,
  onTogglePin,
  onOpen,
  actionsFor,
}: {
  project: SidebarProject
  open: boolean
  onToggle: () => void
  activeRoute: string
  /** 主画布正打开的会话（在这个工程里时工程名亮起）。 */
  activeConversationId: string | null
  appearance: ConversationRowAppearance
  showApprovals: boolean
  revealChildren: boolean
  onTogglePin?: () => void
  onOpen: (c: SidebarConversation) => void
  actionsFor: (c: SidebarConversation) => ConversationRowActions
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const retainDropdown = useFlyoutRetain()
  const retainContext = useFlyoutRetain()
  const go = React.useCallback(
    (route: string, what: string) => {
      ctx.shell.navigate(route)
      ctx.shell.record("projects", `${project.title} -> ${what}`)
    },
    [ctx, project.title]
  )
  const context: ProjectContext = { project, go }
  const rowGap = "space-y-0.5"
  const active = React.useMemo(() => {
    if (!activeConversationId) return false
    const walk = (list: SidebarConversation[]): boolean =>
      list.some((c) => c.id === activeConversationId || (c.children ? walk(c.children) : false))
    return walk(project.conversations)
  }, [activeConversationId, project.conversations])

  const nodes: TreeNode[] = conversationTreeNodes({
    items: project.conversations.filter((c) => !c.archived),
    activeRoute,
    routeOf: conversationRoute,
    onOpen,
    actionsFor,
    scope: { kind: "project", projectId: project.id },
    appearance,
    revealChildren,
  })

  const row = (
    <div
      className={cn(
        "group/project relative flex items-center rounded-lg text-body transition-colors data-[state=open]:bg-muted",
        active ? "text-foreground" : "text-foreground/80 hover:text-foreground"
      )}
    >
      <button
        type="button"
        aria-label={open ? _t("project.collapse") : _t("project.expand")}
        onClick={onToggle}
        className="shrink-0 rounded-md p-1 pl-2 text-muted-foreground transition-colors hover:text-foreground"
      >
        <ChevronDownIcon
          className={cn(
            "size-4 transition-transform duration-150",
            !open && "-rotate-90"
          )}
        />
      </button>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="group/title flex min-w-0 flex-1 items-center gap-2 rounded-lg py-1 pr-3 pl-1.5 text-left"
      >
        <MarqueeText className="flex-1 underline decoration-transparent decoration-2 underline-offset-2 transition-[text-decoration-color] duration-150 group-hover/title:decoration-muted-foreground/45">
          {project.title}
        </MarqueeText>
        {appearance.machine && project.machine ? (
          <RowMachine
            id={project.machine}
            className="transition-opacity group-hover/project:opacity-0 group-has-[[aria-expanded=true]]/project:opacity-0"
          />
        ) : null}
        {showApprovals && project.approvalCount ? (
          <Hint label={_t("project.pendingApprovals", { count: project.approvalCount })} side="top">
            <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-micro leading-none font-semibold text-warning-ink transition-opacity group-hover/project:opacity-0 group-has-[[aria-expanded=true]]/project:opacity-0">
              {project.approvalCount}
            </span>
          </Hint>
        ) : null}
      </button>
      <div className="pointer-events-none absolute top-1/2 right-1 flex -translate-y-1/2 items-center gap-0.5 rounded-md bg-background opacity-0 transition-opacity group-hover/project:pointer-events-auto group-hover/project:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100 has-[[aria-expanded=true]]:pointer-events-auto has-[[aria-expanded=true]]:opacity-100">
        <Slot<ProjectContext>
          id={CONVERSATION_LIST_SLOTS.projectActions}
          context={context}
        />
        <DropdownMenu onOpenChange={retainDropdown}>
          <DropdownMenuTrigger asChild>
            <RowHoverButton label={_t("project.menu")}>
              <EllipsisIcon />
            </RowHoverButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" sideOffset={4} className="min-w-44">
            <ProjectMenuItems
              context={context}
              onTogglePin={onTogglePin}
              parts={DROPDOWN_PARTS}
            />
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  )

  const projectNode: TreeNode = {
    key: project.id,
    anchorX: PROJECT_TRUNK_X,
    anchorHalf: 8,
    open,
    children: nodes,
    row: (
      <ContextMenu onOpenChange={retainContext}>
        <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "sidebar.project", id: project.id }} className="min-w-44">
          <ProjectMenuItems
            context={context}
            onTogglePin={onTogglePin}
            parts={CONTEXT_PARTS}
          />
        </ContextMenuContent>
      </ContextMenu>
    ),
  }
  return <TreeList nodes={[projectNode]} gapClassName={rowGap} />
}
