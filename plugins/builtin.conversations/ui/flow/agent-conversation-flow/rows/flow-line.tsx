import * as React from "react"
import { ChevronRightIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { FadeText } from "./fade-text"
import { FlowRowLeadContext, FlowRowLeadPrefix } from "./row-lead"

// 工具调用行的那一行按钮（2026-12-01 用户定的两条规矩，所有工具行共用这一份）：
// - **能下拉出详细内容的，尾巴一律带箭头**（收起朝右、展开朝下）。箭头不是装饰：没有东西可展开的
//   行不画。文字过长时在箭头前面渐隐（fade-text.tsx），箭头永远看得见（所以按钮是 flex、文字包一层可收缩的壳）。
// - **只要这一行能点**（展开、或者点了去别处），鼠标划上去整行字加深到正文色（data-interactive，
//   规则在 conversation.css 的「工具行」一节）。点不了的行不加深，免得用户以为能点。
// - 行有前缀（并进来的思考、审批结果，见 row-lead.tsx）时，前缀放在按钮**左边**而不是里面：「思考」自己能点，
//   按钮里不能再套按钮。

function LineChevron({ open }: { open: boolean }) {
  return (
    <ChevronRightIcon
      aria-hidden
      className={cn("vtl-agent-line-chevron", open && "rotate-90")}
    />
  )
}

type FlowLineButtonProps = Omit<
  React.ButtonHTMLAttributes<HTMLButtonElement>,
  "onClick" | "children" | "type"
> & {
  /** 有详细内容可下拉。 */
  expandable: boolean
  open?: boolean
  onToggle?: () => void
  /** 不是下拉，而是点了去别处（打开任务面板之类）。 */
  onActivate?: () => void
  /** 跟在这一行后面、自己能点的东西（命令改了哪些文件的「+N −M」）：放在按钮外面，按钮里不能再套按钮。 */
  trailing?: React.ReactNode
  children: React.ReactNode
}

function FlowLineButton({
  expandable,
  open = false,
  onToggle,
  onActivate,
  trailing,
  className,
  children,
  ...rest
}: FlowLineButtonProps) {
  const interactive = expandable || Boolean(onActivate)
  const lead = React.useContext(FlowRowLeadContext)
  const button = (
    <button
      type="button"
      {...rest}
      className={className ?? "vtl-agent-event-read-line"}
      data-flow-line=""
      data-interactive={interactive ? "" : undefined}
      aria-expanded={expandable ? open : undefined}
      onClick={() => {
        if (expandable) onToggle?.()
        else onActivate?.()
      }}
    >
      {/* 放不下时尾巴渐隐（命令这类：开头最要紧），箭头在渐隐之外、永远看得见。 */}
      <FadeText className="vtl-agent-line-main">{children}</FadeText>
      {expandable ? <LineChevron open={open} /> : null}
    </button>
  )
  if (!lead && !trailing) return button
  return (
    <div
      className={cn(
        "vtl-agent-line-with-lead flex min-w-0 items-center gap-1",
        trailing ? "vtl-agent-line-with-trailing" : undefined
      )}
    >
      {lead ? <FlowRowLeadPrefix /> : null}
      {button}
      {trailing}
    </div>
  )
}

export { FlowLineButton, LineChevron }
