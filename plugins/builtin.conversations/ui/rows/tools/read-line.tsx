import * as React from "react"
import { FileMenuActions } from "../../flow/agent-conversation-flow/file-menu-actions"
import { CopyIcon, PanelRightIcon } from "lucide-react"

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
  FadeText,
  FlowRowLeadPrefix,
  FlowSideActionsContext,
  getFileDisplayName,
  isRunningToolEvent,
  ToolRunElapsed,
} from "../../modules/conversation-flow/api"

import { FileLabel } from "./file-label"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

// 读取 / 搜索 / 探索三种行（2026-12-01 用户定）：**都不下拉**。行里的文件名 / 文件夹名是链接（悬停下划线），
// 点了在侧边打开；和编辑行同一套链接与悬停加深的样式（.vtl-agent-link-line）。
//   - 读取：「读取 a.tsx, b.tsx」，点文件名开文件标签（带上读过的行段）。
//   - 搜索：搜的时候「搜索 <搜索词>」；搜完「搜索到 a.tsx, b.tsx, c.tsx…」（最多列 3 个，同一个文件只列一次），
//     点文件名开文件标签；搜索词留在整行的悬停提示里。一个都没搜到就是「搜索 <搜索词> 无结果」。
//   - 探索（read + 动作「探索」，文件都是文件夹）：「探索 components/conversation」，点文件夹名交给宿主
//     （openFolder：今天只打开右侧外栏的「文件」卡片，在目录里定位后面再做）。

const SEARCH_SHOWN_FILES = 3

function stripForFile(file: AgentConversationFlowFile): AgentConversationFlowFile {
  return { id: file.id, name: file.name, machineId: file.machineId, path: file.path, lines: file.lines }
}

function FileLinks({
  files,
  onOpen,
  fullName = false,
  folder = false,
}: {
  files: AgentConversationFlowFile[]
  onOpen?: (file: AgentConversationFlowFile) => void
  /** 照原样显示名字（文件夹用：「components/conversation」比只剩「conversation」说得清）。 */
  fullName?: boolean
  /** 这些是文件夹（名字前面画文件夹图标）。 */
  folder?: boolean
}) {
  const _t = useT(NS)
  return (
    <>
      {files.map((file, index) => {
        const raw = (file.name || file.path || "").replace(/[\\/]+$/, "")
        const label = fullName ? raw : getFileDisplayName(raw)
        const content = <FileLabel name={getFileDisplayName(raw)} label={label} folder={folder} />
        return (
          <React.Fragment key={file.id ?? `${file.path ?? file.name}-${index}`}>
            {index > 0 ? ", " : null}
            {onOpen ? (
              <ContextMenu>
                <Hint label={file.path ? _t("action.openPathSide", { path: file.path }) : _t("action.openSide")} side="top">
                  <ContextMenuTrigger asChild>
                    <button
                      type="button"
                      className="vtl-agent-line-link"
                      onClick={() => onOpen(file)}
                    >
                      {content}
                    </button>
                  </ContextMenuTrigger>
                </Hint>
                <ContextMenuContent menuTarget={{ kind: "conversations.read", id: file.path }} className="min-w-44">
                  <FileMenuActions path={file.path || raw} machineId={file.machineId} />
                  <ContextMenuItem onSelect={() => onOpen(file)}>
                    <PanelRightIcon />
                    {_t("action.openSide")}</ContextMenuItem>
                  {(file.path || raw) ? (
                    <ContextMenuItem
                      onSelect={() => {
                        void copyTextToClipboard(file.path || raw).then((ok) => {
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
            ) : (
              content
            )}
          </React.Fragment>
        )
      })}
    </>
  )
}

function LinkLine({
  event,
  verb,
  interactive,
  title,
  fade = "end",
  children,
}: {
  event: AgentConversationFlowEvent
  verb: string
  interactive: boolean
  title?: string
  /** 放不下时渐隐哪一头：文件名列表看开头（end），路径看结尾（start）。动词不参与渐隐。 */
  fade?: "start" | "end"
  children: React.ReactNode
}) {
  const running = isRunningToolEvent(event)
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <Hint label={title} side="top">
        <div
          className="vtl-agent-event-read-line vtl-agent-link-line"
          data-interactive={interactive ? "" : undefined}
        >
          <FlowRowLeadPrefix />
          <span className={cn(running && "vtl-shiny-text")}>{verb}</span>
          <ToolRunElapsed
            running={running}
            phase={event.toolPhase}
            startedAtMs={event.shellMeta?.startedAtMs || event.startedAtMs}
          />
          <FadeText side={fade}>{children}</FadeText>
        </div>
      </Hint>
    </article>
  )
}

function ReadFilesLine({
  event,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const files: AgentConversationFlowFile[] =
    event.files && event.files.length > 0
      ? event.files
      : event.title?.trim()
        ? [{ id: `${event.id}-f0`, name: event.title.trim(), path: event.title.trim() }]
        : []
  return (
    <LinkLine event={event} verb={event.actionLabel ? tl(event.actionLabel) : _t("verb.read")} interactive={Boolean(onOpenFile)}>
      <FileLinks
        files={files}
        onOpen={onOpenFile ? (file) => onOpenFile(stripForFile(file)) : undefined}
      />
    </LinkLine>
  )
}

function SearchLine({
  event,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const query = event.title?.trim() ?? ""
  if (isRunningToolEvent(event)) {
    return (
      <LinkLine event={event} verb={event.actionLabel ? tl(event.actionLabel) : _t("verb.search")} interactive={false}>
        {query}
      </LinkLine>
    )
  }
  // 同一个文件命中好几段只列一次。
  const seen = new Set<string>()
  const files = (event.files ?? []).filter((file) => {
    const key = (file.path ?? file.name ?? "").toLowerCase()
    if (!key || seen.has(key)) return false
    seen.add(key)
    return true
  })
  if (files.length === 0) {
    return (
      <LinkLine event={event} verb={event.actionLabel ? tl(event.actionLabel) : _t("verb.search")} interactive={false}>
        {query}
        <em className="vtl-agent-plain-change-counts">{_t("search.noResults")}</em>
      </LinkLine>
    )
  }
  const shown = files.slice(0, SEARCH_SHOWN_FILES)
  return (
    <LinkLine
      event={event}
      verb={_t("verb.searchFound")}
      interactive={Boolean(onOpenFile)}
      title={query ? _t("search.queryHint", { query }) : undefined}
    >
      <FileLinks
        files={shown}
        onOpen={onOpenFile ? (file) => onOpenFile(stripForFile(file)) : undefined}
      />
      {files.length > shown.length ? "…" : null}
    </LinkLine>
  )
}

function ExploreLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const { openFolder } = React.useContext(FlowSideActionsContext)
  const folders: AgentConversationFlowFile[] = event.files?.length
    ? event.files
    : event.title?.trim()
      ? [{ name: event.title.trim(), path: event.title.trim() }]
      : []
  return (
    <LinkLine event={event} verb={event.actionLabel ? tl(event.actionLabel) : _t("verb.explore")} interactive={Boolean(openFolder)} fade="start">
      <FileLinks
        files={folders}
        fullName
        folder
        onOpen={openFolder ? (folder) => openFolder((folder.path ?? folder.name ?? "").replace(/[\\/]+$/, "")) : undefined}
      />
    </LinkLine>
  )
}

export { ExploreLine, ReadFilesLine, SearchLine }
