import * as React from "react"
import { FileMenuActions } from "../file-menu-actions"
import { SelectionContextItems } from "@vantaloom/plugin-sdk/shared/context-menu-host"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

import {
  CheckIcon,
  CopyIcon,
  FileCodeIcon,
  PanelRightIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { ShellOutputContext, ShellOutputView, ToolResultVisibilityContext } from "../shell-output"
import { ShellCommandText } from "../shell-highlight"
import { hasApprovalDetail } from "../approval/approval-line"
import { ApprovalText } from "../approval/approval-text"
import { FlowSideActionsContext } from "../side-actions"

import {
  COLLAPSED_CHANGE_FILES_THRESHOLD,
  ChangeFilesDialog,
  changeTotals,
} from "../change-files-dialog"
import {
  buildToolResultRows,
  toolRowFromFile,
} from "../helpers"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  ToolResultRow,
} from "../types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { FlowRowActionItems } from "./menu"
import { NS } from "../../i18n"

// --------------- Tool result views ---------------

function ToolResultView({
  event,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  if (event.shellMeta) {
    return <ShellToolResultView event={event} onOpenFile={onOpenFile} />
  }

  const rows = buildToolResultRows(event)

  if (!rows.length) {
    return null
  }

  return (
    <div
      className="vtl-agent-tool-result"
      data-kind={event.actionLabel?.trim() === _t("verb.explore") ? "tree" : event.kind}
    >
      {rows.map((row) => (
        <ToolResultRowView key={row.key} row={row} onOpenFile={onOpenFile} />
      ))}
    </div>
  )
}

function ShellToolResultView({
  event,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const meta = event.shellMeta!
  const outputContext = React.useContext(ShellOutputContext)
  const visible = React.useContext(ToolResultVisibilityContext)
  const { openCommand } = React.useContext(FlowSideActionsContext)
  // 展开视图（2026-12-01 照参考图重做）：一张卡片两节——「命令」（着色、可换行、限高）与「输出」
  // （等宽、保留空白、限高，自己滚）；右上角两个按钮（复制命令 / 在侧边打开）悬停卡片时出现。
  // 旧版卡头的终端名、状态徽章、底部 cwd / ID 小签都不要了：成败看行本身（失败整行红）与「输出」
  // 那一节标题后的退出码。
  // 真命令优先取 meta.command：收起态那一行现在可能显示的是模型写的一句话用途
  // （shell 的 desc 参数，0.16.54），而卡片正文与「复制命令」要的是真正跑的字节。
  // 旧事件没有 meta.command，回落 event.title（那时它就是命令本身）。
  const command = (meta.command ?? event.title)?.trim() ?? ""
  // 批量改动折叠：与 ChangeEventLine 同阈值——命令一口气改了几百个
  // 文件时不逐行铺开，折叠成一条汇总行 + 虚拟列表弹窗。
  const shellFiles = event.files ?? []
  const collapseShellFiles =
    shellFiles.length > COLLAPSED_CHANGE_FILES_THRESHOLD
  // 与 ChangeEventLine 的明细弹窗同一纪律：模态弹窗留本地 state，不进展开记忆
  // ——记进去会让「切走再切回这个会话」时弹窗自己蹦出来。
  const [shellFilesDialogOpen, setShellFilesDialogOpen] = React.useState(false)
  const fileRows = collapseShellFiles
    ? []
    : shellFiles.map((file, index) => toolRowFromFile(event, file, index))

  const [commandCopied, setCommandCopied] = React.useState(false)
  const copyCommand = React.useCallback(
    (e: React.MouseEvent) => {
      e.stopPropagation()
      void copyTextToClipboard(command).then((ok) => {
        if (!ok) { toast.error(_t("copy.failed")); return }
        setCommandCopied(true)
        window.setTimeout(() => setCommandCopied(false), 1500)
      })
    },
    [command]
  )

  const running = meta.status === "running" && (!event.toolPhase || event.toolPhase === "executing")
  // 被要求结束的进程（结束按钮 / process_kill）：退出码是强杀的系统语义，不算失败。
  const killed = meta.stopReason === "killed"
  // 用户停下这一轮时还没跑完的命令（toolPhase = stopped）：停了，不算失败。
  const stopped = event.toolPhase === "stopped"
  const failed = !killed && !stopped && (event.status === "failed" || meta.status === "failed" || meta.status === "timeout")
  // 「输出」标题后的一小段：只在不顺利时说话（非零退出码 / 超时 / 被停）。
  const stopLabels: Record<string, string> = { user: _t("tool.stoppedByUser"), agent: _t("tool.stoppedByAgent"), "run-canceled": _t("tool.turnCancelled"), "runtime-shutdown": _t("tool.runtimeShutdown") }
  // 被停下的命令现在带着进程被结束时的退出码回来（停下时宿主结束前台命令，R12）：那是强杀的系统语义，照样写「由你停止」。
  const outcome = killed
    ? _t("tool.killed")
    : stopped
      ? _t("tool.stoppedByUser")
      : meta.background && typeof meta.exitCode !== "number"
      ? _t("tool.background")
      : typeof meta.exitCode === "number" && meta.exitCode !== 0
      ? _t("tool.exitCode", { code: meta.exitCode })
      : meta.status === "timeout"
        ? _t("tool.timeout")
        : meta.stopReason && stopLabels[meta.stopReason]
          ? stopLabels[meta.stopReason]
          : meta.status === "failed"
            ? _t("tool.failed")
            : ""

  return (
    <div className="vtl-agent-tool-result" data-kind="shell">
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <div className="vtl-cmd-card">
        {command || openCommand ? (
          <div className="vtl-cmd-actions">
            {command ? (
              <Hint label={commandCopied ? _t("copy.copied") : _t("tool.copyCommand")} side="top">
                <button
                  type="button"
                  aria-label={_t("tool.copyCommand")}
                  onClick={copyCommand}
                >
                  {commandCopied ? <CheckIcon className="vtl-pop-in" /> : <CopyIcon />}
                </button>
              </Hint>
            ) : null}
            {openCommand ? (
              <Hint label={_t("tool.openInSide")} side="top">
                <button
                  type="button"
                  aria-label={_t("tool.openInSide")}
                  onClick={(e) => {
                    e.stopPropagation()
                    openCommand(event)
                  }}
                >
                  <PanelRightIcon />
                </button>
              </Hint>
            ) : null}
          </div>
        ) : null}
        {command ? (
          <div className="vtl-cmd-section">
            <div className="vtl-cmd-label">{_t("tool.command")}</div>
            <pre className="vtl-cmd-command">
              <ShellCommandText command={command} />
            </pre>
          </div>
        ) : null}
        {meta.processAction === "input" && meta.input ? (
          <div className="vtl-cmd-section">
            <div className="vtl-cmd-label">{_t("tool.input")}</div>
            <pre className="vtl-cmd-command">{meta.input}</pre>
          </div>
        ) : null}
        {hasApprovalDetail(event) ? (
          <div className="vtl-cmd-section" data-section="approval">
            <div className="vtl-cmd-label">{_t("approval.title")}</div>
            <ApprovalText event={event} className="text-label" />
          </div>
        ) : null}
        <div className="vtl-cmd-section" data-section="output">
          <div className="vtl-cmd-label">
            {_t("tool.output")}{outcome ? <span className="vtl-cmd-outcome">{outcome}</span> : null}
          </div>
          <ShellOutputView
            key={event.id}
            commandId={meta.commandId}
            reader={event.forkInherited ? undefined : outputContext.reader}
            memoryKey={outputContext.memoryKey ? `${outputContext.memoryKey}:shell:${event.id}` : undefined}
            fallbackOutput={event.detail ?? ""}
            running={running}
            failed={failed}
            enabled={visible}
          />
        </div>
      </div>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "conversations.tool", id: event.id }} className="min-w-44">
          <SelectionContextItems />
          {command ? (
            <ContextMenuItem
              onSelect={() => {
                void copyTextToClipboard(command).then((ok) => {
                  if (!ok) {
                    toast.error(_t("copy.failed"))
                    return
                  }
                  setCommandCopied(true)
                  window.setTimeout(() => setCommandCopied(false), 1500)
                })
              }}
            >
              <CopyIcon />
              {_t("tool.copyCommand")}</ContextMenuItem>
          ) : null}
          {openCommand ? (
            <ContextMenuItem onSelect={() => openCommand(event)}>
              <PanelRightIcon />
              {_t("tool.openInSide")}</ContextMenuItem>
          ) : null}
          <FlowRowActionItems event={event} />
        </ContextMenuContent>
      </ContextMenu>
      {collapseShellFiles ? (
        <div className="vtl-agent-tool-result" data-kind="tool">
          <button
            type="button"
            className="vtl-agent-tool-row"
            data-kind="file"
            style={
              {
                "--tool-tree-indent": "0px",
                "--tool-tree-level": 0,
              } as React.CSSProperties
            }
            onClick={() => setShellFilesDialogOpen(true)}
          >
            <span
              className="vtl-agent-tool-row-tree"
              aria-hidden="true"
              data-level={0}
            >
              <span className="vtl-agent-tool-row-icon"></span>
            </span>
            <span className="vtl-agent-tool-row-label">
              {_t("tool.changedVerb")} {shellFiles.length}  {_t("fileList.filesSuffix")}</span>
            <em>
              {(() => {
                const totals = changeTotals(event, shellFiles)
                if (
                  typeof totals.additions === "number" ||
                  typeof totals.deletions === "number"
                ) {
                  return _t("tool.diffStatClick", { additions: totals.additions ?? 0, deletions: totals.deletions ?? 0 })
                }
                return _t("tool.clickForDetails")
              })()}
            </em>
          </button>
          <ChangeFilesDialog
            open={shellFilesDialogOpen}
            onOpenChange={setShellFilesDialogOpen}
            event={event}
            files={shellFiles}
            onOpenFile={onOpenFile}
          />
        </div>
      ) : fileRows.length > 0 ? (
        <div className="vtl-agent-tool-result" data-kind="tool">
          {fileRows.map((row) => (
            <ToolResultRowView
              key={row.key}
              row={row}
              onOpenFile={onOpenFile}
            />
          ))}
        </div>
      ) : null}
    </div>
  )
}

function ToolResultRowView({
  row,
  onOpenFile,
}: {
  row: ToolResultRow
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const content = (
    <>
      <span
        className="vtl-agent-tool-row-tree"
        aria-hidden="true"
        data-level={row.level}
      >
        {row.branch?.ancestorLines.map((active, index) => (
          <span
            key={`ancestor-${index}`}
            className="vtl-agent-tool-row-tree-ancestor"
            data-active={active ? "true" : undefined}
          />
        ))}
        {row.level > 0 ? (
          <span
            className="vtl-agent-tool-row-tree-elbow"
            data-last={row.branch?.isLast ? "true" : undefined}
          />
        ) : null}
        <span className="vtl-agent-tool-row-icon">
          {row.kind === "folder" ? "▾" : ""}
        </span>
      </span>
      <span className="vtl-agent-tool-row-label">{row.label}</span>
      {row.meta ? <em>{row.meta}</em> : null}
    </>
  )
  const style = {
    "--tool-tree-indent": `${Math.min(row.level, 8) * 13}px`,
    "--tool-tree-level": Math.min(row.level, 8),
  } as React.CSSProperties

  if (row.file && row.kind === "file") {
    const filePath = row.file.path ?? row.file.name ?? row.label
    return (
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <button
            type="button"
            className="vtl-agent-tool-row"
            data-kind={row.kind}
            style={style}
            onClick={() => onOpenFile?.(row.file!)}
          >
            {content}
          </button>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "conversations.tool-file", id: row.key }} className="min-w-44">
          <FileMenuActions path={filePath} machineId={row.file.machineId} />
          {onOpenFile ? (
            <ContextMenuItem onSelect={() => onOpenFile(row.file!)}>
              <FileCodeIcon />
              {_t("tool.openFileInSide")}</ContextMenuItem>
          ) : null}
          {filePath ? (
            <ContextMenuItem
              onSelect={() => {
                void copyTextToClipboard(filePath).then((ok) => {
                  if (ok) toast.success(_t("copy.copiedPath"))
                  else toast.error(_t("copy.failed"))
                })
              }}
            >
              <CopyIcon />
              {_t("copy.path")}</ContextMenuItem>
          ) : null}
        </ContextMenuContent>
      </ContextMenu>
    )
  }

  return (
    <div className="vtl-agent-tool-row" data-kind={row.kind} style={style}>
      {content}
    </div>
  )
}

// ShellElapsedBadge ticks a live "已运行 X" timer for a RUNNING command, driven
// client-side off the command's start time — no server frames needed for the
// clock. Replaced by the final durationMs badge when the command finishes.
function ShellElapsedBadge({ startedAtMs }: { startedAtMs: number }) {
  const _t = useT(NS)
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])
  const elapsedSec = Math.max(0, Math.floor((now - startedAtMs) / 1000))
  const label =
    elapsedSec >= 60
      ? `${Math.floor(elapsedSec / 60)}m${elapsedSec % 60 ? ` ${elapsedSec % 60}s` : ""}`
      : `${elapsedSec}s`
  return <span className="vtl-shell-badge shell-time">{_t("elapsed.ran")} {label}</span>
}

export {
  ToolResultView,
  ShellToolResultView,
  ToolResultRowView,
  ShellElapsedBadge,
}
