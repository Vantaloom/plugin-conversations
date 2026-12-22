// 工程（builtin.projects，与同名后端插件一对，L58）：
//   · 工程数据服务 `projects`（工程列表跟后端主题 projects.list 走）——侧栏的工程面板经 api.ts 读它；
//   · 工程面板标题行与空白处右键的「新建工程」（插槽 sidebar.projects.header-actions / sidebar.projects.panel-menu）；
//   · 工程名右边的「+」：选智能体，选完按工程模板建好会话并打开（插槽 sidebar.project.actions）；
//   · 工程「…」/ 右键里的「工程设置」「删除工程」（插槽 sidebar.project.menu）；
//   · 弹窗：新建工程、工程设置窗、删工程三选一（插槽 stage.overlay）。
// 共享文件夹、会话名册、工具都在后端插件里；这个插件停用 = 工程列表为空、工程里的会话回到会话面板。

import { FolderKanbanIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { SHELL_SLOTS } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import {
  CONVERSATION_LIST_SLOTS,
  type ProjectContext,
  type ProjectMenuContext,
  type ProjectsPanelMenuContext,
} from "../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { closeProjectDialogs } from "./dialog-store"
import { MESSAGES, NS } from "./i18n"
import {
  DeleteProjectMenuItem,
  NewProjectHeaderButton,
  NewProjectMenuItem,
  NewSessionInProjectButton,
  ProjectSettingsMenuItem,
} from "./project-actions"
import { ProjectDialogs } from "./project-dialogs"
import { ProjectsStore } from "./projects-store"

const PLUGIN_ID = "builtin.projects"

export const inject = ["ui", "shell", "backend", "conversations", "machines"]
export const provides = ["projects"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, PLUGIN_ID))
  new ProjectsStore(ctx)
  // 插件停用时弹窗跟着关。
  ctx.effect(() => () => closeProjectDialogs())

  ctx.ui.contributeSlot(CONVERSATION_LIST_SLOTS.projectsHeaderActions, {
    id: "new-project",
    order: 10,
    render: () => <NewProjectHeaderButton />,
  })
  ctx.ui.contributeSlot<ProjectsPanelMenuContext>(CONVERSATION_LIST_SLOTS.projectsPanelMenu, {
    id: "new-project",
    order: 10,
    render: (menuCtx) => <NewProjectMenuItem {...menuCtx} />,
  })
  ctx.ui.contributeSlot<ProjectContext>(CONVERSATION_LIST_SLOTS.projectActions, {
    id: "new-session",
    order: 20,
    render: (projectCtx) => <NewSessionInProjectButton {...projectCtx} />,
  })
  ctx.ui.contributeSlot<ProjectMenuContext>(CONVERSATION_LIST_SLOTS.projectMenu, {
    id: "project-settings",
    order: 30,
    render: (menuCtx) => <ProjectSettingsMenuItem {...menuCtx} />,
  })
  ctx.ui.contributeSlot<ProjectMenuContext>(CONVERSATION_LIST_SLOTS.projectMenu, {
    id: "delete-project",
    order: 100,
    render: (menuCtx) => <DeleteProjectMenuItem {...menuCtx} />,
  })
  ctx.ui.contributeSlot(SHELL_SLOTS.stageOverlay, {
    id: "projects.dialogs",
    order: 36,
    render: () => <ProjectDialogs />,
  })
}
