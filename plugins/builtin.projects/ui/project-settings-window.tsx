// 工程设置窗（「…」/ 右键 →「工程设置」），和会话设置同一个窗（SettingsWindow）、同一套卡片与行。工程的设置就是新建会话
// 时套用的模板（L58 第 4 条）：可用文件夹、可用模型与子代理、所在机器与可访问机器；改了只影响之后新建的会话。

import * as React from "react"
import {
  BoxesIcon,
  CheckIcon,
  CopyIcon,
  FolderIcon,
  FolderPlusIcon,
  InfoIcon,
  MonitorIcon,
  SlidersHorizontalIcon,
  XIcon,
} from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { AvailableModelsDialog, type AvailableModelsPatch, type AvailableModelsValue } from "../../builtin.acp/ui/modules/acp/api"
import {
  ConversationSettingsCard,
  ConversationSettingsRow,
  formatConversationSettingsTime,
} from "../../builtin.conversations/ui/modules/conversation-settings/api"
import { useConversationList } from "../../builtin.conversations/ui/modules/conversation-data/api"
import { useFilePicker } from "@vantaloom/plugin-sdk/shared/file-picker"
import { useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { SettingsWindow, type SettingsWindowGroup } from "@vantaloom/plugin-sdk/plugins/settings/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { type ProjectRecord, type ProjectTemplate, useProjectList, useProjectsService } from "./modules/projects/api"
import { formatMachineWorkspaceUri } from "./modules/projects/contract"
import {
  closeProjectDialogs,
  lastSettingsProjectId,
  type ProjectDialog,
  setProjectSettingsSection,
} from "./dialog-store"
import { NS } from "./i18n"
import { projectTopLevelSessions } from "./project-sessions"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** 没有智能体时（工程模板）子代理列按「勾选列表 + 可继承开关」显示。 */
const TEMPLATE_SUBAGENTS = { mode: "list", supportsInheritSwitch: true } as const

const LOCAL_MACHINE = "local"

export function ProjectSettingsWindowHost({ state }: { state: Extract<ProjectDialog, { kind: "settings" }> | null }) {
  const projects = useProjectList()
  const projectId = state?.projectId ?? lastSettingsProjectId()
  const project = projectId ? projects.find((p) => p.id === projectId) : undefined
  // 工程在设置开着时没了（别处删掉）：窗跟着收起。
  React.useEffect(() => {
    if (state && !project) closeProjectDialogs()
  }, [project, state])
  if (!project) return null
  return <ProjectSettingsWindow project={project} open={Boolean(state)} section={state?.section ?? null} />
}

function ProjectSettingsWindow({ project, open, section }: { project: ProjectRecord; open: boolean; section: string | null }) {
  const _t = useT(NS)
  const service = useProjectsService()
  const save = React.useCallback(
    (patch: { title?: string; template?: ProjectTemplate }) => {
      if (!service) return
      service.update(project.id, patch).catch((err: unknown) => toast.error(_t("update.failed", { reason: errorText(err) })))
    },
    [_t, project.id, service]
  )
  const groups = React.useMemo<SettingsWindowGroup[]>(
    () => [
      {
        id: "main",
        items: [
          { id: "overview", label: _t("nav.overview"), icon: InfoIcon, mode: "scroll", render: () => <OverviewPage project={project} save={save} /> },
          { id: "folders", label: _t("nav.folders"), icon: FolderIcon, mode: "scroll", render: () => <FoldersPage project={project} save={save} /> },
          { id: "models", label: _t("nav.models"), icon: BoxesIcon, mode: "scroll", render: () => <ModelsPage project={project} save={save} /> },
          { id: "machines", label: _t("nav.machines"), icon: MonitorIcon, mode: "scroll", render: () => <MachinesPage project={project} save={save} /> },
        ],
      },
    ],
    [_t, project, save]
  )
  return (
    <SettingsWindow
      open={open}
      section={section ?? ""}
      groups={groups}
      title={_t("settings.title")}
      subtitle={project.title}
      searchPlaceholder={_t("settings.searchPlaceholder")}
      contentKey={project.id}
      onSectionChange={setProjectSettingsSection}
      onClose={closeProjectDialogs}
    />
  )
}

type PageProps = { project: ProjectRecord; save: (patch: { title?: string; template?: ProjectTemplate }) => void }

function OverviewPage({ project, save }: PageProps) {
  const _t = useT(NS)
  const records = useConversationList()
  const sessionCount = React.useMemo(() => projectTopLevelSessions(records, project.id).length, [project.id, records])
  const [draft, setDraft] = React.useState(project.title)
  const [copied, setCopied] = React.useState(false)
  React.useEffect(() => setDraft(project.title), [project.title])
  return (
    <div className="flex flex-col gap-6">
      <ConversationSettingsCard title={_t("overview.card")}>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.name")}</span>
          <Input
            value={draft}
            maxLength={120}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => {
              const clean = draft.trim()
              if (clean && clean !== project.title) save({ title: clean })
              else if (!clean) setDraft(project.title)
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") e.currentTarget.blur()
            }}
            className="h-8 w-80"
          />
        </ConversationSettingsRow>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.id")}</span>
          <div className="flex items-center gap-2">
            <code className="rounded-md bg-foreground/[0.05] px-2 py-1 font-mono text-label text-foreground">{project.id}</code>
            <Hint label={copied ? _t("overview.copiedId") : _t("overview.copyId")} side="top">
              <button
                type="button"
                aria-label={_t("overview.copyId")}
                onClick={() => {
                  void copyTextToClipboard(project.id).then((ok) => {
                    if (!ok) return
                    setCopied(true)
                    setTimeout(() => setCopied(false), 1500)
                  })
                }}
                className="grid size-7 place-items-center rounded-md border border-border text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
              >
                {copied ? <CheckIcon className="size-3.5 text-success-ink" /> : <CopyIcon className="size-3.5" />}
              </button>
            </Hint>
          </div>
        </ConversationSettingsRow>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.createdAt")}</span>
          <span className="text-label text-muted-foreground tabular-nums">{formatConversationSettingsTime(project.createdAt)}</span>
        </ConversationSettingsRow>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("overview.sessions")}</span>
          <span className="text-label text-muted-foreground tabular-nums">{_t("overview.sessionCount", { count: sessionCount })}</span>
        </ConversationSettingsRow>
      </ConversationSettingsCard>
    </div>
  )
}

function FoldersPage({ project, save }: PageProps) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const picker = useFilePicker()
  const t = project.template
  const machine = t.machineId || undefined
  const add = () => {
    if (!picker) return
    void picker.open({ mode: "folder", multiple: true, title: _t("folders.pickTitle"), machine }).then((res) => {
      if (!res) return
      const norm = (id?: string) =>
        ctx.backend?.normalizeNodeId ? ctx.backend.normalizeNodeId(id) : (id?.trim() || LOCAL_MACHINE)
      const pickedMachine = norm(res.machine)
      const homeMachine = norm(t.machineId)
      const next = [...t.workspaceRoots]
      for (const rawPath of res.paths) {
        const formatted =
          /^(?:machine|vantaloom|ftp):\/\//i.test(rawPath) ||
          (pickedMachine === LOCAL_MACHINE && homeMachine === LOCAL_MACHINE)
            ? rawPath
            : formatMachineWorkspaceUri(pickedMachine, rawPath)
        if (!next.includes(formatted)) next.push(formatted)
      }
      if (next.length !== t.workspaceRoots.length) save({ template: { ...t, workspaceRoots: next } })
    })
  }
  return (
    <ConversationSettingsCard
      title={_t("folders.card")}
      action={
        picker ? (
          <Button type="button" variant="outline" size="xs" onClick={add}>
            <FolderPlusIcon className="size-3.5" />
            {_t("folders.add")}
          </Button>
        ) : null
      }
    >
      {t.workspaceRoots.length === 0 ? (
        <ConversationSettingsRow>
          <span className="text-body text-muted-foreground">{_t("folders.empty")}</span>
        </ConversationSettingsRow>
      ) : (
        t.workspaceRoots.map((root) => (
          <ConversationSettingsRow key={root}>
            <div className="flex min-w-0 flex-1 items-center gap-2.5">
              <FolderIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="min-w-0 truncate font-mono text-label text-foreground">{root}</span>
            </div>
            <Hint label={_t("folders.remove")} side="top">
              <button
                type="button"
                aria-label={_t("folders.remove")}
                onClick={() => save({ template: { ...t, workspaceRoots: t.workspaceRoots.filter((r) => r !== root) } })}
                className="grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
              >
                <XIcon className="size-3.5" />
              </button>
            </Hint>
          </ConversationSettingsRow>
        ))
      )}
    </ConversationSettingsCard>
  )
}

function ModelsPage({ project, save }: PageProps) {
  const _t = useT(NS)
  const [open, setOpen] = React.useState(false)
  const t = project.template
  const value = React.useMemo<AvailableModelsValue>(
    () => ({
      owned: t.modelsSet,
      allowedModelIds: t.allowedModelIds,
      subagentModelIds: t.subagentModelIds,
      subagentInheritDisabled: t.subagentInheritDisabled,
    }),
    [t.allowedModelIds, t.modelsSet, t.subagentInheritDisabled, t.subagentModelIds]
  )
  const onChange = React.useCallback(
    (patch: AvailableModelsPatch) => {
      const allowed = patch.allowedModelIds ?? (t.modelsSet ? [...t.allowedModelIds] : [])
      const subagents = (patch.subagentModelIds ?? [...t.subagentModelIds]).filter((id) => allowed.includes(id))
      save({
        template: {
          ...t,
          modelsSet: true,
          allowedModelIds: allowed,
          subagentModelIds: subagents,
          subagentInheritDisabled: patch.subagentInheritDisabled ?? t.subagentInheritDisabled,
        },
      })
    },
    [save, t]
  )
  return (
    <>
      <ConversationSettingsCard title={_t("models.card")}>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">
            {t.modelsSet
              ? _t("models.summary", { models: t.allowedModelIds.length, subagents: t.subagentModelIds.length })
              : _t("models.unset")}
          </span>
          <div className="flex items-center gap-2">
            {t.modelsSet ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() =>
                  save({ template: { ...t, modelsSet: false, allowedModelIds: [], subagentModelIds: [], subagentInheritDisabled: false } })
                }
              >
                {_t("models.reset")}
              </Button>
            ) : null}
            <Button type="button" variant="outline" size="xs" onClick={() => setOpen(true)}>
              <SlidersHorizontalIcon className="size-3.5" />
              {_t("models.configure")}
            </Button>
          </div>
        </ConversationSettingsRow>
      </ConversationSettingsCard>
      <AvailableModelsDialog
        open={open}
        onOpenChange={setOpen}
        value={value}
        onChange={onChange}
        runtimeId=""
        activePool="custom"
        machine={t.machineId || undefined}
        subagentCapability={TEMPLATE_SUBAGENTS}
      />
    </>
  )
}

function MachinesPage({ project, save }: PageProps) {
  const _t = useT(NS)
  const machines = useMachines()
  const t = project.template
  const others = machines.filter((m) => !m.isSelf && m.online)
  // 本机在选项里写 local（下拉的值不能是空串），存的时候是空（= 本机）。
  const options = [
    { value: LOCAL_MACHINE, label: _t("machines.local") },
    ...others.map((m) => ({ value: m.id, label: m.name })),
    ...(t.machineId && !others.some((m) => m.id === t.machineId) ? [{ value: t.machineId, label: t.machineId }] : []),
  ]
  return (
    <ConversationSettingsCard title={_t("machines.card")}>
      <ConversationSettingsRow>
        <span className="text-body text-foreground">{_t("machines.home")}</span>
        <OptionSelect
          size="sm"
          className="w-56"
          aria-label={_t("machines.home")}
          value={t.machineId || LOCAL_MACHINE}
          options={options}
          onValueChange={(value) => save({ template: { ...t, machineId: value === LOCAL_MACHINE ? "" : value } })}
        />
      </ConversationSettingsRow>
      <ConversationSettingsRow className="items-start">
        <span className="pt-1 text-body text-foreground">{_t("machines.accessible")}</span>
        {others.length === 0 ? (
          <span className="pt-1 text-label text-muted-foreground">{_t("machines.noOthers")}</span>
        ) : (
          <div className="flex flex-col gap-1.5">
            {others.map((m) => {
              const on = t.accessibleMachineIds.includes(m.id)
              return (
                <label key={m.id} className="flex items-center justify-end gap-2 text-body text-foreground">
                  {m.name}
                  <Switch
                    checked={on}
                    onCheckedChange={(next) =>
                      save({
                        template: {
                          ...t,
                          accessibleMachineIds: next
                            ? [...t.accessibleMachineIds, m.id]
                            : t.accessibleMachineIds.filter((id) => id !== m.id),
                        },
                      })
                    }
                  />
                </label>
              )
            })}
          </div>
        )}
      </ConversationSettingsRow>
    </ConversationSettingsCard>
  )
}
