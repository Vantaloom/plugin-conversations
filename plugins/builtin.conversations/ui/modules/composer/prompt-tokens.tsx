import * as PopoverPrimitive from "@radix-ui/react-popover"
import * as React from "react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../composer/i18n"

// ── Prompt token 语法（wire 恒为普通字符串；这里是共享的解析 + 渲染内核） ──
//
// - 头部专属命令：`/compact`、`/model <ref>`（ref 是 token 后的普通文本参数）、
//   `/plan <任务>`（任务是 token 后的普通文本，随消息一起发送）
// - 技能命令（任意位置、可多个）：`/skill:<name>`
// - 文件/文件夹：`@"<绝对路径>"`（路径含空白）或 `@<绝对路径>`
// - 会话引用：`@chat:<conversationId>`
//
// chip 判定规则（渲染与编辑器解析共用）：
// - `/compact` `/model` 仅在文首（正则 ^ 锚定，前面不允许任何字符）
// - `/skill:x` 任意处（前面是空白或文首）
// - `@"..."` 任意处（前面是空白或文首）
// - bare `@x` 仅当 x 含 `/` 或 `\` 或以 `chat:` 开头（避免误伤邮箱/普通 @词）
// - `[pic_N]` / `[file_N]`（附件位置标记）与 `[quote_N]`（引用标记）任意处，
//   方括号自界定不要求前导空白（用户会写「在[pic_1]的上方…」）
//
// 解析保证无损往返：所有 segment 的 text/raw 依序拼接 === 原文。

import {
  absorbTokenDelimiters,
  BARE_AT_REGEX,
  CANVAS_COMMAND_REGEX,
  chatIdTail,
  chatTokenRaw,
  COMMAND_TOKEN_REGEX,
  fileTokenRaw,
  HEAD_COMMAND_REGEX,
  insertNeedsTrailingDelimiter,
  isBareAtChipBody,
  isFolderPath,
  parsePromptSegments,
  pathDisplayName,
  QUOTED_FILE_REGEX,
  SKILL_COMMAND_REGEX,
  tokenNeedsLeadingBoundary,
  tokenNeedsTrailingDelimiter,
  tokenSegmentMark,
  tokenSegmentNamespaceLabel,
  tokenSegmentTone,
  type PromptSegment,
  type PromptTokenAttachmentMeta,
  type PromptTokenKind,
  type PromptTokenQuoteMeta,
  type PromptTokenSegment,
} from "./prompt-token-parse"

// ── token 的外观（2026-10-14，#75） ──
//
// 与正文同字号的文字段：前缀符号 + 名字，下方粗虚线，左右的间隔是外边距不是
// 空格字符。样式在 conversation-flow/styles/rows.css 的 .vtl-prompt-token（编辑器命令式建 DOM 也用
// 同一组类名，所以不写成 Tailwind 串）。色调用 data-tone：命令绿、引用蓝、
// 交付物橙红。能点开预览的 token 带 data-interactive——悬停时字变粗一点。

const PROMPT_TOKEN_CLASS = "vtl-prompt-token"
const PROMPT_TOKEN_MARK_CLASS = "vtl-prompt-token-mark"
const PROMPT_TOKEN_ICON_CLASS = "vtl-prompt-token-icon"
const PROMPT_TOKEN_NAME_CLASS = "vtl-prompt-token-name"

/**
 * token 的最终显示名（chat 段可用外部标题解析器覆盖 id 尾段）。命名空间 token
 * 带类别：`画布:名称`、`技能:名称`、`命令:名称`（#79）、`模型:渠道:模型`（#114）。
 */
function tokenSegmentDisplayName(
  segment: PromptTokenSegment,
  resolveChatTitle?: (id: string) => string | undefined
): string {
  if (segment.kind === "chat") {
    if (segment.raw.trim().startsWith('@chat:"')) {
      return segment.name
    }
    return resolveChatTitle?.(segment.name) ?? chatIdTail(segment.name)
  }
  return `${tokenSegmentNamespaceLabel(segment.kind)}${segment.name}`
}

/** attach token 是否图片标记（`pic_*`；否则是 `file_*`）。 */
function attachTokenIsImage(label: string): boolean {
  return label.startsWith("pic_")
}

// ── 点击预览（取代悬停缩略图） ──
//
// 悬停只让字变粗一点（提示「可以点」）；点击后在 token **上方**展开，左边对齐
// token 左边——与输入框上方那些小按钮的下拉菜单同一套位置与动画（Radix Popper
// + fade/zoom）。再点一次 token、点浮层本身或点任何别处都关闭。
//
// 锚点用 virtualRef：显示侧（用户气泡、队列）与编辑器（contenteditable 里命令式
// 建出来的 span）共用这一个组件，后者根本没有 React 元素可以当 Trigger。
// 浮层 portal 到 body——画布 transform 祖先下 fixed 会退化。

function TokenPreviewPopover({
  anchor,
  open,
  onOpenChange,
  children,
}: {
  anchor: HTMLElement | null
  open: boolean
  onOpenChange: (open: boolean) => void
  children: React.ReactNode
}) {
  const anchorRef = React.useMemo(() => ({ current: anchor }), [anchor])
  if (!anchor) return null
  return (
    <PopoverPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <PopoverPrimitive.Anchor
        virtualRef={anchorRef as React.RefObject<HTMLElement>}
      />
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Content
          side="top"
          align="start"
          sideOffset={6}
          collisionPadding={8}
          data-slot="prompt-token-preview"
          // 预览不抢焦点：编辑器里点开时光标还在原处，关掉后接着打字。
          onOpenAutoFocus={(event) => event.preventDefault()}
          onCloseAutoFocus={(event) => event.preventDefault()}
          // 点 token 本身由 token 的点击去切换（这里放过，否则按下时先关、
          // 松开时 token 又把它打开）。
          onInteractOutside={(event) => {
            if (event.target instanceof Node && anchor.contains(event.target)) {
              event.preventDefault()
            }
          }}
          onClick={() => onOpenChange(false)}
          className="z-(--z-hovercard) origin-(--radix-popover-content-transform-origin) cursor-pointer rounded-2xl border border-border bg-popover p-1 text-popover-foreground shadow-float outline-none animate-in fade-in-0 zoom-in-97 duration-250 ease-smooth-out data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-99 data-[state=closed]:duration-150"
        >
          {children}
        </PopoverPrimitive.Content>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  )
}

/** 图片预览内容（比原来的悬停缩略图稍大）。 */
function TokenImagePreview({ url, name }: { url: string; name?: string }) {
  return (
    <img
      src={url}
      alt={name ?? ""}
      className="block max-h-60 max-w-80 rounded-xl object-contain"
    />
  )
}

/** 引用全文预览内容。 */
function TokenQuotePreview({ meta }: { meta: PromptTokenQuoteMeta }) {
  const tr = useT(NS)
  return (
    <div className="w-[360px] max-w-[92vw] p-1">
      {meta.source ? (
        <div className="px-1 pb-1 text-caption text-muted-foreground">
          {tr("token.quoteFrom", { source: meta.source })}
        </div>
      ) : null}
      <div className="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded-md bg-muted/40 px-2 py-1.5 text-label leading-relaxed text-foreground">
        {meta.text}
      </div>
    </div>
  )
}

/** token 的文字部分：前缀符号 + 名字。 */
function TokenLabel({ mark, name }: { mark: string; name: string }) {
  return (
    <>
      <span className={PROMPT_TOKEN_MARK_CLASS}>{mark}</span>
      <span className={PROMPT_TOKEN_NAME_CLASS}>{name}</span>
    </>
  )
}

/** 可点开预览的 token（图片附件 / 引用）。没有可预览的内容时就是一段静态 token。 */
function PreviewableToken({
  segment,
  name,
  title,
  preview,
}: {
  segment: PromptTokenSegment
  name: string
  title?: string
  preview?: React.ReactNode
}) {
  const [element, setElement] = React.useState<HTMLElement | null>(null)
  const [open, setOpen] = React.useState(false)
  const interactive = preview != null
  return (
    <>
      <Hint label={title} side="top" disabled={open}>
        <span
          ref={setElement}
          className={PROMPT_TOKEN_CLASS}
          data-tone={tokenSegmentTone(segment)}
          data-interactive={interactive ? "" : undefined}
          data-state={interactive ? (open ? "open" : "closed") : undefined}
          role={interactive ? "button" : undefined}
          tabIndex={interactive ? 0 : undefined}
          aria-expanded={interactive ? open : undefined}
          onClick={
            interactive
              ? (event) => {
                  event.stopPropagation()
                  setOpen((value) => !value)
                }
              : undefined
          }
          onKeyDown={
            interactive
              ? (event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault()
                    setOpen((value) => !value)
                  }
                }
              : undefined
          }
        >
          <TokenLabel mark={tokenSegmentMark(segment)} name={name} />
        </span>
      </Hint>
      {interactive ? (
        <TokenPreviewPopover anchor={element} open={open} onOpenChange={setOpen}>
          {preview}
        </TokenPreviewPopover>
      ) : null}
    </>
  )
}

/**
 * 把整段 wire 文本渲染为 文本 + token 的 inline 混排序列。
 * 换行的保留（whitespace-pre-wrap）由调用方容器负责，本组件只输出 inline 内容。
 * 文法要的分隔空格并进 token（显示成外边距，见 absorbTokenDelimiters）。
 */
function PromptTokenChips({
  text,
  resolveChatTitle,
  resolveAttachmentToken,
  resolveQuoteToken,
}: {
  text: string
  resolveChatTitle?: (id: string) => string | undefined
  /** 按 label（pic_1/file_2）解析附件元数据；给了才能点开预览。 */
  resolveAttachmentToken?: (label: string) => PromptTokenAttachmentMeta | undefined
  /** 按 label（quote_1）解析引用内容；给了才可点开全文。 */
  resolveQuoteToken?: (label: string) => PromptTokenQuoteMeta | undefined
}) {
  const segments = React.useMemo(
    () => absorbTokenDelimiters(parsePromptSegments(text)),
    [text]
  )
  return (
    <>
      {segments.map((segment, index) => {
        if (segment.type === "text") {
          return <React.Fragment key={index}>{segment.text}</React.Fragment>
        }
        if (segment.kind === "attach") {
          const meta = resolveAttachmentToken?.(segment.name)
          const imageUrl = meta?.kind === "image" ? meta.url : undefined
          return (
            <PreviewableToken
              key={index}
              segment={segment}
              name={segment.name}
              title={meta?.name ? `${segment.name} · ${meta.name}` : undefined}
              preview={
                imageUrl ? (
                  <TokenImagePreview url={imageUrl} name={meta?.name} />
                ) : undefined
              }
            />
          )
        }
        if (segment.kind === "quote") {
          const meta = resolveQuoteToken?.(segment.name)
          return (
            <PreviewableToken
              key={index}
              segment={segment}
              name={segment.name}
              title={meta ? meta.text.slice(0, 80) : undefined}
              preview={meta ? <TokenQuotePreview meta={meta} /> : undefined}
            />
          )
        }
        return (
          <Hint key={index} label={segment.raw.trim()} side="top">
            <span
              className={PROMPT_TOKEN_CLASS}
              data-tone={tokenSegmentTone(segment)}
            >
              <TokenLabel
                mark={tokenSegmentMark(segment)}
                name={tokenSegmentDisplayName(segment, resolveChatTitle)}
              />
            </span>
          </Hint>
        )
      })}
    </>
  )
}

export {
  parsePromptSegments,
  absorbTokenDelimiters,
  insertNeedsTrailingDelimiter,
  tokenNeedsLeadingBoundary,
  tokenNeedsTrailingDelimiter,
  PromptTokenChips,
  TokenPreviewPopover,
  TokenImagePreview,
  TokenQuotePreview,
  // 正则/工具（编辑器复用）
  HEAD_COMMAND_REGEX,
  SKILL_COMMAND_REGEX,
  CANVAS_COMMAND_REGEX,
  COMMAND_TOKEN_REGEX,
  QUOTED_FILE_REGEX,
  BARE_AT_REGEX,
  isBareAtChipBody,
  pathDisplayName,
  isFolderPath,
  chatIdTail,
  chatTokenRaw,
  fileTokenRaw,
  attachTokenIsImage,
  // token 视觉（命令式 DOM 复用）
  PROMPT_TOKEN_CLASS,
  PROMPT_TOKEN_MARK_CLASS,
  PROMPT_TOKEN_ICON_CLASS,
  PROMPT_TOKEN_NAME_CLASS,
  tokenSegmentDisplayName,
  tokenSegmentMark,
  tokenSegmentNamespaceLabel,
  tokenSegmentTone,
  type PromptSegment,
  type PromptTokenKind,
  type PromptTokenSegment,
  type PromptTokenAttachmentMeta,
  type PromptTokenQuoteMeta,
}
