// 轨迹里的一次子代理调用：任务、完整的提示词（或来往的消息）、结果。派出的子代理有子会话时，标题行右边一个看得见的
// 文字按钮：还活着（进行中 / 等待中）是「进入子会话」，已经结束是「在新标签页只读查看」——在这个会话的标签页区开一个
// 不带输入框的子会话标签。

import { BookOpenIcon, BotIcon, LogInIcon } from "lucide-react"
import { Button } from "@vantaloom/ui/components/button"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { type ConversationRecord, useConversationList } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { AgentMarkdown, type AgentConversationFlowEvent } from "../../../builtin.conversations/ui/modules/conversation-flow/api"
import { TraceDetailSection, TraceEmpty } from "../../../builtin.companion-trace/ui/modules/companion-trace/api"
import type { TraceDetailProps, TraceKindEntry } from "../../../builtin.companion-trace/ui/modules/companion-trace/extension-points"
import { CONVERSATION_TAB_KIND, type ConversationTabParams } from "../../../builtin.conversations/ui/modules/conversation/api"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import {
  isRunningEvent,
  subagentAction,
  subagentConversations,
  subagentDispatchInput,
  subagentName,
  subagentIssue,
  subagentAlive,
  subagentContextTokens,
  subagentResult,
} from "./subagent-model"

function SubagentDetail({ event, conversationId }: TraceDetailProps) {
  const _t = useT(NS)
  const children = subagentConversations(useConversationList(), conversationId, event.id)
  const child = children.length === 1 ? children[0] : undefined
  const issue = subagentIssue(event, child)
  const contextTokens = subagentContextTokens(child)
  const action = subagentAction(event)
  const input = subagentDispatchInput(event)
  const running = !issue && isRunningEvent(event)
  // 发消息与完成汇报：正文就是那条消息 / 那份汇报，按 Markdown 渲染。
  if (action === "message" || action === "messageParent" || action === "finish") {
    const body = input.prompt || ""
    return (
      <>
        {action === "message" && subagentName(event) ? (
          <TraceDetailSection label={_t("field.task")}>
            <p className="text-body text-foreground [overflow-wrap:anywhere]">{subagentName(event)}</p>
          </TraceDetailSection>
        ) : null}
        <TraceDetailSection label={_t(action === "finish" ? "field.result" : "field.message")} copy={body || undefined}>
          {body ? (
            <div className="text-body">
              <AgentMarkdown content={body} />
            </div>
          ) : (
            <TraceEmpty>—</TraceEmpty>
          )}
        </TraceDetailSection>
      </>
    )
  }
  const task = input.description || subagentName(event)
  const result = running || (issue && event.status === "done") ? "" : subagentResult(event)
  return (
    <>
      {children.length > 1 ? children.map((record) => (
        <div key={record.id} className="flex items-center gap-2">
          <span className="min-w-0 flex-1 truncate">{record.title}</span>
          <ChildAction conversationId={conversationId} child={record} />
        </div>
      )) : null}
      {task ? (
        <TraceDetailSection label={_t("field.task")} copy={task}>
          <p className="text-body whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{task}</p>
        </TraceDetailSection>
      ) : null}
      {input.prompt ? (
        <TraceDetailSection label={_t("field.prompt")} copy={input.prompt}>
          <p className="text-body whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{input.prompt}</p>
        </TraceDetailSection>
      ) : null}
      {running ? null : (
        <TraceDetailSection label={_t("field.result")} copy={result || undefined}>
          {issue ? (
            <p className={issue === "failed" ? "text-destructive" : "text-muted-foreground"}>{_t(`status.${issue}`)}</p>
          ) : null}
          {issue === "failed" && child && !result ? (
            <p className="text-label text-muted-foreground">{_t("status.failureHint")}</p>
          ) : null}
          {result ? (
            <div className="text-body">
              <AgentMarkdown content={result} />
            </div>
          ) : issue ? null : (
            <TraceEmpty>—</TraceEmpty>
          )}
        </TraceDetailSection>
      )}
      {contextTokens ? (
        <TraceDetailSection label={_t("field.contextTokens")}>
          <p className="text-body tabular-nums text-foreground">{contextTokens}</p>
        </TraceDetailSection>
      ) : null}
    </>
  )
}

/** 派出的子代理（有子会话）：活着就进入它，结束了就在这个会话的标签页区只读打开它。 */
function SubagentActions({ event, conversationId }: TraceDetailProps) {
  const children = subagentConversations(useConversationList(), conversationId, event.id)
  return children.length === 1 && children[0] ? <ChildAction conversationId={conversationId} child={children[0]} /> : null
}

function ChildAction({ conversationId, child }: { conversationId: string; child: ConversationRecord }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  if (subagentAlive(child)) {
    return (
      <Button type="button" size="xs" variant="ghost" onClick={() => ctx.shell.navigate(`/conversations/${child.id}`)}>
        <LogInIcon />
        {_t("action.enter")}
      </Button>
    )
  }
  return (
    <Button type="button" size="xs" variant="ghost" onClick={() => openReadOnlyTab(ctx, conversationId, child)}>
      <BookOpenIcon />
      {_t("action.readOnlyTab")}
    </Button>
  )
}

function openReadOnlyTab(ctx: ReturnType<typeof useWorkbench>, groupId: string, child: ConversationRecord) {
  const params: ConversationTabParams = { conversationId: child.id, title: child.title, readOnly: true }
  ctx.tabs.setPaneOpen(true)
  ctx.tabs.open(groupId, CONVERSATION_TAB_KIND, { key: `${child.id}:read-only`, params: { ...params } })
}

const searchText = (event: AgentConversationFlowEvent) => {
  const input = subagentDispatchInput(event)
  return [input.description, input.prompt, subagentResult(event)].filter(Boolean).join("\n")
}

export const SUBAGENT_TRACE_KIND: TraceKindEntry = {
  id: "subagent",
  kinds: ["subagent"],
  type: "subagent",
  filterOrder: 90,
  typeLabel: MESSAGES.zh["type.label"],
  verb: MESSAGES.zh["verb.dispatch"],
  icon: BotIcon,
  text: (event) => `${t(NS, `verb.${subagentAction(event)}`)} ${subagentName(event)}`.trim(),
  searchText,
  detail: (props) => <SubagentDetail {...props} />,
  actions: (props) => <SubagentActions {...props} />,
}
