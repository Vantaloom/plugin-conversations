// 轨迹详情区的积木：一段（标签 + 复制按钮）、代码 / 输出块、可点的文件列表、一排小事实。内置的那些调用用它们
// 画详情；外部 agent（ACP）插件登记自己的工具时也用同一套（经 api.ts），详情才长得一样。

import * as React from "react"
import { CheckIcon, CopyIcon } from "lucide-react"

import { DiffStat } from "@vantaloom/ui/components/diff-stat"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { fileTypeIcon } from "@vantaloom/plugin-sdk/shared/file-icons"
import type { AgentConversationFlowFile } from "../../builtin.conversations/ui/modules/conversation-flow/api"
import { CONVERSATION_EVENTS } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export function CopyButton({ text, label, className }: { text: string; label?: string; className?: string }) {
  const _t = useT(NS)
  const resolvedLabel = label ?? _t("action.copy")
  const [copied, setCopied] = React.useState(false)
  React.useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 1200)
    return () => clearTimeout(timer)
  }, [copied])
  return (
    <Hint label={copied ? _t("action.copied") : resolvedLabel} side="top">
      <button
        type="button"
        aria-label={copied ? _t("action.copied") : resolvedLabel}
        onClick={() => {
          void navigator.clipboard?.writeText(text).then(() => setCopied(true), () => {})
        }}
        className={cn(
          "grid size-6 place-items-center rounded-md border border-border bg-background text-muted-foreground transition-colors hover:bg-muted hover:text-foreground [&_svg]:size-3.5",
          className
        )}
      >
        {copied ? <CheckIcon className="text-success-ink" /> : <CopyIcon />}
      </button>
    </Hint>
  )
}

/** 详情里的一段：小标签、内容，右上角可以带复制按钮；aside 是标签行右边的小字（退出码、用时…）。 */
export function TraceDetailSection({
  label,
  copy,
  aside,
  children,
}: {
  label: string
  copy?: string
  aside?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className="relative border-b border-border px-2.5 py-1.5 last:border-b-0">
      <div className={cn("flex h-5 items-center gap-2", copy !== undefined && copy !== "" && "pr-7")}>
        <span className="shrink-0 text-label text-muted-foreground">{label}</span>
        {aside ? (
          <span className="ml-auto flex min-w-0 items-center gap-2 truncate text-label text-muted-foreground tabular-nums">
            {aside}
          </span>
        ) : null}
      </div>
      {children}
      {copy !== undefined && copy !== "" ? <CopyButton text={copy} className="absolute top-1 right-1.5" /> : null}
    </section>
  )
}

/** 等宽的一块（输出、参数、原文）：保留换行，长行折到下一行。 */
export function TraceCodeBlock({ children, className }: { children: React.ReactNode; className?: string }) {
  return (
    <pre
      className={cn(
        "m-0 whitespace-pre-wrap font-mono text-label leading-[18px] text-foreground/90 [overflow-wrap:anywhere]",
        className
      )}
    >
      {children}
    </pre>
  )
}

export function TraceEmpty({ children }: { children: React.ReactNode }) {
  return <p className="text-label leading-[18px] text-muted-foreground">{children}</p>
}

/**
 * 文件列表：点一行在对话的标签页里打开（文件 → 「文件」标签，open="diff" → 「改动」标签）。
 * 动作经对话的 Cordis 事件发出去，没人接就什么都不发生。
 */
export function TraceFileList({
  files,
  conversationId,
  open = "file",
}: {
  files: readonly AgentConversationFlowFile[]
  conversationId: string
  open?: "file" | "diff"
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  if (files.length === 0) return <TraceEmpty>{_t("empty.noFiles")}</TraceEmpty>
  return (
    <ul className="-mx-1 flex flex-col">
      {files.map((file, index) => {
        const path = file.path ?? file.name
        const dir = path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : ""
        const Icon = fileTypeIcon(file.name)
        return (
          <li key={file.id ?? `${path}-${index}`}>
            <Hint label={path} side="left">
              <button
                type="button"
                onClick={() =>
                  ctx.emit(
                    open === "diff" ? CONVERSATION_EVENTS.openDiff : CONVERSATION_EVENTS.openFile,
                    conversationId,
                    open === "diff" ? { ...file, kind: "diff" } : file
                  )
                }
                className="flex h-6 w-full min-w-0 items-center gap-2 rounded px-1 text-left hover:bg-muted"
              >
                <Icon className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="shrink-0 text-body text-foreground">{file.name}</span>
                {dir ? <span className="min-w-0 truncate text-label text-muted-foreground/70">{dir}</span> : null}
                <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
                  {file.lines ? (
                    <span className="font-mono text-label text-muted-foreground tabular-nums">{file.lines}</span>
                  ) : null}
                  <DiffStat additions={file.additions} deletions={file.deletions} className="gap-1 font-mono text-micro" />
                </span>
              </button>
            </Hint>
          </li>
        )
      })}
    </ul>
  )
}

/** 一段 diff 文本：+ / − 行着色。 */
export function TraceDiffBlock({ diff }: { diff: string }) {
  return (
    <pre className="m-0 whitespace-pre-wrap font-mono text-label leading-[18px] [overflow-wrap:anywhere]">
      {diff.split("\n").map((line, index) => (
        <span
          key={index}
          className={cn(
            "block",
            line.startsWith("+") && !line.startsWith("+++")
              ? "bg-success/10 text-success-ink"
              : line.startsWith("-") && !line.startsWith("---")
                ? "bg-destructive/10 text-destructive"
                : line.startsWith("@@")
                  ? "text-info-ink"
                  : "text-foreground/80"
          )}
        >
          {line || " "}
        </span>
      ))}
    </pre>
  )
}

/**
 * 一串「名字 · 值」（调查模式的时间线、调用参数、环境）：值是等宽字，可整段选中复制；没有值的那一行不显示。
 * hint 是值后面的灰字（「+1.2s 参数流入」这类）。
 */
export function TraceKeyValues({
  rows,
}: {
  rows: readonly { label: string; value?: React.ReactNode; hint?: React.ReactNode }[]
}) {
  const _t = useT(NS)
  const shown = rows.filter((row) => row.value !== undefined && row.value !== null && row.value !== "")
  if (shown.length === 0) return <TraceEmpty>{_t("empty.noRecords")}</TraceEmpty>
  return (
    <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 text-label leading-[18px]">
      {shown.map((row) => (
        <React.Fragment key={row.label}>
          <dt className="text-muted-foreground">{row.label}</dt>
          <dd className="m-0 min-w-0 font-mono text-foreground/90 [overflow-wrap:anywhere]">
            {row.value}
            {row.hint ? <span className="ml-2 font-sans text-muted-foreground">{row.hint}</span> : null}
          </dd>
        </React.Fragment>
      ))}
    </dl>
  )
}
