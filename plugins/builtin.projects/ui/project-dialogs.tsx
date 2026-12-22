// 工程插件的弹窗，由主画布上的一个挂载点画（index.tsx：SHELL_SLOTS.stageOverlay）：新建工程、删工程（三选一，与 L62
// 删会话前的提示同一个样子）、工程设置窗（project-settings-window.tsx）。

import * as React from "react"
import { MessageSquareIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@vantaloom/ui/components/dialog"
import { Input } from "@vantaloom/ui/components/input"
import { toast } from "@vantaloom/ui/components/sonner"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { useConversationList } from "../../builtin.conversations/ui/modules/conversation-data/api"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { type ProjectSessionsChoice, useProjectList, useProjectsService } from "./modules/projects/api"
import { closeProjectDialogs, type ProjectDialog, useProjectDialog } from "./dialog-store"
import { NS } from "./i18n"
import { projectTopLevelSessions } from "./project-sessions"
import { ProjectSettingsWindowHost } from "./project-settings-window"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

export function ProjectDialogs() {
  const dialog = useProjectDialog()
  return (
    <>
      <CreateProjectDialog open={dialog?.kind === "create"} />
      <DeleteProjectDialog state={dialog?.kind === "delete" ? dialog : null} />
      <ProjectSettingsWindowHost state={dialog?.kind === "settings" ? dialog : null} />
    </>
  )
}

function CreateProjectDialog({ open }: { open: boolean }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const service = useProjectsService()
  const [name, setName] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  React.useEffect(() => {
    if (open) setName("")
  }, [open])
  const submit = () => {
    const title = name.trim()
    if (!title || !service || busy) return
    setBusy(true)
    service.create(title).then(
      (project) => {
        setBusy(false)
        closeProjectDialogs()
        ctx.shell.record("projects", `新建工程 -> ${project.title}`)
      },
      (err: unknown) => {
        setBusy(false)
        toast.error(_t("create.failed", { reason: errorText(err) }))
      }
    )
  }
  return (
    <Dialog open={open} onOpenChange={(next) => !next && closeProjectDialogs()}>
      <DialogContent aria-describedby={undefined} className="max-w-md">
        <DialogHeader>
          <DialogTitle>{_t("create.title")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <Input
            autoFocus
            value={name}
            aria-label={_t("create.name")}
            placeholder={_t("create.name")}
            maxLength={120}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault()
                submit()
              }
            }}
          />
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={closeProjectDialogs}>
            {_t("create.cancel")}
          </Button>
          <Button type="button" disabled={!name.trim() || busy || !service} onClick={submit}>
            {_t("create.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function DeleteProjectDialog({ state }: { state: Extract<ProjectDialog, { kind: "delete" }> | null }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const service = useProjectsService()
  const projects = useProjectList()
  const records = useConversationList()
  const project = state ? projects.find((p) => p.id === state.projectId) : undefined
  const sessions = React.useMemo(
    () => (project ? projectTopLevelSessions(records, project.id) : []),
    [project, records]
  )
  // 工程在弹窗开着时没了（别处删掉）：弹窗跟着收起。
  React.useEffect(() => {
    if (state && !project) closeProjectDialogs()
  }, [project, state])
  const choose = (choice: ProjectSessionsChoice) => {
    if (!project || !service) return
    closeProjectDialogs()
    const title = project.title
    service.remove(project.id, choice).then(
      (deleted) => {
        if (deleted) ctx.shell.record("projects", `删除工程 -> ${title}（${choice}）`)
        else toast.error(_t("delete.stopped"))
      },
      (err: unknown) => toast.error(_t("delete.failed", { reason: errorText(err) }))
    )
  }
  return (
    <Dialog open={Boolean(state && project)} onOpenChange={(next) => !next && closeProjectDialogs()}>
      <DialogContent aria-describedby={undefined} className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{_t("delete.title", { title: project?.title ?? "" })}</DialogTitle>
        </DialogHeader>
        {sessions.length > 0 ? (
          <DialogBody className="gap-1">
            <h3 className="px-2.5 pb-1 text-label text-muted-foreground">{_t("delete.sessions", { count: sessions.length })}</h3>
            <ChunkedRows
              items={sessions}
              rowEstimate={32}
              className="flex flex-col"
              render={(record) => (
                <div key={record.id} className="flex h-8 min-w-0 items-center gap-2.5 rounded-lg px-2.5 text-body">
                  <MessageSquareIcon className="size-4 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1 truncate contain-inline-size">{record.title}</span>
                  {record.runtimeName ? (
                    <span className="max-w-40 shrink-0 truncate text-label text-muted-foreground">{record.runtimeName}</span>
                  ) : null}
                </div>
              )}
            />
          </DialogBody>
        ) : null}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={closeProjectDialogs}>
            {_t("delete.cancel")}
          </Button>
          {sessions.length > 0 ? (
            <>
              <Button type="button" variant="outline" onClick={() => choose("keep")}>
                {_t("delete.keep")}
              </Button>
              <Button type="button" variant="outline" onClick={() => choose("keep-temporary")}>
                {_t("delete.keepTemporary")}
              </Button>
            </>
          ) : null}
          <Button type="button" variant="destructive" onClick={() => choose("delete")}>
            {_t("delete.delete")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
