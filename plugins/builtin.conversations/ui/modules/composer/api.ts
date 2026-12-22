// 输入框插件对外的公开面：输入框的 props 与选项类型。输入框本身经缝
// CONVERSATION_SEAMS.composer 画（默认实现 = 旧版 AgentInputComposer），别的插件不直接引用组件。

export type {
  AgentInputAttachment,
  AgentInputComposerProps,
  AgentInputComposerSubmitPayload,
  AgentInputContextSegment,
  AgentInputContextUsage,
  AgentInputOption,
  AgentInputPendingSettings,
  AgentInputQuota,
  PromptCommandItem,
  PromptCommandProviders,
} from "../../composer/agent-input-composer"

/** 输入框上方的一枚芯片。往插槽 CONVERSATION_SLOTS.composerContextBar 里放芯片的插件都用它，并排时才看不出拼接。 */
export const CONTEXT_CHIP_CLASS =
  "flex h-6 max-w-56 items-center gap-1.5 rounded-lg border border-border bg-background px-2 text-body text-foreground/85 shadow-xs transition-colors hover:bg-muted/50 data-[state=open]:bg-muted/50 [&>svg]:size-3.5 [&>svg]:shrink-0 [&>svg]:stroke-[1.75] [&>svg]:text-muted-foreground"

/** 输入框里的菜单分组（芯片条这类往输入框附近加菜单的插件复用，菜单开着时输入框不抢焦点）。 */
export { useComposerMenu } from "../../composer/agent-input-composer/menu-group"
