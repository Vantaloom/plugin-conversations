import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { SearchIcon } from "lucide-react"

import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@vantaloom/ui/components/dialog"

import type {
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
} from "./types"
import { getFileDisplayName } from "./types"
import { FileTypeIcon } from "@vantaloom/plugin-sdk/shared/file-icons"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// 批量文件改动明细弹窗：一次工具调用改动超过阈值（见
// COLLAPSED_CHANGE_FILES_THRESHOLD）时，对话流里只渲染一条汇总条目，点击打开
// 本弹窗看逐文件明细。行渲染走 @tanstack/react-virtual——几百上千个文件也只挂
// 几十个 DOM 节点，滚动/筛选保持流畅。

// COLLAPSED_CHANGE_FILES_THRESHOLD：单次工具调用的文件条目超过该数即折叠。
export const COLLAPSED_CHANGE_FILES_THRESHOLD = 10

const CHANGE_FILE_ROW_HEIGHT = 34

// openFlowFile 用事件级兜底字段补全后再交给 onOpenFile（与 ChangeEventLine 单
// 行点击的语义完全一致）。
export function openFlowFile(
  event: AgentConversationFlowEvent,
  file: AgentConversationFlowFile,
  onOpenFile?: (file: AgentConversationFlowFile) => void
) {
  onOpenFile?.({
    ...file,
    diff: file.diff ?? event.diff,
    kind: file.kind ?? "diff",
    mutationId: file.mutationId ?? event.mutationId,
  })
}

// changeTotals 汇总一批文件的 +/- 行数（事件级总数优先——后端已经算过）。
export function changeTotals(
  event: AgentConversationFlowEvent,
  files: AgentConversationFlowFile[]
): { additions?: number; deletions?: number } {
  if (
    typeof event.additions === "number" ||
    typeof event.deletions === "number"
  ) {
    return { additions: event.additions, deletions: event.deletions }
  }
  let additions: number | undefined
  let deletions: number | undefined
  for (const file of files) {
    if (typeof file.additions === "number") {
      additions = (additions ?? 0) + file.additions
    }
    if (typeof file.deletions === "number") {
      deletions = (deletions ?? 0) + file.deletions
    }
  }
  return { additions, deletions }
}

export function ChangeFilesDialog({
  open,
  onOpenChange,
  event,
  files,
  onOpenFile,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  event: AgentConversationFlowEvent
  files: AgentConversationFlowFile[]
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const [query, setQuery] = React.useState("")
  React.useEffect(() => {
    if (!open) {
      setQuery("")
    }
  }, [open])

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) {
      return files
    }
    return files.filter((file) =>
      `${file.name ?? ""} ${file.path ?? ""}`.toLowerCase().includes(q)
    )
  }, [files, query])

  const scrollRef = React.useRef<HTMLDivElement | null>(null)
  const virtualizer = useVirtualizer({
    count: filtered.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => CHANGE_FILE_ROW_HEIGHT,
    overscan: 12,
  })

  const totals = changeTotals(event, files)

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle className="text-lead">
            {event.actionLabel || _t("fileList.changed")}{_t("fileList.verbSuffix")} {files.length}  {_t("fileList.filesSuffix")}{typeof totals.additions === "number" ||
            typeof totals.deletions === "number" ? (
              <span className="ml-2 font-normal text-label text-muted-foreground">
                {typeof totals.additions === "number" ? (
                  <span className="text-success-ink">
                    +{totals.additions}
                  </span>
                ) : null}{" "}
                {typeof totals.deletions === "number" ? (
                  <span className="text-destructive">
                    -{totals.deletions}
                  </span>
                ) : null}
              </span>
            ) : null}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {_t("fileList.desc")}</DialogDescription>
        </DialogHeader>
        <DialogBody className="gap-3">
        <label className="flex h-8 shrink-0 items-center gap-2 rounded-lg border border-border bg-background px-2.5 transition-colors focus-within:border-ring/60">
          <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={_t("fileList.filterPlaceholder")}
            className="h-full w-full bg-transparent text-body outline-none placeholder:text-muted-foreground"
          />
          <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
            {filtered.length}/{files.length}
          </span>
        </label>
        <div
          ref={scrollRef}
          className="max-h-[min(60vh,560px)] min-h-40 overflow-y-auto rounded-xl border border-border"
        >
          {filtered.length === 0 ? (
            <p className="px-3 py-6 text-center text-label text-muted-foreground">
              {_t("fileList.noMatch")}</p>
          ) : (
            <div
              style={{
                height: virtualizer.getTotalSize(),
                position: "relative",
                width: "100%",
              }}
            >
              {virtualizer.getVirtualItems().map((item) => {
                const file = filtered[item.index]
                if (!file) {
                  return null
                }
                const canOpen = Boolean(file.diff ?? event.diff)
                const name = getFileDisplayName(
                  file.name || file.path || event.title
                )
                const path =
                  file.path && getFileDisplayName(file.path) !== file.path
                    ? file.path
                    : undefined
                return (
                  <button
                    key={file.id ?? `${item.index}-${file.path ?? file.name}`}
                    type="button"
                    disabled={!canOpen}
                    className="absolute left-0 flex w-full items-center gap-2 px-3 text-left transition-colors hover:bg-muted/60 disabled:cursor-default disabled:hover:bg-transparent"
                    style={{
                      top: 0,
                      height: item.size,
                      transform: `translateY(${item.start}px)`,
                    }}
                    onClick={() => {
                      if (!canOpen) {
                        return
                      }
                      onOpenChange(false)
                      openFlowFile(event, file, onOpenFile)
                    }}
                  >
                    <FileTypeIcon name={name} className="size-4 shrink-0" />
                    <span className="shrink-0 text-body">{name}</span>
                    {path ? (
                      <span className="min-w-0 flex-1 truncate text-caption text-muted-foreground">
                        {path}
                      </span>
                    ) : (
                      <span className="flex-1" />
                    )}
                    <span className="shrink-0 text-caption tabular-nums">
                      {typeof file.additions === "number" ? (
                        <span className="text-success-ink">
                          +{file.additions}
                        </span>
                      ) : null}{" "}
                      {typeof file.deletions === "number" ? (
                        <span className="text-destructive">
                          -{file.deletions}
                        </span>
                      ) : null}
                      {file.meta &&
                      typeof file.additions !== "number" &&
                      typeof file.deletions !== "number" ? (
                        <span className="text-muted-foreground">
                          {file.meta}
                        </span>
                      ) : null}
                    </span>
                  </button>
                )
              })}
            </div>
          )}
        </div>
        </DialogBody>
      </DialogContent>
    </Dialog>
  )
}
