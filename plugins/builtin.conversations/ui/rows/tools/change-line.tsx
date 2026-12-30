import * as React from "react"
import { FileMenuActions } from "../../flow/agent-conversation-flow/file-menu-actions"
import { CopyIcon, FileCodeIcon, FileDiffIcon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import {
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  ChangeFilesDialog,
  changeTotals,
  COLLAPSED_CHANGE_FILES_THRESHOLD,
  FadeText,
  getFileDisplayName,
  isRunningToolEvent,
  ToolRunElapsed,
  FlowRowLeadPrefix,
} from "../../modules/conversation-flow/api"

import { FileLabel } from "./file-label"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

// ── 文件编辑条目 ──────────────────────────────────────────────────────────
// 新工作台只有「普通条目」一种写法（2026-12-01 用户定，旧版的「突出显示」变更卡片整套删除）：
// 与阅读 / 命令等工具行一致的动词行「编辑 文件名 +2 −3」，连续的编辑和其他工具调用一起进折叠组。
// **这一行不下拉**（没有箭头）。行里有两处链接，各自悬停出下划线：
//   - 文件名 → 在侧边开这个文件的标签页（把 diff/kind 剥掉再交给 onOpenFile，走文件预览）；
//   - 「+N −M」→ 在侧边看这份改动的 diff（kind:"diff"）。
// 鼠标在这一行上时整行字加深（能点就加深，见 flow-line.tsx 的说明）。链接与行的样式和读取行共用（.vtl-agent-link-line）。

export function ChangeCounts({
  additions,
  deletions,
}: {
  additions?: number
  deletions?: number
}) {
  return (
    <>
      {typeof additions === "number" ? <b data-kind="add">+{additions}</b> : null}
      {typeof deletions === "number" ? <b data-kind="delete">-{deletions}</b> : null}
    </>
  )
}

function PlainChangeFileRow({
  event,
  file,
  additions,
  deletions,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  file: AgentConversationFlowFile
  additions?: number
  deletions?: number
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const running = isRunningToolEvent(event)
  const label = getFileDisplayName(file.name || file.path || event.title)
  const hasCounts = typeof additions === "number" || typeof deletions === "number"
  const canOpenFile = Boolean((file.path ?? file.name)?.trim()) && Boolean(onOpenFile)
  const canOpenDiff = hasCounts && Boolean(onOpenFile)

  function openFile() {
    // 剥掉 diff/kind/mutationId：宿主看到 kind==="diff" 会开 diff，这里要的是文件本身。
    onOpenFile?.({
      id: file.id,
      name: file.name,
      machineId: file.machineId,
      path: file.path,
      lines: file.lines,
    })
  }

  function openDiff() {
    onOpenFile?.({
      ...file,
      diff: file.diff ?? event.diff,
      kind: "diff",
      mutationId: file.mutationId ?? event.mutationId,
      additions,
      deletions,
    })
  }

  const copyPath = (file.path ?? file.name ?? "").trim()
  const rowContent = (
    <div
      className="vtl-agent-event-read-line vtl-agent-link-line"
      data-interactive={canOpenFile || canOpenDiff ? "" : undefined}
    >
      <FlowRowLeadPrefix />
      <span className={cn(running && "vtl-shiny-text")}>{event.actionLabel ? tl(event.actionLabel) : _t("verb.edit")}</span>
      <ToolRunElapsed
        running={running}
        phase={event.toolPhase}
        startedAtMs={event.shellMeta?.startedAtMs || event.startedAtMs}
      />
      {/* 文件名放不下时尾巴渐隐；后面的 +N −M 不参与，永远看得见。 */}
      <FadeText>
        {canOpenFile ? (
          <Hint label={_t("action.openFileSide")} side="top">
            <button
              type="button"
              className="vtl-agent-line-link"
              onClick={openFile}
            >
              <FileLabel name={label} label={label} />
            </button>
          </Hint>
        ) : (
          <FileLabel name={label} label={label} />
        )}
      </FadeText>
      {hasCounts ? (
        canOpenDiff ? (
          <Hint label={_t("action.openDiffSide")} side="top">
            <button
              type="button"
              className="vtl-agent-plain-change-counts vtl-agent-line-link"
              onClick={openDiff}
            >
              <ChangeCounts additions={additions} deletions={deletions} />
            </button>
          </Hint>
        ) : (
          <em className="vtl-agent-plain-change-counts">
            <ChangeCounts additions={additions} deletions={deletions} />
          </em>
        )
      ) : event.meta ? (
        <em className="vtl-agent-plain-change-counts">{event.meta}</em>
      ) : null}
    </div>
  )

  if (!canOpenFile && !canOpenDiff && !copyPath) return rowContent
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>{rowContent}</ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.change", id: event.id }} className="min-w-44">
        <FileMenuActions path={copyPath} machineId={file.machineId} />
        {canOpenFile ? (
          <ContextMenuItem onSelect={openFile}>
            <FileCodeIcon />
            {_t("action.openFileSide")}</ContextMenuItem>
        ) : null}
        {canOpenDiff ? (
          <ContextMenuItem onSelect={openDiff}>
            <FileDiffIcon />
            {_t("action.openDiffSide")}</ContextMenuItem>
        ) : null}
        {copyPath ? (
          <ContextMenuItem
            onSelect={() => {
              void copyTextToClipboard(copyPath).then((ok) => {
                if (ok) toast.success(_t("toast.copiedPath"))
                else toast.error(_t("toast.copyFailed"))
              })
            }}
          >
            <CopyIcon />
            {_t("action.copyPath")}</ContextMenuItem>
        ) : null}
      </ContextMenuContent>
    </ContextMenu>
  )
}

function ChangeEventLine({
  event,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  // 这个明细弹窗**故意**留在本地 state，不进展开记忆：模态弹窗是一次性动作，
  // 不是「用户想一直展开着」的选择。记进去的话切走再切回这个会话，弹窗会自己
  // 蹦出来。
  const [filesDialogOpen, setFilesDialogOpen] = React.useState(false)
  const files = event.files?.length
    ? event.files
    : [
        {
          id: event.id,
          name: event.title,
          diff: event.diff,
          kind: "diff",
          mutationId: event.mutationId,
          additions: event.additions,
          deletions: event.deletions,
        } satisfies AgentConversationFlowFile,
      ]

  // 批量改动折叠：单次工具调用超过阈值的文件数不再逐行铺开（几百个
  // 按钮把对话流拖到卡顿），只渲染一条汇总条目。「N 个文件」是链接，点开明细弹窗，
  // 弹窗里点某个文件再在侧边看它的改动。
  if (files.length > COLLAPSED_CHANGE_FILES_THRESHOLD) {
    const totals = changeTotals(event, files)
    const running = isRunningToolEvent(event)
    return (
      <article className="vtl-agent-event-row" data-kind={event.kind}>
        <div className="vtl-agent-event-read-line vtl-agent-link-line" data-interactive="">
          <FlowRowLeadPrefix />
          <span className={cn(running && "vtl-shiny-text")}>{event.actionLabel ? tl(event.actionLabel) : _t("verb.edit")}</span>
          <Hint label={_t("action.viewAllFiles")} side="top">
            <button
              type="button"
              className="vtl-agent-line-link"
              onClick={() => setFilesDialogOpen(true)}
            >
              {files.length}  {_t("unit.files")}</button>
          </Hint>
          {typeof totals.additions === "number" || typeof totals.deletions === "number" ? (
            <em className="vtl-agent-plain-change-counts">
              <ChangeCounts additions={totals.additions} deletions={totals.deletions} />
            </em>
          ) : null}
        </div>
        <ChangeFilesDialog
          open={filesDialogOpen}
          onOpenChange={setFilesDialogOpen}
          event={event}
          files={files}
          onOpenFile={onOpenFile}
        />
      </article>
    )
  }

  // 每个文件一条与其他工具行同款的动词行。
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      {files.map((file, index) => (
        <PlainChangeFileRow
          key={file.id ?? `${event.id}-${file.path ?? file.name}-${index}`}
          event={event}
          file={file}
          additions={file.additions ?? (files.length === 1 ? event.additions : undefined)}
          deletions={file.deletions ?? (files.length === 1 ? event.deletions : undefined)}
          onOpenFile={onOpenFile}
        />
      ))}
    </article>
  )
}

export { ChangeEventLine }
