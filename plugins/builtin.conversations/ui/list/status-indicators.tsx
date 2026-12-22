// 会话行上的小件：状态点、所属智能体图标、智能体 / 自动化小标、来源机器小标。

import { CircleAlertIcon, MonitorIcon, TimerIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { useContributions } from "@vantaloom/workbench-kernel"
import {
  conversationRuntimeId,
  RuntimeBrandIcon,
  useAcpRuntimeOverrides,
  useAgentRuntimeList,
} from "../../../builtin.acp/ui/modules/acp/api"
import { ACP_AGENT_KINDS, type AcpAgentKindEntry, pickAcpAgentKind } from "../../../builtin.acp/ui/modules/acp/extension-points"
import { machineNameOf, useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { AgentsGlyph } from "@vantaloom/plugin-sdk/shared/sidebar-icons"

import { conversationNeedsInput, type SidebarConversation } from "../modules/conversation-list/contract"
import { NS } from "./i18n"

export function StatusDot({ active }: { active: boolean }) {
  return (
    <span
      className={cn(
        "size-1.5 shrink-0 rounded-full",
        active
          ? "bg-primary"
          : "border border-muted-foreground/50 bg-transparent"
      )}
    />
  )
}

export function RowStateDot({
  conversation,
  active,
}: {
  conversation: SidebarConversation
  active: boolean
}) {
  const _t = useT(NS)
  const needsInput = conversationNeedsInput(conversation)
  if (needsInput || conversation.childNeedsInput) {
    // 占的还是状态点那 6px 宽（同列的行对齐），图标从中间往外溢出一点。
    const label = needsInput ? _t("status.needsInput") : _t("status.childNeedsInput")
    return (
      <Hint label={label} side="right">
        <span
          role="img"
          aria-label={label}
          data-slot="conversation-needs-input"
          className="relative grid size-1.5 shrink-0 place-items-center overflow-visible"
        >
          <CircleAlertIcon aria-hidden className="absolute size-3.5 fill-warning/20 text-warning-ink" strokeWidth={2.25} />
        </span>
      </Hint>
    )
  }
  if (conversation.running) {
    return (
      <span
        aria-label={_t("status.running")}
        className="size-1.5 shrink-0 animate-pulse rounded-full bg-success"
      />
    )
  }
  if (conversation.unread && !active) {
    return (
      <span
        aria-label={_t("readState.unread")}
        className="size-1.5 shrink-0 rounded-full bg-info"
      />
    )
  }
  return <StatusDot active={active} />
}

type ConversationAgentRef = Pick<SidebarConversation, "runtime" | "runtimeName" | "machine">

/** 会话所属的智能体：运行时 id、给人看的名字、图标用的那几样（智能体设置里改的优先）。 */
function useConversationAgent(conversation: ConversationAgentRef) {
  const runtimeId = conversationRuntimeId(conversation)
  const nodeId = conversation.machine || "local"
  const machineRef = conversation.machine ? { id: conversation.machine } : undefined
  const runtimes = useAgentRuntimeList(machineRef)
  const overrides = useAcpRuntimeOverrides(nodeId)
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const rt = runtimes.find((item) => item.id === runtimeId)
  const ov = overrides.find((item) => item.runtimeId === runtimeId)
  const kindMeta = pickAcpAgentKind(agentKinds, runtimeId)
  const label =
    ov?.displayName?.trim() ||
    rt?.name?.trim() ||
    conversation.runtimeName?.trim() ||
    kindMeta?.defaultName ||
    runtimeId
  return {
    runtimeId,
    label,
    icon: {
      baseRuntimeId: ov?.baseRuntimeId ?? rt?.baseRuntimeId,
      iconKey: ov?.iconKey ?? rt?.iconKey,
      customIconUrl: ov?.customIconUrl ?? rt?.customIconUrl,
    },
  }
}

/**
 * 会话所属智能体的图标本身（不带提示、不带外框，大小由 className 定）：侧栏会话行与回复里的会话链接（L55）共用，
 * 两处是同一个图标。
 */
export function ConversationAgentGlyph({ conversation, className }: { conversation: ConversationAgentRef; className?: string }) {
  const agent = useConversationAgent(conversation)
  return <RuntimeBrandIcon runtimeId={agent.runtimeId} {...agent.icon} className={className} />
}

/** 会话所属智能体图标（Vantaloom / Claude Code / Codex / Antigravity / 派生智能体）。 */
export function RowAgentIcon({ conversation }: { conversation: SidebarConversation }) {
  const agent = useConversationAgent(conversation)
  return (
    <Hint label={agent.label} side="top">
      <span
        data-slot="conversation-agent-icon"
        data-runtime={agent.runtimeId}
        aria-label={agent.label}
        className="inline-flex size-4 shrink-0 items-center justify-center"
      >
        <RuntimeBrandIcon runtimeId={agent.runtimeId} {...agent.icon} className="size-3.5" />
      </span>
    </Hint>
  )
}

/** 自定义智能体 / 自动化开的会话：标题前一个带颜色的小图标（悬停看名字）。 */
export function RowBadges({ conversation }: { conversation: SidebarConversation }) {
  const _t = useT(NS)
  return (
    <>
      {conversation.preset ? (
        <Hint label={_t("badge.preset", { name: conversation.preset })} side="top">
          <span className="flex shrink-0">
            <AgentsGlyph className="size-3.5 text-info-ink" />
          </span>
        </Hint>
      ) : null}
      {conversation.automation ? (
        <Hint label={_t("badge.automation", { name: conversation.automation })} side="top">
          <span className="flex shrink-0">
            <TimerIcon className="size-3.5 text-warning-ink" />
          </span>
        </Hint>
      ) : null}
    </>
  )
}

/** 行尾的机器小标：图标 + 机器名的第一段（悬停看全名）。名字从多机互联服务取。 */
export function RowMachine({ id, className }: { id: string; className?: string }) {
  const name = machineNameOf(useMachines(), id)
  return (
    <Hint label={name} side="top">
      <span className={cn("flex shrink-0 items-center gap-1 text-micro leading-none text-muted-foreground/70", className)}>
        <MonitorIcon className="size-3" />
        {name.split("-")[0]}
      </span>
    </Hint>
  )
}
