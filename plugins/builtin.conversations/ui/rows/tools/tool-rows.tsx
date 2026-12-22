import { FileDiffIcon } from "lucide-react"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import {
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  type AgentDeliverableContext,
  browserCategoryAction,
  DeliverableImage,
  ExpandableEventLine,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  getFileDisplayName,
  ToolResultView,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { ChangeCounts } from "./change-line"
import { NS } from "./i18n"

/** 命令 / 带输出的读取：可展开的一行，展开是命令卡片（命令 + 输出）或结果列表。 */
export function ToolResultRow({
  event,
  autoOpen,
  onOpenFile,
}: {
  event: AgentConversationFlowEvent
  autoOpen: boolean
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const changed = event.shellMeta ? (event.files ?? []).filter((f) => f.mutationId) : []
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <ExpandableEventLine
        event={event}
        autoOpen={autoOpen}
        trailing={changed.length > 0 ? <CommandChangesMenu files={changed} onOpenFile={onOpenFile} /> : undefined}
      >
        <ToolResultView event={event} onOpenFile={onOpenFile} />
      </ExpandableEventLine>
    </article>
  )
}

/** 命令改了文件（文件历史比出来的）：行尾「+N −M」，点开列出改了哪些文件，点一个在侧边看它的 diff。 */
function CommandChangesMenu({
  files,
  onOpenFile,
}: {
  files: AgentConversationFlowFile[]
  onOpenFile?: (file: AgentConversationFlowFile) => void
}) {
  const _t = useT(NS)
  let additions = 0
  let deletions = 0
  for (const f of files) {
    additions += f.additions ?? 0
    deletions += f.deletions ?? 0
  }
  return (
    <DropdownMenu>
      <Hint label={_t("action.commandChanges")} side="top">
        <DropdownMenuTrigger asChild>
          <button type="button" className="vtl-agent-plain-change-counts vtl-agent-line-link">
            <ChangeCounts additions={additions} deletions={deletions} />
          </button>
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent align="start" className={MENU_CONTENT_CLASS}>
        {files.map((f) => (
          <DropdownMenuItem
            key={f.id ?? f.path ?? f.name}
            disabled={!onOpenFile}
            onSelect={() => onOpenFile?.({ ...f, kind: "diff" })}
          >
            <FileDiffIcon />
            <span className="min-w-0 flex-1 truncate">{getFileDisplayName(f.name || f.path || "")}</span>
            <em className="vtl-agent-plain-change-counts">
              <ChangeCounts additions={f.additions} deletions={f.deletions} />
            </em>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** 浏览器调用的一行（从旧版 misc-lines 原样搬来）。 */
// BrowserEventLine renders a vantaloom_browser tool-call event with the SAME
// single-line + click-to-expand chrome as the plan / read / command tool lines:
// a bold「浏览」category followed by a concise action; the expanded area shows
// the event detail (e.g. the resulting element tree / action message).
function BrowserEventLine({
  event,
  deliverable,
}: {
  event: AgentConversationFlowEvent
  deliverable?: AgentDeliverableContext
}) {
  const _t = useT(NS)
  // 展开态归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id)
  const { category, action } = browserCategoryAction(event)
  const detail = event.detail?.trim() ?? ""
  const hasExpandable = Boolean(detail)
  // A screenshot is the whole point of the action — render it inline (not gated
  // behind expand) using the SAME deliverable image pipeline (/v1/files/raw via
  // resolveImageSrc + <DeliverableImage>), so it never bloats the model context.
  const shotPath = event.screenshotPath?.trim()
  const shotSrc = shotPath
    ? (deliverable?.resolveImageSrc?.(shotPath) ?? shotPath)
    : ""

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton
        expandable={hasExpandable}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span>{category}</span>
        {action}
      </FlowLineButton>
      {hasExpandable ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open
              ? "translate-y-0 grid-rows-[1fr] opacity-100"
              : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <div className={EXPANDED_TOOL_DETAIL_CLASS}>
              <p className="break-words whitespace-pre-wrap">{detail}</p>
            </div>
          </div>
        </div>
      ) : null}
      {shotSrc ? (
        <div className="mt-1.5">
          <DeliverableImage src={shotSrc} alt={_t("browser.screenshot")} />
        </div>
      ) : null}
    </article>
  )
}

export { BrowserEventLine }
