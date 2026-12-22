// 对话流里一行有多高——在它挂上去之前就算出来（#行高）。
//
// 虚拟列表给还没量过的行一个高度：以前是按种类拍的估值（回复按字数 /68 估行数、用户消息一律 72……），甩动停下、
// 占位换成真行那一帧，估错的部分把下面整屏内容推走几十上百像素。现在按每种行的真实结构排一遍：
//
//   · 字折几行交给 pretext（text-measure.ts，浏览器自己的字体引擎量每段字的宽度，不碰 DOM）；
//   · 竖向的外边距 / 内边距 / 行高按样式表的常量加起来（markdown-layout.ts 管回复正文）；
//   · 只认内置的那几种画法（登记表里的条目 id）：插件换掉了某种行的画法就不猜，退回估值，等量。
//
// 常量都对着 styles/*.css 与 app/conversation.css，改样式要一起改；stress.mjs 的 heights 一项把每一行
// 算出来的高度和挂上去量到的逐行比对，改完跑一遍。

import { layoutArtifactCards } from "../artifact-cards-layout"
import { getMarkdownBlocks } from "../markdown-blocks"
import { displayText, hasTranslation, type AgentConversationFlowEvent } from "../types"
import { userBubblePreview } from "../user-bubble-preview"
import { parsePromptSegments } from "../../../modules/composer/prompt-token-parse"
import type { LineMetrics } from "./line-metrics"
import { markdownBox, type SessionLinkLabeler } from "./markdown-layout"
import type { FontSpec, LayoutHeight, TextMeasurer } from "./types"

export interface RowLayoutContext {
  /** 行的内容宽度（对话列宽减去头像留白）。 */
  width: number
  /** 宿主给了身份：回复带头像 + 名字行。 */
  header: boolean
  /** 回复正文有交付物上下文（文件链接画成 chip）。 */
  hasDeliverable: boolean
  /** 会话链接 token 上的字（宿主给了会话链接的办法时，L55）。 */
  sessionLabel?: SessionLinkLabeler
  measurer: TextMeasurer
  /** 一行字多高（页面里实测的，见 line-metrics.ts）。 */
  metrics: LineMetrics
  /** 行的展开状态（row-open-state 里记的；undefined = 没动过，按默认）。 */
  isOpen: (key: string) => boolean | undefined
}

/** `.vtl-agent-event-row` 上下各 3px。 */
const ROW_PAD = 3

// ── 用户消息（app/conversation.css 的 .vtl-agent-user-message*、rows.css 的 [data-kind="user"]）────────

const USER_FONT: FontSpec = { size: 13, weight: 650 }
/** 气泡上下外边距 3 / 2、内边距 9。 */
const USER_BUBBLE_CHROME = 3 + 2 + 9 * 2
/** 左右内边距各 12。 */
const USER_BUBBLE_PAD_X = 24
/** 气泡最宽占整列的 80%。 */
const USER_WRAP_RATIO = 0.8
/** 收起态的可见高度 / 超出多少才收起（与 user-assistant.tsx 的同名常量同步）。 */
const USER_COLLAPSED = 211
const USER_COLLAPSE_SLACK = 54
/** 气泡下面让出的那排操作的高度（rows.css：padding-bottom 3 + 24）。 */
const USER_ROW_BOTTOM = 24

function userRowHeight(event: AgentConversationFlowEvent, ctx: RowLayoutContext): LayoutHeight | undefined {
  // 设计变更单、问答卡、附件、派发 / 插话的来源标签、外部来源标记：结构各不相同，先不算（退回估值，等量）。
  if (event.designChanges?.length || event.askAnswers?.length || event.attachments?.length) return undefined
  if (event.origin === "dispatch" || event.origin === "parent" || event.external || event.senderUnattributed) return undefined
  const text = event.title ?? ""
  if (!text) return { height: 2 * ROW_PAD + USER_ROW_BOTTOM, exact: true }

  const expanded = ctx.isOpen(`${event.id}:full`) === true
  const preview = userBubblePreview(text)
  const shown = expanded ? text : preview.text
  // 提示词里的 token（@文件、/命令、[pic_1]……）画成带图标的字段：按原文宽度近似。
  const exact = parsePromptSegments(shown).every((segment) => segment.type === "text")
  const width = ctx.width * USER_WRAP_RATIO - USER_BUBBLE_PAD_X
  const textHeight = ctx.measurer.lineCount([{ text: shown, font: USER_FONT }], width, true) * ctx.metrics.user
  const long = preview.truncated || textHeight > USER_COLLAPSED + USER_COLLAPSE_SLACK
  const body = expanded ? textHeight : long ? Math.min(textHeight, USER_COLLAPSED) : textHeight
  const bubble = USER_BUBBLE_CHROME + body + (long ? ctx.metrics.userToggle : 0)
  return { height: ROW_PAD + bubble + ROW_PAD + USER_ROW_BOTTOM, exact }
}

// ── 回复（rows.css 的 .vtl-msg*，正文见 markdown-layout.ts）───────────────────────────────────────

/** 名字行 20px。 */
const MSG_HEAD = 20
/** 带消息头时正文的上外边距（`.vtl-msg .vtl-msg-text > .vtl-agent-markdown:first-child`）。 */
const MSG_BODY_MT = 4
/** 带译文时正文垫的底：内边距 8（p-2）。 */
const TRANSLATION_PAD = 8

function replyRowHeight(event: AgentConversationFlowEvent, ctx: RowLayoutContext): LayoutHeight | undefined {
  // 还在流式 / 正在跑的这一轮底下那块「最新一句话」：挂着的时候一直在量，不用算。
  if (event.isStreaming || event.liveRound) return undefined
  // 没有消息头时回复下面有一排时间 + 操作按钮（只有最终回复有）：对话流里总有身份，这种画法不在这里算。
  if (!ctx.header) return undefined
  const detail = displayText(event, "detail")
  const title = displayText(event, "title") ?? ""
  const text = detail ? `${title}${title ? "\n\n" : ""}${detail}` : title
  const translated = hasTranslation(event)
  const width = translated ? ctx.width - 2 * TRANSLATION_PAD : ctx.width
  const md = markdownBox(getMarkdownBlocks(text), width, {
    measurer: ctx.measurer,
    metrics: ctx.metrics,
    hasDeliverable: ctx.hasDeliverable,
    sessionLabel: ctx.sessionLabel,
    containerMt: MSG_BODY_MT,
  })
  const body = translated ? 2 * TRANSLATION_PAD + md.mt + md.h + md.mb : md.mt + md.h + md.mb
  return { height: ROW_PAD + MSG_HEAD + body + ROW_PAD, exact: md.exact }
}

// ── 入口 ───────────────────────────────────────────────────────────────────────

/**
 * 按登记表里挑中的那条（entryId）算一行的高度；不认识的画法、或者这一行的某种状态没法事先算，返回 undefined
 * （调用方退回估值，挂上去以后按量到的为准）。结果没有取整：对话流量高是向上取整的，比对时同样取整。
 */
export function rowLayoutHeight(
  entryId: string | undefined,
  event: AgentConversationFlowEvent,
  ctx: RowLayoutContext
): LayoutHeight | undefined {
  if (!(ctx.width > 0)) return undefined
  switch (entryId) {
    case "user":
      return userRowHeight(event, ctx)
    case "reply":
      return replyRowHeight(event, ctx)
    case "reply-empty":
      return { height: 0, exact: true }
    case "artifacts":
      // 产物卡片行（artifact-cards-layout.ts）：上下 3 + 卡片块；卡片尺寸都是定的，精确。
      return event.artifacts?.length
        ? { height: ROW_PAD + layoutArtifactCards(event.artifacts, ctx.width).height + ROW_PAD, exact: true }
        : { height: 0, exact: true }
    default:
      return undefined
  }
}
