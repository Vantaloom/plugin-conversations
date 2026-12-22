// 会话之间的信给智能体看时包着一层信封（后端 plugins/orchestration mail_envelope.go、acp-host 子代理来信同一种）：
//   <message from="conv-…" title="…" agent="…">正文</message>
//   给智能体的一句英文提示（怎么回信）
// 回音通知是 <session-notice from=… title=… state=…>…</session-notice> 加一句英文。界面上只显示标签里面的正文，
// 标签属性给出发信的会话（头像色相、名字）；标签后面那句提示不给人看。不是这个形状的文字原样返回。

export type MailEnvelope = {
  body: string
  /** 发信会话的统一 id（子代理来信里是它的名字或 "parent"）。 */
  from?: string
  title?: string
  agent?: string
  /** 回音通知的状态（finished / waiting_for_user / …）；普通来信没有。 */
  state?: string
}

const OPEN = /^\s*<(message|session-notice)((?:\s+[a-z_]+="[^"]*")*)\s*>\n?/

function unescapeAttr(value: string): string {
  return value.replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&")
}

/**
 * 回音通知（orchestration settle_watch 的 <session-notice>）里给人看的东西：对方最后一条回复的开头
 * （`<last-reply>…</last-reply>`）。通知其余的英文是给智能体的，行标题（「会话「…」停下了」）已经说了发生了什么。
 * 不是回音通知返回 undefined；是通知但没带回复，reply 为空。
 */
export function sessionNoticeOf(text: string): { state: string; from?: string; title?: string; reply?: string } | undefined {
  const env = unwrapMailEnvelope(text)
  if (!env.state) return undefined
  const open = env.body.indexOf("<last-reply>")
  const close = env.body.lastIndexOf("</last-reply>")
  const reply = open >= 0 && close > open ? env.body.slice(open + "<last-reply>".length, close).trim() : ""
  return {
    state: env.state,
    ...(env.from ? { from: env.from } : {}),
    ...(env.title ? { title: env.title } : {}),
    ...(reply ? { reply } : {}),
  }
}

export function unwrapMailEnvelope(text: string): MailEnvelope {
  const open = OPEN.exec(text)
  if (!open) return { body: text.trim() }
  const [whole, tag = "", rawAttrs = ""] = open
  const close = text.lastIndexOf(`</${tag}>`)
  if (close < whole.length) return { body: text.trim() }
  const attrs: Record<string, string> = {}
  for (const [, key = "", value = ""] of rawAttrs.matchAll(/([a-z_]+)="([^"]*)"/g)) attrs[key] = unescapeAttr(value)
  return {
    body: text.slice(whole.length, close).trim(),
    ...(attrs.from ? { from: attrs.from } : {}),
    ...(attrs.title ? { title: attrs.title } : {}),
    ...(attrs.agent ? { agent: attrs.agent } : {}),
    ...(attrs.state ? { state: attrs.state } : {}),
  }
}
