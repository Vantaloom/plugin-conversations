// 技能 / 记忆调用的一行（从旧版 misc-lines 原样搬来）。

import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  isRunningToolEvent,
  stripPlanGlyph,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

// SkillMemoryEventLine renders a vantaloom_skill / vantaloom_memory tool-call
// event with the SAME single-line + click-to-expand chrome as the browser / plan
// / read / command tool lines: a bold「技能」/「记忆」category followed by the
// concise action (the backend title, emoji-free); the expanded area shows detail.
function SkillMemoryEventLine({
  event,
}: {
  event: AgentConversationFlowEvent
}) {
  const _t = useT(NS)
  // 展开态归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id)
  const category = event.kind === "skill" ? _t("label.skills") : _t("label.memory")
  const action = stripPlanGlyph(event.title)
  const detail = event.detail?.trim() ?? ""
  // 运行中（0.15.31 内联工具占位行）：类目词发光、不可展开，与其他工具行一致。
  const running = isRunningToolEvent(event)
  const hasExpandable = Boolean(detail) && !running

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton
        expandable={hasExpandable}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span className={cn(running && "vtl-shiny-text")}>{category}</span>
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
    </article>
  )
}

export { SkillMemoryEventLine }
