import { useExpansion } from "./use-expansion"
// 「工程」内侧栏（L58）：
//   标题行：工程 + 插件给的按钮（builtin.projects：新建工程）+「…」视图菜单（排序 / 筛选 / 分组 / 属性可见性，存在后端界面状态）；
//   分组：正在运行（有会话在跑的工程）→ 置顶 → 最近（可再按所在机器分）；
//   每个工程下面是它的会话（会话记录上的 projectId），行与会话面板同一个、同一套动作，子代理跟着它的会话。
// 工程列表来自 builtin.projects（@/plugins/projects/api）；插件停用时没有工程，工程里的会话回到会话面板。

import * as React from "react"
import {
  CheckCheckIcon,
  ClockIcon,
  FoldVerticalIcon,
  LoaderCircleIcon,
  MonitorIcon,
  PinIcon,
  UnfoldVerticalIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { DropdownMenuItem } from "@vantaloom/ui/components/dropdown-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { Slot, useShellState, useWorkbench } from "@vantaloom/workbench-kernel"
import { type ConversationRecord, useConversationList, useConversations } from "../modules/conversation-data/api"
import { useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { useProjectList, useProjectsService } from "../../../builtin.projects/ui/modules/projects/api"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { conversationNeedsInput, projectStats, type SidebarConversation, type SidebarProject } from "../modules/conversation-list/contract"

import { useConversationRowActions } from "./conversation-row-actions"
import { buildSidebarTree } from "./conversation-tree-query"
import {
  CONVERSATION_LIST_SLOTS,
  type MenuItemComponent,
  pickRowAppearance,
  type ProjectsPanelMenuContext,
} from "../modules/conversation-list/extension-points"
import { NS } from "./i18n"
import { openConversation } from "./open-conversation"
import {
  CollapsibleRegion,
  PanelHeaderSeam,
  Section,
  useFlyoutRetain,
  useSavedView,
  ViewMenu,
} from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { passesProjectFilters, ProjectGroup, sortProjects } from "./project-group-row"
import { PROJECT_VIEW, useOriginFilter } from "./view-configs"

const PANEL_MENU_PARTS: ProjectsPanelMenuContext = { Item: ContextMenuItem as MenuItemComponent }

/** 路由上打开的会话（/conversations/<id>）。 */
function routeConversationId(route: string): string | null {
  const m = /^\/conversations\/([^/]+)/.exec(route)
  return m ? decodeURIComponent(m[1]!) : null
}

export function ProjectsInnerPanel() {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const conversations = useConversations()
  const records = useConversationList()
  const projectList = useProjectList()
  const projectsService = useProjectsService()
  const shell = useShellState()
  const [openIds, setOpenIds] = useExpansion("projects")
  const [view, setView] = useSavedView(PROJECT_VIEW)
  const viewConfig = useOriginFilter(PROJECT_VIEW)
  const machines = useMachines()
  const rowAppearance = pickRowAppearance(view.appearance)
  const retainBlank = useFlyoutRetain()
  const actionsFor = useConversationRowActions()

  const projects = React.useMemo<SidebarProject[]>(() => {
    const byProject = new Map<string, ConversationRecord[]>()
    for (const r of records) {
      if (!r.projectId) continue
      const list = byProject.get(r.projectId)
      if (list) list.push(r)
      else byProject.set(r.projectId, [r])
    }
    return projectList.map((p) => {
      const own = byProject.get(p.id) ?? []
      return {
        id: p.id,
        title: p.title,
        pinned: p.pinned,
        machine: p.template.machineId || undefined,
        approvalCount: own.filter((r) => !r.archived && conversationNeedsInput(r)).length,
        conversations: buildSidebarTree(own, undefined, { kind: "project", projectId: p.id }),
      }
    })
  }, [projectList, records])

  const unreadIds = React.useMemo(() => {
    const live = new Set(projectList.map((p) => p.id))
    return records.filter((r) => r.unread && r.projectId && live.has(r.projectId)).map((r) => r.id)
  }, [projectList, records])
  const hasUnread = unreadIds.length > 0

  const markAllProjectsRead = React.useCallback(() => {
    for (const id of unreadIds) conversations.update(id, { unread: false })
    ctx.shell.record("projects", "全部标为已读")
  }, [conversations, ctx.shell, unreadIds])

  const toggleProject = (id: string) =>
    setOpenIds((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })

  const open = React.useCallback((c: SidebarConversation) => void openConversation(ctx, c), [ctx])
  const activeConversationId = routeConversationId(shell.currentRoute)
  // 打开的会话在哪个工程里，那个工程就展开（例如刚用工程名右边的「+」建好的会话）。
  const activeProjectId = React.useMemo(
    () => (activeConversationId ? records.find((r) => r.id === activeConversationId)?.projectId : undefined),
    [activeConversationId, records]
  )
  const previousProject = React.useRef<string | undefined>(undefined)
  React.useEffect(() => {
    const previous = previousProject.current
    previousProject.current = activeProjectId
    if (!activeProjectId || previous === undefined) return
    setOpenIds((prev) => (prev.has(activeProjectId) ? prev : new Set(prev).add(activeProjectId)))
  }, [activeProjectId])

  const visible = sortProjects(
    projects.filter((p) => passesProjectFilters(p, view.filters)),
    view.sort
  )
  const running = visible.filter((p) => projectStats(p).running)
  const pinned = visible.filter((p) => p.pinned && !projectStats(p).running)
  const rest = visible.filter((p) => !p.pinned && !projectStats(p).running)
  const restGroups =
    view.group === "machine"
      ? [
          {
            key: "local",
            label: _t("machine.local"),
            items: rest.filter((p) => !p.machine),
          },
          ...machines
            .filter((m) => !m.isSelf)
            .map((m) => ({
              key: m.id,
              label: m.online ? m.name : _t("machine.offline", { name: m.name }),
              items: rest.filter((p) => p.machine === m.id),
            })),
        ].filter((g) => g.items.length > 0)
      : [{ key: "recent", label: _t("group.recent"), items: rest }]
  const gap = "space-y-0.5"

  const renderProject = (project: SidebarProject) => (
    <ProjectGroup
      key={project.id}
      project={project}
      open={openIds.has(project.id)}
      onToggle={() => toggleProject(project.id)}
      activeRoute={shell.currentRoute}
      activeConversationId={activeConversationId}
      appearance={rowAppearance}
      showApprovals={view.appearance.approvals ?? true}
      revealChildren={view.revealChildren}
      onOpen={open}
      actionsFor={actionsFor}
      onTogglePin={
        projectsService
          ? () =>
              void projectsService
                .update(project.id, { pinned: !project.pinned })
                .catch((err: unknown) => toast.error(err instanceof Error ? err.message : String(err)))
          : undefined
      }
    />
  )

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PanelHeaderSeam title={_t("panel.projects")}>
        <Slot id={CONVERSATION_LIST_SLOTS.projectsHeaderActions} />
        <ViewMenu
          config={viewConfig}
          view={view}
          onChange={setView}
          actionsSlot={CONVERSATION_LIST_SLOTS.projectsViewMenu}
        >
          <DropdownMenuItem
            disabled={visible.length === 0}
            onSelect={() => setOpenIds(new Set(visible.map((p) => p.id)))}
          >
            <UnfoldVerticalIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.expandAll")}</span>
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={openIds.size === 0}
            onSelect={() => setOpenIds(new Set())}
          >
            <FoldVerticalIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.collapseAll")}</span>
          </DropdownMenuItem>
          <DropdownMenuItem disabled={!hasUnread} onSelect={markAllProjectsRead}>
            <CheckCheckIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.markAllRead")}</span>
          </DropdownMenuItem>
        </ViewMenu>
      </PanelHeaderSeam>

      <ContextMenu onOpenChange={retainBlank}>
        <ContextMenuTrigger asChild>
          <div className="vtl-scrollbar-hidden min-h-0 flex-1 overflow-y-auto pr-1">
            {visible.length === 0 ? (
              <EmptyState
                compact
                description={projects.length > 0 ? _t("empty.noMatchingProjects") : _t("empty.noProjects")}
                className="min-h-40"
              />
            ) : (
              <>
                <CollapsibleRegion open={running.length > 0}>
                  <Section icon={<LoaderCircleIcon />} label={_t("group.running")} count={running.length}>
                    <div className={gap}>
                      <ChunkedRows items={running} render={renderProject} className={gap} rowEstimate={32} />
                    </div>
                  </Section>
                </CollapsibleRegion>
                <CollapsibleRegion open={pinned.length > 0}>
                  <Section icon={<PinIcon />} label={_t("group.pinned")} count={pinned.length}>
                    <div className={gap}>
                      <ChunkedRows items={pinned} render={renderProject} className={gap} rowEstimate={32} />
                    </div>
                  </Section>
                </CollapsibleRegion>
                {restGroups.map((group) => (
                  <Section
                    key={group.key}
                    icon={view.group === "machine" ? <MonitorIcon /> : <ClockIcon />}
                    label={group.label}
                    count={group.items.length}
                  >
                    <div className={gap}>
                      <ChunkedRows items={group.items} render={renderProject} className={gap} rowEstimate={32} />
                    </div>
                  </Section>
                ))}
              </>
            )}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "sidebar.projects" }} className={MENU_CONTENT_CLASS}>
          <Slot<ProjectsPanelMenuContext> id={CONVERSATION_LIST_SLOTS.projectsPanelMenu} context={PANEL_MENU_PARTS} />
          {projectsService ? <ContextMenuSeparator /> : null}
          <ContextMenuItem
            disabled={projects.length === 0}
            onSelect={() => setOpenIds(new Set(projects.map((p) => p.id)))}
          >
            <UnfoldVerticalIcon />
            {_t("action.expandAll")}
          </ContextMenuItem>
          <ContextMenuItem
            disabled={openIds.size === 0}
            onSelect={() => setOpenIds(new Set())}
          >
            <FoldVerticalIcon />
            {_t("action.collapseAll")}
          </ContextMenuItem>
          <ContextMenuItem disabled={!hasUnread} onSelect={markAllProjectsRead}>
            <CheckCheckIcon />
            {_t("action.markAllRead")}
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    </div>
  )
}
