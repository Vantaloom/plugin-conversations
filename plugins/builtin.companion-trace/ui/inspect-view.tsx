// 轨迹详情的「调查模式」（详情标题行的眼镜按钮）：不看规整后的样子，看这次调用的原始输入 / 输出，以及排查问题
// 要的一串参数——时间线（参数开始流入 → 参数完整 → 过审批 → 开始执行 → 结束）、调用身份、当时的环境、原始事件。
// 每一段都能复制。数据来自事件的 diagnostics（后端 / ACP 运行时原样填）与事件自己的字段；没有的就不显示，不猜。


import type { AgentConversationFlowEvent } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { TraceCodeBlock, TraceDetailSection, TraceEmpty, TraceKeyValues } from "./detail-parts"
import { byteLength, formatBytes, formatDuration, preciseTime, prettyJson, traceStatus } from "./model"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

interface Row {
  label: string
  value?: string
  hint?: string
}

const rowsText = (rows: readonly Row[]) =>
  rows
    .filter((row) => row.value)
    .map((row) => `${row.label}: ${row.value}${row.hint ? `（${row.hint}）` : ""}`)
    .join("\n")

const str = (value: unknown) => (value === undefined || value === null || value === "" ? undefined : String(value))

/** 调查模式里「复制全部」复制的东西：整条事件（含 diagnostics），JSON。 */
export function inspectionText(event: AgentConversationFlowEvent): string {
  return JSON.stringify(event, null, 2)
}

export function TraceInspectView({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const d = event.diagnostics
  const shell = event.shellMeta
  const running = traceStatus(event) === "running"
  const input = d?.rawInput ? prettyJson(d.rawInput) : undefined
  const output = d?.rawOutput ?? (event.kind === "tool" ? event.detail : undefined)

  const t = d?.timing ?? {}
  const executionStartedAt = t.executionStartedAt ?? event.startedAtMs ?? shell?.startedAtMs
  const since = (at: number | undefined, from: number | undefined, label: string) =>
    at !== undefined && from !== undefined ? `${label} ${formatDuration(Math.max(0, at - from))}` : undefined
  const timeline: Row[] = [
    { label: _t("inspect.inputStarted"), value: t.inputStartedAt ? preciseTime(t.inputStartedAt) : undefined },
    { label: _t("inspect.inputCompleted"), value: t.inputCompletedAt ? preciseTime(t.inputCompletedAt) : undefined, hint: since(t.inputCompletedAt, t.inputStartedAt, _t("inspect.streamTook")) },
    { label: _t("inspect.approved"), value: t.approvedAt ? preciseTime(t.approvedAt) : undefined, hint: since(t.approvedAt, t.inputCompletedAt, _t("inspect.waited")) },
    {
      label: _t("inspect.execStarted"),
      value: executionStartedAt ? preciseTime(executionStartedAt) : undefined,
      hint: since(executionStartedAt, t.approvedAt ?? t.inputCompletedAt, _t("inspect.elapsed")),
    },
    { label: _t("inspect.finished"), value: t.completedAt ? preciseTime(t.completedAt) : running ? _t("inspect.stillRunning") : undefined, hint: since(t.completedAt, executionStartedAt, _t("inspect.execTook")) },
    { label: _t("inspect.eventTime"), value: event.createdAt ? preciseTime(event.createdAt) : undefined },
  ]
  const end = t.completedAt
  const totals = [
    t.inputStartedAt !== undefined && t.inputCompletedAt !== undefined ? _t("inspect.inputStream", { dur: formatDuration(t.inputCompletedAt - t.inputStartedAt) }) : null,
    executionStartedAt !== undefined && end !== undefined ? _t("inspect.execDur", { dur: formatDuration(end - executionStartedAt) }) : null,
    t.inputStartedAt !== undefined && end !== undefined ? _t("inspect.totalDur", { dur: formatDuration(end - t.inputStartedAt) }) : null,
  ].filter(Boolean)

  const call: Row[] = [
    { label: _t("inspect.tool"), value: d?.toolName },
    { label: _t("inspect.callId"), value: d?.toolCallId ?? event.callIds?.join(", ") },
    { label: _t("kind.event"), value: `${event.kind} · ${event.id}` },
    { label: _t("inspect.runId"), value: event.runId },
    { label: _t("inspect.turn"), value: str(event.round) },
    { label: _t("inspect.phase"), value: event.toolPhase },
    { label: _t("inspect.status"), value: event.status },
    { label: _t("field.exitCode"), value: str(shell?.exitCode) },
    { label: _t("inspect.stopReason"), value: shell?.stopReason },
    { label: _t("inspect.commandId"), value: shell?.commandId },
    { label: _t("inspect.logId"), value: shell?.logId },
    { label: _t("inspect.diffId"), value: event.mutationId ?? shell?.mutationId },
    { label: _t("inspect.interrupted"), value: event.interruption },
    { label: _t("field.model"), value: event.modelRef },
    { label: _t("inspect.mode"), value: event.mode },
    { label: _t("inspect.inputSize"), value: d?.rawInput ? formatBytes(byteLength(d.rawInput)) : undefined },
    {
      label: _t("inspect.outputSize"),
      value: output ? formatBytes(d?.rawOutputBytes ?? byteLength(output)) : undefined,
      hint: d?.outputTruncated ? _t("inspect.truncated") : undefined,
    },
  ]

  const environment: Row[] = Object.entries(d?.environment ?? {}).map(([label, value]) => ({ label, value }))
  if (shell?.cwd && !environment.some((row) => row.value === shell.cwd)) {
    environment.push({ label: _t("inspect.cwd"), value: shell.cwd })
  }

  const raw = inspectionText(event)

  return (
    <>
      <TraceDetailSection label={_t("inspect.rawInput")} copy={input ?? ""}>
        {input ? <TraceCodeBlock>{input}</TraceCodeBlock> : <TraceEmpty>{_t("inspect.noRawInput")}</TraceEmpty>}
      </TraceDetailSection>
      <TraceDetailSection label={_t("inspect.rawOutput")} copy={output ?? ""}>
        {output ? (
          <TraceCodeBlock>{output}</TraceCodeBlock>
        ) : (
          <TraceEmpty>{running ? _t("inspect.runningNoOutput") : _t("inspect.noRawOutput")}</TraceEmpty>
        )}
      </TraceDetailSection>
      <TraceDetailSection label={_t("inspect.timeline")} copy={rowsText(timeline)} aside={totals.join(" · ")}>
        <TraceKeyValues rows={timeline} />
      </TraceDetailSection>
      <TraceDetailSection label={_t("inspect.invocation")} copy={rowsText(call)}>
        <TraceKeyValues rows={call} />
      </TraceDetailSection>
      <TraceDetailSection label={_t("inspect.environment")} copy={rowsText(environment)}>
        <TraceKeyValues rows={environment} />
      </TraceDetailSection>
      <TraceDetailSection label={_t("inspect.rawEvent")} copy={raw} aside={formatBytes(byteLength(raw))}>
        <details className="group/raw">
          <summary className="cursor-default list-none text-label leading-[18px] text-muted-foreground hover:text-foreground">
            <span className="group-open/raw:hidden">{_t("action.expand")}</span>
            <span className="hidden group-open/raw:inline">{_t("action.collapse")}</span>
          </summary>
          <TraceCodeBlock className="mt-1">{raw}</TraceCodeBlock>
        </details>
      </TraceDetailSection>
    </>
  )
}
