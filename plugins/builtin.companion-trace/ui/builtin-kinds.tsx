// 轨迹插件自己登记的那几种调用（贡献列表 TRACE_KINDS）。和对话流的事件格式对应：命令、读取、搜索、编辑、
// 浏览器、子代理、同伴、技能、记忆、计划、审批、验证、思考、其他工具（MCP 等），外加回复、来信、系统提醒、错误、
// 运行状态与兜底。对话流合成的组本身不进轨迹（组里的调用会展开进来，见 model.ts）。

import {
  ActivityIcon,
  BrainIcon,
  AppWindowIcon,
  CheckCheckIcon,
  CircleDotIcon,
  DatabaseIcon,
  EyeIcon,
  GlobeIcon,
  ListChecksIcon,
  MailIcon,
  MessageSquareIcon,
  MessageSquareTextIcon,
  PencilIcon,
  PlugIcon,
  ScrollTextIcon,
  SearchIcon,
  ShieldCheckIcon,
  SparklesIcon,
  SquareTerminalIcon,
  TriangleAlertIcon,
  UsersIcon,
} from "lucide-react"

import { useWorkbench } from "@vantaloom/workbench-kernel"
import {
  type AgentConversationFlowEvent,
  AgentMarkdown,
  ShellCommandText,
  ShellOutputView,
} from "../../builtin.conversations/ui/modules/conversation-flow/api"
import { useConversations } from "../../builtin.conversations/ui/modules/conversation-data/api"
import { CONVERSATION_EVENTS } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { HeaderIconButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"

import {
  TraceCodeBlock,
  TraceDetailSection,
  TraceDiffBlock,
  TraceEmpty,
  TraceFileList,
} from "./detail-parts"
import { TRACE_KIND_ANY, type TraceDetailProps, type TraceKindEntry } from "./modules/companion-trace/extension-points"
import { firstLine, formatDuration } from "./model"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS, MESSAGES } from "./i18n"

/* -------------------------------------------------------------------------- */
/* 详情                                                                          */
/* -------------------------------------------------------------------------- */

const fileNames = (event: AgentConversationFlowEvent) =>
  (event.files ?? []).map((file) => file.name).join(", ")
const filePaths = (event: AgentConversationFlowEvent) =>
  (event.files ?? []).map((file) => file.path ?? file.name).join("\n")

function durationOf(event: AgentConversationFlowEvent): number | undefined {
  return event.shellMeta?.durationMs ?? event.durationMs
}

function GenericDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <>
      <TraceDetailSection label={_t("field.title")} copy={event.title}>
        <p className="text-body whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{event.title}</p>
      </TraceDetailSection>
      {event.detail ? (
        <TraceDetailSection label={_t("field.details")} copy={event.detail}>
          <TraceCodeBlock>{event.detail}</TraceCodeBlock>
        </TraceDetailSection>
      ) : null}
    </>
  )
}

function ShellDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  const conversations = useConversations()
  const meta = event.shellMeta
  const command = meta?.command ?? event.title
  const output = event.detail ?? ""
  const duration = durationOf(event)
  return (
    <>
      <TraceDetailSection label={_t("field.command")} copy={command} aside={meta?.cwd ? <span className="truncate font-mono">{meta.cwd}</span> : null}>
        <pre className="vtl-cmd-command">
          <ShellCommandText command={command} />
        </pre>
      </TraceDetailSection>
      <TraceDetailSection
        label={_t("field.output")}
        copy={output}
        aside={
          <>
            {typeof meta?.exitCode === "number" ? (
              <span className={meta.exitCode === 0 ? undefined : "text-destructive"}>{_t("field.exitCode")} {meta.exitCode}</span>
            ) : null}
            {duration ? <span>{formatDuration(duration)}</span> : null}
          </>
        }
      >
        {/* 全文按页从后端读（对话流的命令卡片同一个输出窗）；行内的 detail 只是截过的前 2KB。 */}
        {meta?.commandId || output ? (
          <div className="max-h-80 min-h-0 overflow-hidden rounded-lg border border-border/60">
            <ShellOutputView
              commandId={meta?.commandId}
              reader={conversations.readShellOutput}
              memoryKey={`trace:shell:${event.id}`}
              fallbackOutput={output}
              running={meta?.status === "running"}
              failed={typeof meta?.exitCode === "number" && meta.exitCode !== 0 && meta.stopReason !== "killed"}
            />
          </div>
        ) : (
          <TraceEmpty>{_t("field.noOutput")}</TraceEmpty>
        )}
      </TraceDetailSection>
    </>
  )
}

/** 思考：全文（Markdown），框里自己滚。 */
function ThoughtDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  const text = event.detail?.trim() ?? ""
  return (
    <TraceDetailSection label={_t("kind.thought")} copy={text} aside={event.durationMs ? <span>{formatDuration(event.durationMs)}</span> : null}>
      {text ? (
        <div className="max-h-96 overflow-y-auto text-body">
          <AgentMarkdown content={text} />
        </div>
      ) : (
        <TraceEmpty>{_t("field.noOutput")}</TraceEmpty>
      )}
    </TraceDetailSection>
  )
}


/** 命令：在对话的标签页里开一个「命令」标签（和命令卡片右上角的「在侧边打开」同一个事件）。 */
function ShellActions({ event, conversationId }: TraceDetailProps) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  return (
    <HeaderIconButton
      label={_t("action.openInTab")}
      onClick={() => ctx.emit(CONVERSATION_EVENTS.openCommand, { groupId: conversationId, event })}
    >
      <AppWindowIcon />
    </HeaderIconButton>
  )
}

function ReadDetail({ event, conversationId }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <TraceDetailSection label={_t("field.file")} copy={filePaths(event) || event.title}>
      <TraceFileList files={event.files ?? []} conversationId={conversationId} />
    </TraceDetailSection>
  )
}

function SearchDetail({ event, conversationId }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <>
      <TraceDetailSection label={_t("kind.search")} copy={event.title}>
        <TraceCodeBlock>{event.title}</TraceCodeBlock>
      </TraceDetailSection>
      <TraceDetailSection label={_t("section.resultsCount", { count: event.files?.length ?? 0 })} copy={filePaths(event)}>
        <TraceFileList files={event.files ?? []} conversationId={conversationId} />
      </TraceDetailSection>
      {event.detail ? (
        <TraceDetailSection label={_t("field.details")} copy={event.detail}>
          <TraceCodeBlock>{event.detail}</TraceCodeBlock>
        </TraceDetailSection>
      ) : null}
    </>
  )
}

function EditDetail({ event, conversationId }: TraceDetailProps) {
  const _t = useT(NS)
  const diff = event.diff ?? (event.files?.length === 1 ? event.files[0]!.diff : undefined)
  return (
    <>
      <TraceDetailSection label={_t("section.filesCount", { count: event.files?.length ?? 0 })} copy={filePaths(event)}>
        <TraceFileList files={event.files ?? []} conversationId={conversationId} open="diff" />
      </TraceDetailSection>
      {diff ? (
        <TraceDetailSection label={_t("field.changes")} copy={diff}>
          <TraceDiffBlock diff={diff} />
        </TraceDetailSection>
      ) : null}
    </>
  )
}

function MarkdownDetail({ label, text }: { label: string; text: string }) {
  return (
    <TraceDetailSection label={label} copy={text}>
      <div className="text-body">
        <AgentMarkdown content={text} />
      </div>
    </TraceDetailSection>
  )
}

function ReplyDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <>
      <MarkdownDetail label={_t("field.reply")} text={event.title} />
      {event.modelLabel ? (
        <TraceDetailSection label={_t("field.model")}>
          <span className="text-body text-foreground">{event.modelLabel}</span>
        </TraceDetailSection>
      ) : null}
    </>
  )
}

function UserDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <TraceDetailSection label={_t("field.userMessage")} copy={event.title}>
      <p className="text-body whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{event.title}</p>
    </TraceDetailSection>
  )
}

function MailDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  const body = event.detail || event.title
  return (
    <>
      {event.mailFrom ? (
        <TraceDetailSection label={_t("field.sender")}>
          <span className="text-body text-foreground">{event.mailFrom}</span>
        </TraceDetailSection>
      ) : null}
      <MarkdownDetail label={_t("field.body")} text={body} />
    </>
  )
}

/** 压缩上下文：前后 token（智能体实测）、怎么触发的、留在上下文里的摘要。 */
function CompactionDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  const info = event.compaction
  // 上下文里那份摘要外面包着一层 <compacted_context_summary> 标签（给模型认的），给人看时去掉。
  const summary = info?.summary
    ?.replace(/^\s*<compacted_context_summary>\s*/, "")
    .replace(/\s*<\/compacted_context_summary>\s*$/, "")
  const tokens =
    info?.preTokens && info.postTokens
      ? `${info.preTokens.toLocaleString()} → ${info.postTokens.toLocaleString()}`
      : event.detail
  return (
    <>
      {tokens ? (
        <TraceDetailSection label={_t("field.compactTokens")}>
          <span className="text-body tabular-nums text-foreground">{tokens}</span>
        </TraceDetailSection>
      ) : null}
      {info?.trigger ? (
        <TraceDetailSection label={_t("field.compactTrigger")}>
          <span className="text-body text-foreground">
            {/* 只有手动压缩报 manual；auto 之外还有智能体自己压缩时报的名字（codex、claude、overflow…）。 */}
            {info.trigger === "manual" ? _t("compact.triggerManual") : _t("compact.triggerAuto")}
          </span>
        </TraceDetailSection>
      ) : null}
      {summary ? <MarkdownDetail label={_t("field.compactSummary")} text={summary} /> : null}
    </>
  )
}

function ErrorDetail({ event }: TraceDetailProps) {
  const _t = useT(NS)
  return (
    <>
      <TraceDetailSection label={_t("kind.error")} copy={event.title} aside={event.httpStatus ? `HTTP ${event.httpStatus}` : null}>
        <p className="text-body whitespace-pre-wrap text-destructive [overflow-wrap:anywhere]">{event.title}</p>
      </TraceDetailSection>
      {event.detail ? (
        <TraceDetailSection label={_t("field.details")} copy={event.detail}>
          <TraceCodeBlock>{event.detail}</TraceCodeBlock>
        </TraceDetailSection>
      ) : null}
    </>
  )
}

/* -------------------------------------------------------------------------- */
/* 条目                                                                          */
/* -------------------------------------------------------------------------- */

const titleText = (event: AgentConversationFlowEvent) => firstLine(event.title)
const labelled = (event: AgentConversationFlowEvent) => {
  const title = firstLine(event.title)
  return event.actionLabel && !title.startsWith(event.actionLabel) ? `${event.actionLabel} ${title}` : title
}

export const BUILTIN_TRACE_KINDS: TraceKindEntry[] = [
  // 不进轨迹：跑完的标记、对话流合成的组（组里的调用由 model.ts 展开进来）。
  { id: "hidden", kinds: ["done", "roundgroup"], hidden: true, type: "hidden", typeLabel: "", verb: "", icon: CircleDotIcon, text: () => "" },
  // 思考也算一步：一行是它的第一句，详情是全文。
  {
    id: "thought",
    kinds: ["thought"],
    type: "thought", filterOrder: 85,
    typeLabel: MESSAGES.zh["kind.thought"],
    verb: MESSAGES.zh["kind.thought"],
    icon: BrainIcon,
    text: (event) => firstLine(event.detail ?? "") || titleText(event),
    searchText: (event) => event.detail ?? "",
    detail: ThoughtDetail,
  },

  { id: "user", kinds: ["user"], type: "user", typeLabel: MESSAGES.zh["field.userMessage"], verb: MESSAGES.zh["field.userMessage"], icon: MessageSquareIcon, text: titleText, detail: UserDetail },
  {
    id: "mail",
    kinds: ["system-note"],
    order: 10,
    match: (event) => event.noteKind === "mail" || Boolean(event.wakeAnchor || event.mailFrom),
    type: "mail", filterOrder: 210,
    typeLabel: MESSAGES.zh["kind.peerMail"],
    verb: MESSAGES.zh["kind.peerMail"],
    icon: MailIcon,
    text: (event) => {
      const body = firstLine(event.detail || event.title)
      return event.mailFrom ? `${event.mailFrom}：${body}` : body
    },
    searchText: (event) => event.detail ?? "",
    detail: MailDetail,
  },
  { id: "note", kinds: ["system-note"], order: 20, type: "note", filterOrder: 220, typeLabel: MESSAGES.zh["kind.systemNotice"], verb: MESSAGES.zh["kind.systemNotice"], icon: ScrollTextIcon, text: titleText, searchText: (event) => event.detail ?? "" },

  {
    id: "shell",
    kinds: ["tool"],
    order: 10,
    match: (event) => Boolean(event.shellMeta) || event.actionLabel === t(NS, "kind.shell"),
    type: "shell", filterOrder: 10, filterCore: true,
    typeLabel: MESSAGES.zh["field.command"],
    verb: MESSAGES.zh["verb.shell"],
    icon: SquareTerminalIcon,
    mono: true,
    text: (event) => (event.shellMeta?.command ?? event.title).split("\n")[0]!,
    searchText: (event) => `${event.shellMeta?.command ?? ""}\n${event.detail ?? ""}`,
    detail: ShellDetail,
    actions: ShellActions,
  },
  { id: "tool", kinds: ["tool"], order: 20, type: "tool", filterOrder: 60, filterCore: true, typeLabel: MESSAGES.zh["kind.otherTool"], verb: MESSAGES.zh["verb.otherTool"], icon: PlugIcon, text: labelled, searchText: (event) => event.detail ?? "" },

  { id: "read", kinds: ["read"], type: "read", filterOrder: 30, filterCore: true, typeLabel: MESSAGES.zh["kind.read"], verb: MESSAGES.zh["verb.read"], icon: EyeIcon, text: (event) => fileNames(event) || titleText(event), searchText: filePaths, detail: ReadDetail },
  { id: "search", kinds: ["search"], type: "search", filterOrder: 50, filterCore: true, typeLabel: MESSAGES.zh["kind.search"], verb: MESSAGES.zh["kind.search"], icon: SearchIcon, mono: true, text: titleText, searchText: filePaths, detail: SearchDetail },
  { id: "edit", kinds: ["change"], type: "edit", filterOrder: 20, filterCore: true, typeLabel: MESSAGES.zh["kind.edit"], verb: MESSAGES.zh["verb.edit"], icon: PencilIcon, text: (event) => fileNames(event) || titleText(event), searchText: filePaths, detail: EditDetail },
  { id: "browser", kinds: ["browser"], type: "browser", filterOrder: 40, filterCore: true, typeLabel: MESSAGES.zh["kind.browser"], verb: MESSAGES.zh["verb.browser"], icon: GlobeIcon, text: labelled, searchText: (event) => event.detail ?? "" },
  // 子代理调用（kind subagent）由 builtin.subagents 登记。
  { id: "peer", kinds: ["agent"], type: "peer", filterOrder: 95, typeLabel: MESSAGES.zh["kind.peer"], verb: MESSAGES.zh["verb.peer"], icon: UsersIcon, text: labelled },
  { id: "skill", kinds: ["skill"], type: "skill", filterOrder: 75, typeLabel: MESSAGES.zh["kind.skill"], verb: MESSAGES.zh["verb.skill"], icon: SparklesIcon, text: labelled },
  { id: "memory", kinds: ["memory"], type: "memory", filterOrder: 70, filterCore: true, typeLabel: MESSAGES.zh["kind.memory"], verb: MESSAGES.zh["verb.memory"], icon: DatabaseIcon, text: labelled },
  {
    id: "plan",
    kinds: ["plan", "plan-task", "plan-question", "plan-approval", "plan-compact", "plan-answer", "plan-decision", "task"],
    type: "plan", filterOrder: 80, filterCore: true,
    typeLabel: MESSAGES.zh["kind.plan"],
    verb: MESSAGES.zh["verb.plan"],
    icon: ListChecksIcon,
    text: labelled,
  },
  { id: "approval", kinds: ["approval"], type: "approval", filterOrder: 100, typeLabel: MESSAGES.zh["kind.approval"], verb: MESSAGES.zh["verb.approval"], icon: ShieldCheckIcon, text: labelled },
  { id: "verify", kinds: ["verify"], type: "verify", filterOrder: 105, typeLabel: MESSAGES.zh["kind.verify"], verb: MESSAGES.zh["kind.verify"], icon: CheckCheckIcon, text: labelled },

  { id: "reply", kinds: ["assistant"], type: "reply", filterOrder: 200, typeLabel: MESSAGES.zh["field.reply"], verb: MESSAGES.zh["field.reply"], icon: MessageSquareTextIcon, text: titleText, searchText: (event) => event.title, detail: ReplyDetail },
  { id: "error", kinds: ["error"], type: "error", filterOrder: 230, typeLabel: MESSAGES.zh["kind.error"], verb: MESSAGES.zh["verb.error"], icon: TriangleAlertIcon, text: titleText, searchText: (event) => event.detail ?? "", detail: ErrorDetail },
  {
    id: "compression",
    kinds: ["compression"],
    type: "runtime", filterOrder: 240,
    typeLabel: MESSAGES.zh["kind.runtime"],
    verb: MESSAGES.zh["kind.compaction"],
    icon: ActivityIcon,
    text: titleText,
    detail: CompactionDetail,
  },
  {
    id: "runtime",
    kinds: ["quota-wait", "limit", "context-inherited"],
    type: "runtime", filterOrder: 240,
    typeLabel: MESSAGES.zh["kind.runtime"],
    verb: MESSAGES.zh["kind.runtime"],
    icon: ActivityIcon,
    text: titleText,
  },

  // 兜底：认不出的事件（新的 kind、插件自己的）也出一行，不吞掉。
  { id: "other", kinds: [TRACE_KIND_ANY], order: 1000, type: "other", filterOrder: 1000, typeLabel: MESSAGES.zh["kind.other"], verb: MESSAGES.zh["kind.event"], icon: CircleDotIcon, text: labelled, detail: GenericDetail },
]

export { GenericDetail as TraceGenericDetail }
