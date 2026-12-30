// 工程插件挂到侧栏工程面板上的几块：标题行的「新建工程」、空白处右键里的「新建工程」、工程名右边的「+」（先选智能体，
// 选完按工程模板建好、打开）、工程「…」/ 右键里的「工程设置」「删除工程」。

import * as React from "react"
import { PlusIcon, Settings2Icon, Trash2Icon } from "lucide-react"

import { toast } from "@vantaloom/ui/components/sonner"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { resolveInitialConversationPool } from "../../builtin.acp/ui/modules/acp/api"
import { useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { HeaderIconButton, useFlyoutRetain } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { NewConversationButton } from "../../builtin.conversations/ui/modules/conversation-list/api"
import type {
  NewConversationTarget,
  ProjectContext,
  ProjectMenuContext,
  ProjectsPanelMenuContext,
} from "../../builtin.conversations/ui/modules/conversation-list/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { useProjectsService } from "./modules/projects/api"
import { openCreateProject, openDeleteProject, openProjectSettings } from "./dialog-store"
import { NS } from "./i18n"
import { projectSessionOptions } from "./project-sessions"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** 工程面板标题行：新建工程。 */
export function NewProjectHeaderButton() {
  const _t = useT(NS)
  return (
    <HeaderIconButton label={_t("action.newProject")} onClick={openCreateProject}>
      <PlusIcon />
    </HeaderIconButton>
  )
}

/** 工程面板空白处右键：新建工程。 */
export function NewProjectMenuItem({ Item }: ProjectsPanelMenuContext) {
  const _t = useT(NS)
  return (
    <Item onSelect={openCreateProject}>
      <PlusIcon />
      <span className="flex-1">{_t("action.newProject")}</span>
    </Item>
  )
}

/** 工程名右边的「+」：选智能体（模板定了所在机器就列那台的），选完按模板建会话并打开。 */
export function NewSessionInProjectButton({ project }: ProjectContext) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const service = useProjectsService()
  const machines = useMachines()
  const retain = useFlyoutRetain()
  const record = service?.get(project.id)
  const machineId = record?.template.machineId ?? ""
  const machine = React.useMemo(() => {
    if (!machineId) return undefined
    const norm = (id?: string) =>
      ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(id) : (id?.trim() || "local")
    const targetId = norm(machineId)
    if (targetId === "local") return undefined
    const m = machines.find((x) => norm(x.id) === targetId || x.canonicalId === targetId)
    if (m?.isSelf) return undefined
    if (!m?.online) return null
    return { id: m.id, name: m.name, os: m.os, isSelf: m.isSelf }
  }, [ctx.backend, machineId, machines])
  const onPick = React.useCallback(
    (target: NewConversationTarget) => {
      const current = service?.get(project.id)
      if (!current) return
      const norm = (id?: string) =>
        ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(id) : (id?.trim() || "local")
      const snapCanonical = ctx.backend?.getConnectionSnapshot?.().canonicalNodeId?.trim()
      const selfMachineId = machines.find((m) => m.isSelf && m.id && m.id !== "local")?.id?.trim()
      const localCanonicalNodeId =
        snapCanonical && snapCanonical !== "local" ? snapCanonical : selfMachineId || undefined
      const pool =
        target.trackMode && target.connectionPoolKey
          ? { trackMode: target.trackMode, connectionPoolKey: target.connectionPoolKey }
          : resolveInitialConversationPool(ctx, target.runtime, target.machine)
      let created
      try {
        created = ctx.conversations.create(
          projectSessionOptions(current, target, pool, {
            normalizeNodeId: norm,
            localCanonicalNodeId,
          })
        )
      } catch (err) {
        toast.error(_t("session.failed", { reason: errorText(err) }))
        return
      }
      ctx.shell.navigate(`/conversations/${created.id}`)
      ctx.shell.record("projects", `在工程里新建会话 -> ${current.title} · ${target.runtimeName}`)
    },
    [_t, ctx, machines, project.id, service]
  )
  if (!record || machine === null) return null
  return (
    <NewConversationButton
      label={_t("action.newSession")}
      trigger="row"
      machine={machine}
      onPick={onPick}
      onOpenChange={retain}
    >
      <PlusIcon />
    </NewConversationButton>
  )
}

/** 工程菜单（「…」与右键共用）：工程设置。 */
export function ProjectSettingsMenuItem({ project, Item }: ProjectMenuContext) {
  const _t = useT(NS)
  return (
    <Item onSelect={() => openProjectSettings(project.id)}>
      <Settings2Icon />
      <span className="flex-1">{_t("action.settings")}</span>
    </Item>
  )
}

/** 工程菜单：删除工程（最后一项、红色，前面一道分隔线）。 */
export function DeleteProjectMenuItem({ project, Item, Separator }: ProjectMenuContext) {
  const _t = useT(NS)
  return (
    <>
      <Separator />
      <Item variant="destructive" onSelect={() => openDeleteProject(project.id)}>
        <Trash2Icon />
        <span className="flex-1">{_t("action.delete")}</span>
      </Item>
    </>
  )
}
